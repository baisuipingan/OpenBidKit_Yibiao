package content

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/agent/consistency"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/textutil"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type ConsistencyAuditProgress struct {
	Status           string
	Completed, Total int
	Summary          string
	Remaining        []string
	IssueDetails     []consistency.Issue
}

type ConsistencyAuditOptions struct {
	Sections   []Section
	References []consistency.Section
	Completed  map[string]string
	Check      func(context.Context, []consistency.Section, func(int, int) error, consistency.BatchCheckpoint) (*consistency.Report, error)
	// Repair returns JSON edits limited to exact text replacements for the current section.
	Repair   func(context.Context, string) (string, error)
	Progress func(ConsistencyAuditProgress) error
}

type auditCheckpoint struct {
	SectionIDs   []string
	Report       *consistency.Report
	Batches      map[string]*consistency.Report `json:",omitempty"`
	Repairs      map[string]auditRepair
	Remaining    []string
	IssueDetails []consistency.Issue `json:",omitempty"`
	Complete     bool
}

type auditRepair struct {
	BeforeHash string
	Body       string
}

type auditEdit struct {
	Issue  int    `json:"issue"`
	Before string `json:"before"`
	After  string `json:"after"`
}

const auditCheckpointFile = ".consistency-audit.json"

func RunConsistencyAudit(ctx context.Context, directory string, opts ConsistencyAuditOptions) error {
	workspace, err := OpenLayoutWorkspace(directory, opts.Completed)
	if err != nil {
		return err
	}
	defer workspace.Close()

	sections := make([]consistency.Section, 0, len(opts.Sections))
	ids := make([]string, 0, len(opts.Sections))
	locations := make(map[string]bool)
	for _, section := range opts.Sections {
		if !workspace.CanRepair(section.NodeID) || locations[workspace.files[section.NodeID]] {
			return fmt.Errorf("一致性审计缺少独立的小节文件：%s", section.Title)
		}
		locations[workspace.files[section.NodeID]] = true
		ids = append(ids, section.NodeID)
		sections = append(sections, consistency.Section{NodeID: section.NodeID, Title: section.Title, Content: opts.Completed[section.NodeID]})
	}

	checkpoint := auditCheckpoint{SectionIDs: ids, Repairs: make(map[string]auditRepair)}
	if data, err := workspace.root.ReadFile(auditCheckpointFile); err == nil {
		if err := json.Unmarshal(data, &checkpoint); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if !slices.Equal(checkpoint.SectionIDs, ids) {
		return fmt.Errorf("一致性审计的章节范围已变更，请重新生成正文")
	}
	save := func() error {
		data, err := json.Marshal(checkpoint)
		if err != nil {
			return err
		}
		return workspace.replace(auditCheckpointFile, data)
	}
	publish := opts.Progress
	if checkpoint.Complete {
		return publish(checkpoint.progress())
	}
	if checkpoint.Batches == nil {
		checkpoint.Batches = make(map[string]*consistency.Report)
	}
	checkpointBatch := func(key string, check func() (*consistency.Report, error)) (*consistency.Report, error) {
		if saved := checkpoint.Batches[key]; saved != nil {
			return saved, nil
		}
		report, err := check()
		if err != nil {
			return nil, err
		}
		checkpoint.Batches[key] = report
		return report, save()
	}

	if checkpoint.Report == nil {
		progress := ConsistencyAuditProgress{Status: "extracting"}
		if err := publish(progress); err != nil {
			return err
		}
		checkpoint.Report, err = opts.Check(ctx, append(slices.Clone(sections), opts.References...), func(done, total int) error {
			progress.Completed, progress.Total = done, total
			return publish(progress)
		}, checkpointBatch)
		if err != nil {
			return err
		}
		if err := save(); err != nil {
			return err
		}
	}

	if err := publish(ConsistencyAuditProgress{Status: "running", Summary: fmt.Sprintf("发现 %d 项，正在核对修复", len(checkpoint.Report.Issues))}); err != nil {
		return err
	}
	changed := false
	for i, section := range sections {
		if err := ctx.Err(); err != nil {
			return err
		}
		saved, exists := checkpoint.Repairs[section.NodeID]
		if !exists {
			body, err := auditSectionRepair(ctx, opts, section, checkpoint.Report.Issues)
			if err != nil {
				return fmt.Errorf("一致性修复「%s」失败：%w", section.Title, err)
			}
			saved = auditRepair{BeforeHash: storage.HashBytes([]byte(section.Content)), Body: body}
			checkpoint.Repairs[section.NodeID] = saved
			if err := save(); err != nil {
				return err
			}
		}
		if saved.Body != "" {
			if err := workspace.ReplaceSection(section.NodeID, saved.BeforeHash, saved.Body); err != nil {
				return err
			}
			sections[i].Content = saved.Body
			changed = true
		}
	}

	report := checkpoint.Report
	if changed {
		if err := publish(ConsistencyAuditProgress{Status: "running", Summary: "正在复核修复后的正文"}); err != nil {
			return err
		}
		report, err = opts.Check(ctx, append(slices.Clone(sections), opts.References...), nil, checkpointBatch)
		if err != nil {
			return err
		}
	}
	checkpoint.IssueDetails = report.Issues
	checkpoint.Remaining = nil
	for _, issue := range checkpoint.IssueDetails {
		checkpoint.Remaining = append(checkpoint.Remaining, issue.Description)
	}
	checkpoint.Complete = true
	checkpoint.Batches = nil
	if err := save(); err != nil {
		return err
	}
	return publish(checkpoint.progress())
}

func (c auditCheckpoint) progress() ConsistencyAuditProgress {
	fixed := 0
	for _, repair := range c.Repairs {
		if repair.Body != "" {
			fixed++
		}
	}
	return ConsistencyAuditProgress{
		Status: "completed", Remaining: c.Remaining, IssueDetails: c.IssueDetails,
		Summary: fmt.Sprintf("修复 %d 个小节，仍有 %d 项待人工复核", fixed, len(c.Remaining)),
	}
}

func auditSectionRepair(ctx context.Context, opts ConsistencyAuditOptions, section consistency.Section, issues []consistency.Issue) (string, error) {
	relevant := make([]consistency.Issue, 0)
	for _, issue := range issues {
		if strings.TrimSpace(issue.Suggestion) != "" && slices.ContainsFunc(issue.Evidence, func(e consistency.Evidence) bool {
			return e.SectionID == section.NodeID && strings.TrimSpace(e.Quote) != ""
		}) {
			relevant = append(relevant, issue)
		}
	}
	if len(relevant) == 0 {
		return "", nil
	}
	issueJSON, err := json.Marshal(relevant)
	if err != nil {
		return "", err
	}
	body, _, err := openxml.DecodeRestrictedBody(section.Content)
	if err != nil {
		return "", err
	}
	prompt := fmt.Sprintf(`你在校对投标正文的一致性。仅针对下列问题中属于当前小节且有原文证据的内容，按统一建议精确替换错误事实。全局事实优先。条件、时间、范围不同的值按原文保留。
当前小节 ID 为 %s。若与已完成的只读小节存在矛盾，以全局事实和只读小节为依据。问题数组（issue 从 1 开始）：
%s
本节 HTML：
%s
只返回 JSON {"edits":[{"issue":1,"before":"原文引证中可唯一匹配的一段文字","after":"保持原句信息并修正该取值的文字"}]}。before 须完整出现在该问题的当前小节证据中，也须属于单个 HTML 文本节点。保持修改范围最小，禁止修改图片、图注、链接、标签和属性。无法唯一定位或已正确时返回空 edits。`, section.NodeID, issueJSON, body.HTML)
	reply, err := opts.Repair(ctx, prompt)
	if err != nil {
		return "", err
	}
	var result struct {
		Edits []auditEdit `json:"edits"`
	}
	if err := json.Unmarshal([]byte(textutil.StripCodeFence(reply)), &result); err != nil {
		return "", fmt.Errorf("读取审计修复结果：%w", err)
	}
	if result.Edits == nil {
		return "", fmt.Errorf("审计修复结果缺少 edits 数组")
	}
	return applyAuditEdits(section.NodeID, body.HTML, relevant, result.Edits)
}

func applyAuditEdits(sectionID, source string, issues []consistency.Issue, edits []auditEdit) (string, error) {
	nodes, err := parseWordRepairFragment(source)
	if err != nil {
		return "", err
	}
	var textNodes []*html.Node
	var collect func(*html.Node)
	collect = func(node *html.Node) {
		switch node.DataAtom {
		case atom.Figure, atom.Img, atom.Figcaption, atom.A, atom.Template:
			return
		}
		if node.Type == html.TextNode {
			textNodes = append(textNodes, node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			collect(child)
		}
	}
	for _, node := range nodes {
		collect(node)
	}

	changed := false
	for _, edit := range edits {
		before := strings.TrimSpace(edit.Before)
		after := strings.TrimSpace(edit.After)
		if edit.Issue < 1 || edit.Issue > len(issues) || before == "" || after == "" || before == after {
			continue
		}
		issue := issues[edit.Issue-1]
		if !slices.ContainsFunc(issue.Evidence, func(e consistency.Evidence) bool {
			return e.SectionID == sectionID && strings.Contains(e.Quote, before)
		}) {
			continue
		}
		var target *html.Node
		matches := 0
		for _, node := range textNodes {
			if count := strings.Count(node.Data, before); count > 0 {
				matches += count
				target = node
			}
		}
		if matches == 1 {
			target.Data = strings.Replace(target.Data, before, after, 1)
			changed = true
		}
	}
	if !changed {
		return "", nil
	}
	var updated strings.Builder
	for _, node := range nodes {
		if err := html.Render(&updated, node); err != nil {
			return "", err
		}
	}
	normalized, err := NormalizeSectionBody(BodyFormatHTML, updated.String())
	return normalized.Content, err
}
