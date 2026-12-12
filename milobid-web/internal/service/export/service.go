// Package export 实现技术方案导出 Word。
//
// 完整链路：
//  1. 从数据库读目录树与正文（Markdown）
//  2. 转成受限 HTML（openxml.ParseMarkdown + RenderSection）
//  3. 调 C# 助手按模板排版生成 docx
//  4. 保存为资产，返回下载地址
//
// **为什么导出在服务端而不是浏览器**：
//
//	标书排版依赖 Open XML 精确控制（页眉页脚、页码域、章节页框、图片画框）。
//	浏览器侧没有等价能力。C# 助手 23k 行做的就是这个，原样复用。
package export

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/businesstemplate"
	"milobid-web/internal/service/feasibility"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/qualityfield"
	"milobid-web/internal/service/render"
	"milobid-web/internal/service/storage"
)

// Service 处理导出。
type Service struct {
	openxml        *openxml.Client
	artifacts      *artifact.Service
	log            *slog.Logger
	chromeRenderer *render.Client
	previewSlots   chan struct{}
	// templatesDir 存放导出模板（.docx）
	templatesDir string
}

func (s *Service) SetWordChromeRenderer(renderer *render.Client) {
	s.chromeRenderer = renderer
}

// NewService 创建服务。
func NewService(client *openxml.Client, artifacts *artifact.Service, templatesDir string, log *slog.Logger) *Service {
	return &Service{
		openxml:      client,
		artifacts:    artifacts,
		templatesDir: templatesDir,
		log:          log,
		previewSlots: make(chan struct{}, 2),
	}
}

// Section 是导出用的小节。
type Section struct {
	NodeID     string
	Title      string
	Level      int
	Number     string
	Content    string // Markdown
	TOC        bool
	Business   bool
	Front      bool
	Pending    string
	BaseStyle  bool
	BasePage   bool
	PageStarts []string
	PageEnds   []string
	Figures    []openxml.Figure
}

// Request 是导出请求。
type Request struct {
	Technical *TechnicalCheck
	TenantID  string
	ProjectID string
	OwnerID   string
	// ProjectName 项目名称（用于文件名）
	ProjectName  string
	DocumentType string
	// Sections 按顺序排列的正文小节
	Sections         []Section
	AIOnlyFormat     bool
	OnProgress       func(int, string)
	Warnings         []string
	Format           json.RawMessage
	SampleHTML       string
	BusinessTemplate *BusinessTemplate
	Feasibility      *FeasibilityReport
	FigureData       map[string][]byte
	// TemplatePath 导出模板路径（.docx）。
	// 为空时用内置的空模板。
	TemplatePath string
	// TargetID 模板里正文占位符的 tag（默认 "technical-plan"）
	TargetID string
}

// Result 是导出结果。
type Result struct {
	WordFields    []qualityfield.Field
	FieldsScanned bool
	MeasuredPages int
	AssetID       string `json:"assetId"`
	FileName      string `json:"fileName"`
	SizeBytes     int64  `json:"sizeBytes"`
	// DownloadURL 下载地址
	DownloadURL string `json:"downloadUrl"`
	// Warning 非致命提示
	Warning string `json:"warning,omitempty"`
}

// Failure describes the failed stage and the actual document markup used there.
type Failure struct {
	Phase string
	HTML  string
	Cause error
}

func (e *Failure) Error() string { return e.Cause.Error() }
func (e *Failure) Unwrap() error { return e.Cause }

// ExportWord 导出 Word 文档。
func (s *Service) ExportWord(ctx context.Context, req Request) (*Result, error) {
	var html string
	var stats HTMLStats
	var err error
	if req.SampleHTML != "" {
		html = req.SampleHTML
	} else {
		if len(req.Sections) == 0 {
			return nil, fmt.Errorf("没有正文内容，请先生成技术方案")
		}
		if req.BusinessTemplate != nil || req.AIOnlyFormat {
			var chapters []businesstemplate.Chapter
			if req.BusinessTemplate != nil {
				chapters = req.BusinessTemplate.Chapters
			}
			html, stats, err = s.buildBusinessHTML(req.Sections, chapters)
		} else {
			html, stats, err = s.buildSectionHTML(req.Sections, nil, req.Feasibility != nil)
		}
		if err != nil {
			return nil, &Failure{Phase: "inspect", Cause: err}
		}
	}

	s.log.Info("开始导出 Word",
		slog.String("project_id", req.ProjectID),
		slog.Int("sections", len(req.Sections)),
		slog.Int("paragraphs", stats.Paragraphs),
		slog.Int("tables", stats.Tables),
		slog.Int("figures", stats.Figures),
	)

	var data []byte
	var pageWarnings []string
	var result *openxml.Result
	if req.OnProgress != nil {
		req.OnProgress(45, "正在排版 Word")
	}
	switch {
	case req.SampleHTML != "":
		data, result, err = s.renderDocx(ctx, html, req.Format, false, openxml.ExecuteOptions{JobFiles: s.sampleAssets()}, documentRenderInput{})
	case req.TemplatePath != "" || (req.TargetID != "" && req.TargetID != "technical-plan"):
		data, result, err = s.exportLegacy(ctx, req, html, stats)
	default:
		data, result, pageWarnings, err = s.exportFormatted(ctx, req, html, stats, true)
	}
	if err != nil {
		return nil, fmt.Errorf("生成 Word 失败: %w", err)
	}
	if req.OnProgress != nil {
		req.OnProgress(90, "正在保存 Word 文件")
	}

	pages := 0
	if req.Technical != nil {
		var findings []string
		data, findings, pages, err = checkTechnicalDOCX(ctx, data, *req.Technical)
		if err != nil {
			return nil, fmt.Errorf("检查技术标成品失败: %w", err)
		}
		req.Warnings = append(req.Warnings, findings...)
	}
	// 5. 保存为资产
	fileName := buildFileName(req.ProjectName, req.DocumentType)
	asset, err := s.artifacts.Put(ctx, artifact.PutRequest{
		Scope: storage.Scope{
			TenantID:  req.TenantID,
			ProjectID: req.ProjectID,
		},
		OwnerID:  req.OwnerID,
		Name:     fileName,
		Kind:     artifact.KindExport,
		MimeType: wordDocumentMIME,
		Content:  bytes.NewReader(data),
		Size:     int64(len(data)),
		Source:   "export",
		Metadata: map[string]any{
			"sectionCount": len(req.Sections),
			"paragraphs":   stats.Paragraphs,
			"tables":       stats.Tables,
			"figures":      stats.Figures,
		},
	})
	if err != nil {
		return nil, &Failure{Phase: "save", HTML: html, Cause: fmt.Errorf("保存导出文件失败: %w", err)}
	}

	s.log.Info("Word 导出完成",
		slog.String("asset_id", asset.ID),
		slog.Int64("bytes", int64(len(data))),
	)

	res := &Result{
		MeasuredPages: pages,
		AssetID:       asset.ID,
		FileName:      fileName,
		SizeBytes:     int64(len(data)),
		DownloadURL:   "/api/assets/" + asset.ID + "/download",
	}

	if req.Technical != nil {
		fields, e := qualityfield.Word(data)
		if e != nil {
			warnings := "检查稿字段解析失败，请人工核实待填写内容"
			req.Warnings = append(req.Warnings, warnings)
		} else {
			res.WordFields = fields
			res.FieldsScanned = true
		}
	}
	var details struct {
		ImageWarnings []struct {
			AssetRef string `json:"assetRef"`
			Reason   string `json:"reason"`
		} `json:"imageWarnings"`
		BusinessWarnings []string `json:"businessWarnings"`
		PendingMarkCount int      `json:"pendingMarkCount"`
		PageRefs         struct {
			MissingCount int `json:"missingCount"`
		} `json:"pageRefs"`
	}
	_ = json.Unmarshal(result.Raw, &details)
	warnings := append([]string(nil), req.Warnings...)
	for _, warning := range details.ImageWarnings {
		warnings = append(warnings, fmt.Sprintf("配图 %s：%s", warning.AssetRef, warning.Reason))
	}
	warnings = append(warnings, details.BusinessWarnings...)
	warnings = append(warnings, pageWarnings...)
	if details.PageRefs.MissingCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d 处页码引用的小节未导出，已标为待填写", details.PageRefs.MissingCount))
	}
	if details.PendingMarkCount > 0 {
		warnings = append(warnings, fmt.Sprintf("共 %d 处“待填写”，请在待填写内容检查中逐项核实", details.PendingMarkCount))
	}
	res.Warning = strings.Join(warnings, "\n")
	return res, nil
}

// HTMLStats 是 HTML 生成统计。
type HTMLStats struct {
	Paragraphs int
	Tables     int
	Figures    int
	Chars      int
	// AssetRefs 正文引用的图片相对路径（需物化到助手工作区）
	AssetRefs []string
}

var ErrInvalidSectionBody = errors.New("正文格式无效")

type SectionBodyIssue struct {
	SectionID string `json:"sectionId"`
	Number    string `json:"number,omitempty"`
	Title     string `json:"title"`
	Problem   string `json:"problem"`
}

type InvalidSectionBodyError struct {
	Issues []SectionBodyIssue
}

func (e *InvalidSectionBodyError) Error() string {
	if len(e.Issues) == 1 {
		issue := e.Issues[0]
		return fmt.Sprintf("小节 %q 的正文格式无效：%s", issue.Title, issue.Problem)
	}
	const displayed = 3
	labels := make([]string, 0, min(len(e.Issues), displayed))
	for _, issue := range e.Issues[:min(len(e.Issues), displayed)] {
		label := strings.TrimSpace(issue.Number + " " + issue.Title)
		labels = append(labels, fmt.Sprintf("%s（%s）", label, issue.Problem))
	}
	message := fmt.Sprintf("导出前发现 %d 个正文格式无效的小节。%s", len(e.Issues), strings.Join(labels, "、"))
	if remaining := len(e.Issues) - displayed; remaining > 0 {
		message += fmt.Sprintf("，另有 %d 个小节", remaining)
	}
	return message
}

func (*InvalidSectionBodyError) Unwrap() error { return ErrInvalidSectionBody }

// buildHTML 把正文小节拼成受限 HTML。
func (s *Service) buildHTML(sections []Section) (string, HTMLStats, error) {
	return s.buildSectionHTML(sections, nil, false)
}

func (s *Service) buildSectionHTML(sections []Section, layout *layoutSources, feasibilityReport bool) (string, HTMLStats, error) {
	var sb strings.Builder
	var stats HTMLStats
	var issues []SectionBodyIssue

	// 文档开头加一个空的块，确保有内容
	sb.WriteString("<!-- milobid:block -->\n")

	for _, sec := range sections {
		if strings.TrimSpace(sec.Content) == "" && sec.Title == "" && len(sec.Figures) == 0 {
			continue
		}

		writeRulePageAnchors(&sb, "S", sec.PageStarts)
		if sec.Title != "" {
			level := max(1, min(sec.Level, 6))
			number := ""
			if sec.Number != "" {
				number = ` data-yb-outline-number="` + html.EscapeString(sec.Number) + `"`
			}
			layout.markHeading(&sb, sec.NodeID, level)
			fmt.Fprintf(&sb, "<!-- milobid:block -->\n<h%d%s>%s</h%d>\n", level, number, html.EscapeString(sec.Title), level)
		}
		if sec.TOC {
			sb.WriteString("<p>MILOBIDTOC</p>\n")
		}
		if sec.Pending != "" {
			fmt.Fprintf(&sb, "<p><em>【待填写：%s】</em></p>\n", html.EscapeString(sec.Pending))
			stats.Paragraphs++
		}

		body, marked, err := openxml.DecodeRestrictedBody(sec.Content)
		if err != nil {
			title := sec.Title
			if title == "" {
				title = sec.NodeID
			}
			issues = append(issues, SectionBodyIssue{SectionID: sec.NodeID, Number: sec.Number, Title: title, Problem: err.Error()})
			continue
		}
		if marked {
			combinedHTML := body.HTML
			if len(sec.Figures) > 0 {
				var figBuf strings.Builder
				figBuf.WriteString(body.HTML)
				for _, fig := range sec.Figures {
					if fig.AssetRef == "" {
						continue
					}
					figBuf.WriteString(openxml.RenderEngineeringFigureBlock(fig))
					stats.Figures++
					stats.AssetRefs = append(stats.AssetRefs, fig.AssetRef)
				}
				combinedHTML = figBuf.String()
			}
			if layout == nil {
				sb.WriteString(combinedHTML)
			} else if err := layout.writeBody(&sb, sec.NodeID, combinedHTML); err != nil {
				return "", HTMLStats{}, err
			}
			stats.Paragraphs += body.Paragraphs
			stats.Tables += body.Tables
			stats.Figures += body.Figures
			stats.Chars += body.Chars
			stats.AssetRefs = append(stats.AssetRefs, body.AssetRefs...)
			writeRulePageAnchors(&sb, "E", sec.PageEnds)
			continue
		}

		writeMarkdownSection(&sb, sec, &stats, feasibilityReport)
		writeRulePageAnchors(&sb, "E", sec.PageEnds)
	}

	if len(issues) != 0 {
		return "", HTMLStats{}, &InvalidSectionBodyError{Issues: issues}
	}
	return sb.String(), stats, nil
}

func writeMarkdownSection(output *strings.Builder, section Section, stats *HTMLStats, feasibilityReport bool) {
	segments := []string{section.Content}
	var guidance []feasibility.ImageGuidance
	if feasibilityReport {
		segments, guidance = feasibility.SplitImageGuidance(section.Content)
	}
	stats.Chars += len([]rune(section.Content))
	for i, segment := range segments {
		blocks := openxml.ParseMarkdown(segment)
		if i == len(segments)-1 && len(section.Figures) > 0 {
			blocks.Figures = append(blocks.Figures, section.Figures...)
		}
		id := section.NodeID
		if i > 0 {
			id = fmt.Sprintf("%s_part_%d", id, i+1)
		}
		output.WriteString(openxml.RenderSection(id, blocks))
		stats.Paragraphs += len(blocks.Paragraphs)
		stats.Tables += len(blocks.Tables)
		stats.Figures += len(blocks.Figures)
		for _, figure := range blocks.Figures {
			if figure.AssetRef != "" {
				stats.AssetRefs = append(stats.AssetRefs, figure.AssetRef)
			}
		}
		if i < len(guidance) {
			box := guidance[i]
			fmt.Fprintf(output, "<!-- milobid:block -->\n<table data-yb-feasibility-image-guidance=\"true\"><tbody><tr><td><p>%s</p><p>%s</p></td></tr></tbody></table>\n",
				html.EscapeString(box.Title), html.EscapeString(box.Description))
			stats.Tables++
		}
	}
}

// prepareTemplate 准备导出模板源文件。
//
// 只返回源路径：实际复制到助手工作区由 ExecuteWithFiles 完成。
func (s *Service) prepareTemplate(ctx context.Context, req Request) (string, func(), error) {
	// 指定了模板路径
	if req.TemplatePath != "" {
		if _, err := os.Stat(req.TemplatePath); err != nil {
			return "", func() {}, fmt.Errorf("模板文件不存在: %w", err)
		}
		return req.TemplatePath, func() {}, nil
	}

	// 用内置空模板
	builtin := filepath.Join(s.templatesDir, "blank.docx")
	if _, err := os.Stat(builtin); err == nil {
		return builtin, func() {}, nil
	}

	return "", func() {}, fmt.Errorf(
		"未找到导出模板。请先在「模版设置」中创建或上传一个 .docx 模板，" +
			"模板里需要有一个 tag 为 milobid:body:technical-plan 的块级内容控件作为正文插入位置")
}

func buildFileName(projectName, documentType string) string {
	if documentType == "" {
		documentType = "技术方案"
	}
	name := strings.TrimSpace(projectName)
	if name == "" {
		name = documentType
	}
	// 清理文件名里的非法字符
	safe := make([]rune, 0, len(name))
	for _, r := range name {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			safe = append(safe, '_')
		default:
			safe = append(safe, r)
		}
	}
	base := strings.TrimSpace(string(safe))
	if len([]rune(base)) > 60 {
		base = string([]rune(base)[:60])
	}
	return fmt.Sprintf("%s_%s_%s.docx", base, documentType, time.Now().Format("20060102_1504"))
}
