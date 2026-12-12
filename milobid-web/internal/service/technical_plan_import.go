package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/docparse"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/store"
)

// ImportResult 是文档导入结果。
//
// 字段名与前端期望的一致（success / markdown / message）。
type ImportResult struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	// Markdown 是解析后的正文
	Markdown string `json:"markdown"`
	// FileName 原始文件名
	FileName string `json:"fileName"`
	// ParserLabel 用了哪个解析器
	ParserLabel string `json:"parserLabel"`
	// AssetID 保存成的资产 ID
	AssetID string `json:"assetId"`
	// Chars 字数
	Chars int `json:"chars"`
}

const legacyTenderAssetName = "tender.md"

var (
	ErrTenderNotFound       = errors.New("尚未导入招标文件")
	ErrTenderSourceNotFound = errors.New("未找到该招标源文件")
	ErrTenderSourceChanged  = errors.New("招标文件已变更，请重新识别标段")
)

type parsedTenderSource struct {
	path         string
	file         TenderFile
	markdown     string
	fullMarkdown string
}

// ImportTender 解析新增招标文件并追加到已保存的来源列表。
func (s *TechnicalPlanService) ImportTender(ctx context.Context, tenantID, projectID, ownerID string, paths []string) (*ImportResult, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("未提供文件")
	}

	additions := make([]parsedTenderSource, 0, len(paths))
	for _, path := range paths {
		name := filepath.Base(path)
		result, err := s.parseTender(ctx, tenantID, path)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", name, err)
		}
		markdown := strings.TrimSpace(result.Markdown)
		if markdown == "" {
			continue
		}
		additions = append(additions, parsedTenderSource{
			path: path, markdown: markdown, fullMarkdown: strings.TrimSpace(result.FullMarkdown),
			file: TenderFile{
				FileName: name, DocRole: DetectDocRole(name, result.ParserLabel), ParserLabel: result.ParserLabel,
				ContentHash: hashString(markdown), MarkdownChars: int32(utf8.RuneCountInString(markdown)),
			},
		})
	}

	var saved *ImportResult
	err := s.mutateTender(ctx, tenantID, projectID, func(tx pgx.Tx, meta store.TechnicalPlanMetum, assets *artifact.Service, scope storage.Scope) error {
		files := parseTenderFiles(meta.TenderFiles, meta)
		parts, err := readTenderSources(ctx, assets, scope, files)
		if err != nil {
			return err
		}
		seen := make(map[[2]string]bool, len(files)+len(additions))
		for _, file := range files {
			seen[[2]string{file.FileName, file.ContentHash}] = true
		}

		stamp := time.Now().UTC().Format(time.RFC3339Nano)
		added, skipped := 0, 0
		for _, source := range additions {
			file := source.file
			key := [2]string{file.FileName, file.ContentHash}
			if seen[key] {
				skipped++
				continue
			}
			file.ID = uuid.NewString()
			file.MarkdownPath = "tender-sources/" + file.ID + ".md"
			file.ImportedAt, file.UpdatedAt = stamp, stamp
			if file.DocRole == "" {
				file.DocRole = DetectDocRole(file.FileName, file.ParserLabel)
			}

			originalAssetName, err := storeTenderOriginal(ctx, assets, scope, ownerID, source.path, file)
			if err != nil {
				return err
			}
			if strings.EqualFold(filepath.Ext(file.FileName), ".docx") {
				file.SourceDocxPath = originalAssetName
			}
			if _, err := storeMarkdownAsset(ctx, assets, scope, ownerID, file.MarkdownPath, source.markdown); err != nil {
				return err
			}
			if source.fullMarkdown != "" {
				file.FullMarkdownPath = "tender-sources/" + file.ID + ".full.md"
				if _, err := storeMarkdownAsset(ctx, assets, scope, ownerID, file.FullMarkdownPath, source.fullMarkdown); err != nil {
					return err
				}
			}
			files = append(files, file)
			parts = append(parts, source.markdown)
			seen[key] = true
			added++
		}
		if added == 0 {
			message := "未导入文件"
			if skipped > 0 {
				message = fmt.Sprintf("已跳过 %d 份重复文件", skipped)
			}
			saved = &ImportResult{Message: message}
			return nil
		}
		message := fmt.Sprintf("已解析 %d 份招标文件", added)
		if skipped > 0 {
			message += fmt.Sprintf("，跳过 %d 份重复文件", skipped)
		}
		saved, err = saveTenderSources(ctx, tx, assets, scope, ownerID, files, parts, message)
		return err
	})
	return saved, err
}

// UpdateTenderDocRole 手动调整某个已上传招标资料的角色标签（tender | boq | drawing | addendum）。
func (s *TechnicalPlanService) UpdateTenderDocRole(ctx context.Context, tenantID, projectID, sourceID, docRole string) error {
	normalized, ok := NormalizeDocRole(docRole)
	if !ok {
		return fmt.Errorf("无效的资料角色：%s", docRole)
	}
	return s.mutateTender(ctx, tenantID, projectID, func(tx pgx.Tx, meta store.TechnicalPlanMetum, _ *artifact.Service, scope storage.Scope) error {
		files := parseTenderFiles(meta.TenderFiles, meta)
		found := false
		stamp := time.Now().UTC().Format(time.RFC3339Nano)
		for i := range files {
			if files[i].ID == sourceID {
				files[i].DocRole = normalized
				files[i].UpdatedAt = stamp
				found = true
				break
			}
		}
		if !found {
			return ErrTenderSourceNotFound
		}
		raw, err := json.Marshal(files)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE technical_plan_meta SET tender_files = $3, updated_at = now()
WHERE project_id = $1 AND tenant_id = $2`, scope.ProjectID, scope.TenantID, raw)
		return err
	})
}

func storeTenderOriginal(ctx context.Context, assets *artifact.Service, scope storage.Scope, ownerID, path string, source TenderFile) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("读取招标原件失败: %w", err)
	}
	defer file.Close()
	name := "tender-original/" + source.ID + "/" + source.FileName
	_, err = assets.Put(ctx, artifact.PutRequest{
		Scope: scope, OwnerID: ownerID, Name: name, Kind: artifact.KindTender,
		Content: file, Source: "upload",
	})
	return name, err
}

// mutateTender 串行化同一项目的招标文件增删和标段切换。
func (s *TechnicalPlanService) mutateTender(ctx context.Context, tenantID, projectID string, mutate func(pgx.Tx, store.TechnicalPlanMetum, *artifact.Service, storage.Scope) error) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	if err := s.ensureProject(ctx, tid, pid); err != nil {
		return err
	}
	scope := storage.Scope{TenantID: tid.String(), ProjectID: pid.String()}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		meta, err := s.q.WithTx(tx).EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{ProjectID: pid, TenantID: tid})
		if err != nil {
			return fmt.Errorf("初始化技术方案失败: %w", err)
		}
		return mutate(tx, meta, s.artifacts.WithTx(tx), scope)
	})
}

func readTenderSources(ctx context.Context, assets *artifact.Service, scope storage.Scope, files []TenderFile) ([]string, error) {
	parts := make([]string, 0, len(files))
	for _, file := range files {
		markdown, err := readTenderAsset(ctx, assets, scope, file.MarkdownPath)
		if err != nil {
			return nil, fmt.Errorf("读取招标文件 %s 失败: %w", file.FileName, err)
		}
		parts = append(parts, markdown)
	}
	return parts, nil
}

func saveTenderSources(ctx context.Context, tx pgx.Tx, assets *artifact.Service, scope storage.Scope, ownerID string, files []TenderFile, parts []string, message string) (*ImportResult, error) {
	markdown := strings.Join(parts, "\n\n")
	var assetName, assetID, hash, parserLabel string
	if len(files) > 0 {
		assetName = "tenders/" + uuid.NewString() + ".md"
		var err error
		assetID, err = storeMarkdownAsset(ctx, assets, scope, ownerID, assetName, markdown)
		if err != nil {
			return nil, err
		}
		hash = hashString(markdown)
		if len(files) == 1 {
			parserLabel = files[0].ParserLabel
		}
	}
	chars := utf8.RuneCountInString(markdown)

	fileList, err := json.Marshal(files)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `
UPDATE technical_plan_meta
SET tender_files = $3, tender_markdown_path = $4, tender_original_markdown_path = $4,
    tender_markdown_hash = $5, tender_original_markdown_hash = $5,
    tender_markdown_chars = $6, tender_original_markdown_chars = $6,
    tender_parser_label = $7, tender_imported_at = CASE WHEN $4 = '' THEN NULL ELSE now() END,
    selected_section_id = '', selected_section_title = '', bid_sections = '[]'::jsonb,
    bid_section_extraction_status = 'idle', bid_section_extraction_error = '',
    extra = (extra - ARRAY[
        'bidSectionMode', 'bidSectionAutoResult', 'bidSectionExtractionTask',
        'bidAnalysisTask', 'bidAnalysisTasks', 'bidAnalysisProgress', 'bidAnalysisSummary',
        'projectOverview', 'techRequirements', 'projectInfo', 'scoringPoints', 'bidAnalysisBySection'
    ]) || CASE WHEN EXISTS (
        SELECT 1 FROM technical_plan_outline_nodes n WHERE n.project_id = $1 AND n.tenant_id = $2
    ) OR EXISTS (
        SELECT 1 FROM bid_documents d
        WHERE d.project_id = $1 AND d.tenant_id = $2 AND d.deleted_at IS NULL
          AND (d.outline_node_count > 0 OR d.content_count > 0)
    ) THEN '{"materialsUpdatedForDrafts": true}'::jsonb ELSE '{}'::jsonb END,
    updated_at = now()
WHERE project_id = $1 AND tenant_id = $2
`, scope.ProjectID, scope.TenantID, fileList, assetName, hash, chars, parserLabel)
	if err != nil {
		return nil, fmt.Errorf("更新招标文件信息失败: %w", err)
	}
	return &ImportResult{
		Success: true, Message: message, Markdown: markdown, FileName: summarizeTenderFiles(files),
		ParserLabel: parserLabel, AssetID: assetID, Chars: chars,
	}, nil
}

func summarizeTenderFiles(files []TenderFile) string {
	if len(files) > 1 {
		return fmt.Sprintf("%d 份招标文件", len(files))
	}
	if len(files) == 1 {
		return files[0].FileName
	}
	return ""
}

// ImportOriginalPlan 导入原方案。
func (s *TechnicalPlanService) ImportOriginalPlan(
	ctx context.Context,
	tenantID, projectID, ownerID string,
	paths []string,
) (*ImportResult, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("未提供文件")
	}

	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureProject(ctx, tid, pid); err != nil {
		return nil, err
	}

	scope := storage.Scope{TenantID: tenantID, ProjectID: projectID}

	path := paths[0]
	if _, statErr := os.Stat(path); statErr != nil {
		return nil, fmt.Errorf("文件不存在")
	}

	result, images, err := docparse.ToMarkdownWithImages(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("解析失败: %w", err)
	}

	fileName := filepath.Base(path)
	chars := utf8.RuneCountInString(result.Markdown)
	var assetID string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := s.q.WithTx(tx)
		if _, err := queries.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{
			ProjectID: pid, TenantID: tid,
		}); err != nil {
			return err
		}
		assets := s.artifacts.WithTx(tx)
		for _, img := range images {
			if _, err := assets.Put(ctx, artifact.PutRequest{
				Scope: scope, OwnerID: ownerID, Name: img.Reference, Kind: artifact.KindImage, MimeType: img.MIME,
				Content: bytes.NewReader(img.Data), Size: int64(len(img.Data)), Source: "upload",
			}); err != nil {
				return fmt.Errorf("保存原方案图片失败：%w", err)
			}
		}
		id, err := storeMarkdownAsset(ctx, assets, scope, ownerID, "original-plan.md", result.Markdown)
		if err != nil {
			return err
		}
		assetID = id
		return queries.UpdateOriginalPlanDocument(ctx, store.UpdateOriginalPlanDocumentParams{
			ProjectID:                 pid,
			TenantID:                  tid,
			OriginalPlanFileName:      fileName,
			OriginalPlanMarkdownPath:  "",
			OriginalPlanMarkdownHash:  hashString(result.Markdown),
			OriginalPlanMarkdownChars: int32(chars),
			OriginalPlanParserLabel:   result.ParserLabel,
		})
	})
	if err != nil {
		return nil, fmt.Errorf("更新原方案信息失败：%w", err)
	}

	return &ImportResult{
		Success:     true,
		Message:     "原方案已导入",
		Markdown:    result.Markdown,
		FileName:    fileName,
		ParserLabel: result.ParserLabel,
		AssetID:     assetID,
		Chars:       chars,
	}, nil
}

// ReadTenderMarkdown 读取当前投标范围使用的招标正文。
func (s *TechnicalPlanService) ReadTenderMarkdown(ctx context.Context, tenantID, projectID string) (string, error) {
	meta, scope, err := s.readTenderMeta(ctx, tenantID, projectID)
	if err != nil {
		return "", err
	}
	return readTenderAsset(ctx, s.artifacts, scope, activeTenderAssetName(meta))
}

// ReadTenderOriginalMarkdown 读取全部来源合并后的招标原文。
func (s *TechnicalPlanService) ReadTenderOriginalMarkdown(ctx context.Context, tenantID, projectID string) (string, error) {
	meta, scope, err := s.readTenderMeta(ctx, tenantID, projectID)
	if err != nil {
		return "", err
	}
	return readTenderAsset(ctx, s.artifacts, scope, originalTenderAssetName(meta))
}

// ReadTenderSourceMarkdown 读取当前项目中指定的招标文件。
func (s *TechnicalPlanService) ReadTenderSourceMarkdown(ctx context.Context, tenantID, projectID, sourceID string) (string, error) {
	meta, scope, err := s.readTenderMeta(ctx, tenantID, projectID)
	if err != nil {
		return "", err
	}
	for _, source := range parseTenderFiles(meta.TenderFiles, meta) {
		if source.ID == sourceID {
			return readTenderAsset(ctx, s.artifacts, scope, source.MarkdownPath)
		}
	}
	return "", ErrTenderSourceNotFound
}

func (s *TechnicalPlanService) readTenderMeta(ctx context.Context, tenantID, projectID string) (store.TechnicalPlanMetum, storage.Scope, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return store.TechnicalPlanMetum{}, storage.Scope{}, err
	}
	meta, err := s.q.GetTechnicalPlanMeta(ctx, store.GetTechnicalPlanMetaParams{ProjectID: pid, TenantID: tid})
	if errors.Is(err, pgx.ErrNoRows) {
		return meta, storage.Scope{}, ErrTenderNotFound
	}
	return meta, storage.Scope{TenantID: tid.String(), ProjectID: pid.String()}, err
}

func activeTenderAssetName(meta store.TechnicalPlanMetum) string {
	if meta.TenderMarkdownPath != "" {
		return meta.TenderMarkdownPath
	}
	if meta.TenderMarkdownHash != "" || meta.TenderMarkdownChars > 0 || meta.TenderImportedAt.Valid || firstTenderFileName(meta.TenderFiles) != "" {
		return legacyTenderAssetName
	}
	return ""
}

func originalTenderAssetName(meta store.TechnicalPlanMetum) string {
	if meta.TenderOriginalMarkdownPath != "" {
		return meta.TenderOriginalMarkdownPath
	}
	return activeTenderAssetName(meta)
}

func readTenderAsset(ctx context.Context, assets *artifact.Service, scope storage.Scope, name string) (string, error) {
	if name == "" {
		return "", ErrTenderNotFound
	}
	rc, _, err := assets.Get(ctx, scope, name, 0)
	if errors.Is(err, artifact.ErrAssetNotFound) {
		return "", ErrTenderNotFound
	}
	if err != nil {
		return "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		return "", fmt.Errorf("读取正文失败: %w", err)
	}
	return string(data), nil
}

// switchTenderAnalysis keeps completed results scoped to the exact lot and source text.
func switchTenderAnalysis(raw []byte, from, to string) ([]byte, error) {
	extra := map[string]any{}
	if err := json.Unmarshal(raw, &extra); err != nil {
		return nil, err
	}
	archived, _ := extra["bidAnalysisBySection"].(map[string]any)
	if archived == nil {
		archived = map[string]any{}
	}
	old := map[string]any{}
	next, _ := archived[to].(map[string]any)
	for _, key := range []string{
		"bidAnalysisTask", "bidAnalysisTasks", "bidAnalysisProgress", "bidAnalysisSummary",
		"projectOverview", "techRequirements", "projectInfo", "scoringPoints",
	} {
		if value, ok := extra[key]; ok {
			old[key] = value
		}
		delete(extra, key)
		if value, ok := next[key]; ok {
			extra[key] = value
		}
	}
	if len(old) > 0 {
		archived[from] = old
	}
	delete(archived, to)
	extra["bidAnalysisBySection"] = archived
	return json.Marshal(extra)
}

// SaveTenderWorkingMarkdown 切换当前工作副本和已选标段。
func (s *TechnicalPlanService) SaveTenderWorkingMarkdown(ctx context.Context, tenantID, projectID, ownerID, expectedOriginalHash, sectionID, sectionTitle, markdown string) error {
	return s.mutateTender(ctx, tenantID, projectID, func(tx pgx.Tx, meta store.TechnicalPlanMetum, assets *artifact.Service, scope storage.Scope) error {
		originalName := originalTenderAssetName(meta)
		if originalName == "" {
			return ErrTenderNotFound
		}
		originalHash := meta.TenderOriginalMarkdownHash
		if originalHash == "" {
			original, err := readTenderAsset(ctx, assets, scope, originalName)
			if err != nil {
				return err
			}
			originalHash = hashString(original)
		}
		if originalHash != expectedOriginalHash {
			return ErrTenderSourceChanged
		}

		workingHash := hashString(markdown)
		selectionChanged := sectionID != meta.SelectedSectionID || workingHash != meta.TenderMarkdownHash
		if !selectionChanged && sectionTitle == meta.SelectedSectionTitle && meta.TenderOriginalMarkdownPath != "" {
			return nil
		}

		originalChars := meta.TenderOriginalMarkdownChars
		if originalChars == 0 {
			originalChars = meta.TenderMarkdownChars
		}
		workingName := originalName
		if workingHash == meta.TenderMarkdownHash {
			workingName = activeTenderAssetName(meta)
		} else if workingHash != originalHash {
			workingName = "tenders/" + uuid.NewString() + ".md"
			if _, err := storeMarkdownAsset(ctx, assets, scope, ownerID, workingName, markdown); err != nil {
				return err
			}
		}
		extra := meta.Extra
		if selectionChanged {
			var err error
			extra, err = switchTenderAnalysis(meta.Extra, meta.SelectedSectionID+":"+meta.TenderMarkdownHash, sectionID+":"+workingHash)
			if err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `
UPDATE technical_plan_meta
SET tender_markdown_path = $3, tender_markdown_hash = $4, tender_markdown_chars = $5,
    tender_original_markdown_path = $6, tender_original_markdown_hash = $7, tender_original_markdown_chars = $8,
    selected_section_id = $9, selected_section_title = $10, extra = $11, updated_at = now()
WHERE project_id = $1 AND tenant_id = $2
`, scope.ProjectID, scope.TenantID, workingName, workingHash, utf8.RuneCountInString(markdown),
			originalName, originalHash, originalChars, sectionID, sectionTitle, extra)
		return err
	})
}

// RemoveTender 移除指定来源并重建合并后的招标正文。
func (s *TechnicalPlanService) RemoveTender(ctx context.Context, tenantID, projectID, ownerID, sourceID string) (*ImportResult, error) {
	var saved *ImportResult
	err := s.mutateTender(ctx, tenantID, projectID, func(tx pgx.Tx, meta store.TechnicalPlanMetum, assets *artifact.Service, scope storage.Scope) error {
		files := parseTenderFiles(meta.TenderFiles, meta)
		remaining := make([]TenderFile, 0, len(files))
		for _, file := range files {
			if file.ID != sourceID {
				remaining = append(remaining, file)
			}
		}
		if len(remaining) == len(files) {
			return ErrTenderSourceNotFound
		}
		parts, err := readTenderSources(ctx, assets, scope, remaining)
		if err != nil {
			return err
		}
		saved, err = saveTenderSources(ctx, tx, assets, scope, ownerID, remaining, parts, "已移除招标文件")
		return err
	})
	return saved, err
}

// saveMarkdownAsset 把 Markdown 存为资产，返回资产 ID。
func (s *TechnicalPlanService) saveMarkdownAsset(
	ctx context.Context,
	scope storage.Scope,
	ownerID, name, content string,
) (string, error) {
	return storeMarkdownAsset(ctx, s.artifacts, scope, ownerID, name, content)
}

func storeMarkdownAsset(ctx context.Context, assets *artifact.Service, scope storage.Scope, ownerID, name, content string) (string, error) {
	asset, err := assets.Put(ctx, artifact.PutRequest{
		Scope:   scope,
		OwnerID: ownerID,
		Name:    name,
		Kind:    artifact.KindTender,
		Content: strings.NewReader(content),
		Size:    int64(len(content)),
		Source:  "upload",
	})
	if err != nil {
		return "", fmt.Errorf("保存正文资产失败: %w", err)
	}
	return asset.ID, nil
}

// hashString 计算内容哈希（用 SHA-256 前 16 字节的十六进制）。
func hashString(s string) string {
	return storage.HashBytes([]byte(s))
}

// SaveSectionContent 保存单节正文。
//
// 用于正文生成完成后回写。
func (s *TechnicalPlanService) SaveSectionContent(
	ctx context.Context,
	tenantID, projectID, nodeID, content string,
) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}

	// 节点 ID 可能是 UUID（数据库主键）或字符串（前端/AI 的 external_id）。
	// 两种都要支持：前端保存正文时传的是它自己生成的 "n1" 这类 ID。
	var nid uuid.UUID
	if parsed, parseErr := uuid.Parse(nodeID); parseErr == nil {
		nid = parsed
		if err := s.q.UpdateOutlineNodeContent(ctx, store.UpdateOutlineNodeContentParams{
			NodeID:    nid,
			ProjectID: pid,
			Content:   content,
		}); err != nil {
			return fmt.Errorf("保存正文失败: %w", err)
		}
	} else {
		// 按 external_id 定位
		found, findErr := s.q.FindOutlineNodeByExternalID(ctx, store.FindOutlineNodeByExternalIDParams{
			TenantID: tid, ProjectID: pid, ExternalID: nodeID,
		})
		if findErr != nil {
			return fmt.Errorf("未找到章节: %s", nodeID)
		}
		nid = found
		if err := s.q.UpdateOutlineNodeContent(ctx, store.UpdateOutlineNodeContentParams{
			NodeID:    nid,
			ProjectID: pid,
			Content:   content,
		}); err != nil {
			return fmt.Errorf("保存正文失败: %w", err)
		}
	}

	// 更新小节状态为 success
	if err := s.q.UpsertContentSection(ctx, store.UpsertContentSectionParams{
		NodeID:    nid,
		ProjectID: pid,
		TenantID:  tid,
		Status:    "success",
		Error:     "",
	}); err != nil {
		s.log.Warn("更新小节状态失败", slog.String("error", err.Error()))
	}

	return nil
}
