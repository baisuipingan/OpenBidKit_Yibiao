package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/blind"
	"github.com/patrick/yibiao-web/internal/service/textutil"
)

const blindEditInstructions = `你负责根据暗标复核结果对 Word 副本提出最小文字修改。材料包括程序修复后的逐段文本、待复核问题和招标条款结论。
只处理可以有把握修复的内容，例如删除身份信息或更正写错的工程名称。事实不确定、章节重排、页码与格式、图片画面、需要重写整段的内容交给人工处理。
提交一个 JSON 对象，字段 summary 是简短说明，edits 是修改数组。每项包括 issue（问题编号）、op、target（段落或图片编号）、find、replace。
op 支持 replace、delete_paragraph、clear_image_alt。replace 的 find 必须是目标段内唯一出现的逐字原文，replace 可为空。delete_paragraph 的 find 是完整段落文本，不含编号或标注。清除图片替代文字时用 clear_image_alt，target 为图片编号。不要杜撰文字、编号或身份事实。最多提交 30 处。没有能自动修的问题时返回空数组。`

type blindAIFix struct {
	Status  string              `json:"status"`
	Summary string              `json:"summary,omitempty"`
	Error   string              `json:"error,omitempty"`
	Edits   []blind.AppliedEdit `json:"edits,omitempty"`
}

func (h *Blind) aiFix(ctx context.Context, opts blind.InspectOptions, original string, report *blind.FixReport, review blindReviewView) (blindAIFix, error) {
	result := blindAIFix{Status: "success"}
	if len(review.Issues) == 0 {
		result.Summary = "没有需要 AI 修复的问题"
		return result, nil
	}
	provider, model, err := h.settings.Provider(ctx, opts.TenantID)
	if err != nil {
		return result, err
	}
	dump, err := h.svc.Dump(ctx, opts)
	if err != nil {
		return result, err
	}
	input, err := json.Marshal(map[string]any{"issues": review.Issues, "review": review.Review, "document": dump})
	if err != nil {
		return result, err
	}
	response, err := h.agent.RunTextTask(ctx, agent.TextTaskSpec{
		Provider: provider, Model: model, System: blindEditInstructions, Prompt: string(input), MaxTokens: 6000,
	})
	if err != nil {
		return result, err
	}

	var proposal struct {
		Summary string               `json:"summary"`
		Edits   []blind.DocumentEdit `json:"edits"`
	}
	if err := json.Unmarshal([]byte(textutil.StripCodeFence(response.Text)), &proposal); err != nil {
		return result, errors.New("AI 未返回可执行的修改方案")
	}
	result.Summary = strings.TrimSpace(proposal.Summary)
	if len(proposal.Edits) == 0 {
		return result, nil
	}
	if len(proposal.Edits) > 30 {
		return result, errors.New("AI 修改超过 30 处，请缩小修复范围")
	}
	ids := make(map[string]bool, len(review.Issues))
	for _, issue := range review.Issues {
		ids[issue.ID] = true
	}
	for _, edit := range proposal.Edits {
		if !ids[edit.Issue] {
			return result, fmt.Errorf("AI 修改引用了不存在的问题编号 %s", edit.Issue)
		}
	}
	candidate, err := os.CreateTemp(filepath.Dir(opts.DocxPath), "blind-ai-fix-*.docx")
	if err != nil {
		return result, err
	}
	_ = candidate.Close()
	defer os.Remove(candidate.Name())
	edits, err := h.svc.Edit(ctx, opts, original, candidate.Name(), proposal.Edits)
	if err != nil {
		return result, err
	}
	for _, edit := range edits {
		if edit.OK {
			result.Edits = append(result.Edits, edit)
		}
	}
	if len(result.Edits) == 0 {
		return result, errors.New("AI 提出的修改未能在文档中定位")
	}

	finalOpts := opts
	finalOpts.DocxPath = candidate.Name()
	after, err := h.svc.Inspect(ctx, finalOpts)
	if err != nil {
		return result, err
	}
	prior := make(map[string]int, len(report.After.Groups))
	for _, group := range report.After.Groups {
		prior[group.RuleID] += group.Count
	}
	for _, group := range after.Groups {
		prior[group.RuleID] -= group.Count
		if prior[group.RuleID] < 0 {
			return result, fmt.Errorf("AI 修复后新增了检查问题：%s", group.RuleTitle)
		}
	}
	if err := os.Rename(candidate.Name(), opts.DocxPath); err != nil {
		return result, err
	}
	report.After = *after
	if info, err := os.Stat(opts.DocxPath); err == nil {
		report.OutputBytes = info.Size()
	}
	return result, nil
}

func formatAIFixItems(review blindReviewView, ai blindAIFix) []map[string]any {
	byIssue := make(map[string][]blind.AppliedEdit)
	for _, edit := range ai.Edits {
		byIssue[edit.Issue] = append(byIssue[edit.Issue], edit)
	}
	items := make([]map[string]any, 0, len(review.Issues))
	for _, issue := range review.Issues {
		if issue.Kind == "rule" && len(byIssue[issue.ID]) == 0 {
			continue
		}
		edits := byIssue[issue.ID]
		if edits == nil {
			edits = []blind.AppliedEdit{}
		}
		fixed := min(len(edits), issue.Count)
		pending := issue.Count - fixed
		reason := ""
		if pending > 0 {
			reason = firstNonEmptyStr(ai.Error, "需要在 Word 中人工核对")
		}
		items = append(items, map[string]any{
			"id": issue.ID, "category": issue.Category, "severity": issue.Severity, "message": issue.Message,
			"count": issue.Count, "fixed": fixed, "pending": pending, "reason": reason, "suggestion": issue.Hint,
			"pendingOccurrences": issue.Occurrences, "edits": edits,
		})
	}
	return items
}

func (h *Blind) runProgramFix(ctx context.Context, opts blind.FixOptions, inspectOpts blind.InspectOptions) (*blind.FixReport, error) {
	if len(opts.FixRules) != 0 {
		return h.svc.Fix(ctx, opts)
	}
	if err := copyFile(opts.SourcePath, opts.OutputPath); err != nil {
		return nil, err
	}
	report, err := h.svc.Inspect(ctx, inspectOpts)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(opts.OutputPath)
	if err != nil {
		return nil, err
	}
	result := &blind.FixReport{After: *report, SourceBytes: info.Size(), OutputBytes: info.Size(), Fixes: map[string]int{}}
	result.Validation.SkippedReason = "没有勾选程序修复项"
	return result, nil
}
