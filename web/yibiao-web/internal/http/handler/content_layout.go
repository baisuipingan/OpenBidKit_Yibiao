package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/export"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/render"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/textutil"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type contentLayoutServices struct {
	export *Export
	render *render.Client
	agent  *agent.Service
}

func (h *Content) SetLayoutServices(exports *Export, renderer *render.Client, agentSvc *agent.Service) {
	h.layout = contentLayoutServices{export: exports, render: renderer, agent: agentSvc}
}

type layoutRepair struct {
	Gap   render.WordLayoutGap `json:"gap"`
	Text  string               `json:"text,omitempty"`
	Error string               `json:"error,omitempty"`
}

type layoutApply struct {
	OriginalHash string `json:"original_hash"`
	Content      string `json:"content"`
}

type layoutCheckpoint struct {
	Fingerprint string                 `json:"fingerprint,omitempty"`
	Status      string                 `json:"status,omitempty"`
	Repairs     []layoutRepair         `json:"repairs,omitempty"`
	Apply       map[string]layoutApply `json:"apply,omitempty"`
	Remaining   []render.WordLayoutGap `json:"remaining,omitempty"`
}

func (h *Content) contentLayoutStage(enabled bool, tenantID, projectID, userID, facts string, provider agent.Provider, model agent.ModelConfig, sections []content.Section) func(context.Context, string, content.ProgressSnapshot) error {
	if !enabled {
		return nil
	}
	return func(ctx context.Context, directory string, snapshot content.ProgressSnapshot) error {
		publish := func(progress service.ContentLayoutProgress) error {
			task, err := h.planSvc.PersistContentLayoutProgress(ctx, tenantID, projectID, snapshot.TaskID, progress)
			if err != nil {
				return err
			}
			h.publishContentTask(tenantID, userID, projectID, map[string]any{
				"task":               task,
				"technicalPlanPatch": map[string]any{"contentGenerationTask": task, "contentGenerationSections": snapshot.Sections},
			})
			return nil
		}
		checkpoint := layoutCheckpoint{}
		err := h.runContentLayout(ctx, directory, snapshot, &checkpoint, publish, sections, facts, provider, model, tenantID, projectID, userID)
		if err != nil && ctx.Err() == nil {
			progress := checkpoint.progress("格式自检失败，可重试：" + err.Error())
			progress.Error = err.Error()
			if publishErr := publish(progress); publishErr != nil {
				h.logger.Warn("记录格式自检失败状态失败", "task_id", snapshot.TaskID, "error", publishErr)
			}
		}
		return err
	}
}

func (h *Content) runContentLayout(
	ctx context.Context, directory string, snapshot content.ProgressSnapshot, checkpoint *layoutCheckpoint,
	publish func(service.ContentLayoutProgress) error, sections []content.Section, facts string, provider agent.Provider,
	model agent.ModelConfig, tenantID, projectID, userID string,
) error {
	if h.layout.export == nil || h.layout.export.svc == nil || h.layout.render == nil || h.layout.agent == nil {
		return fmt.Errorf("格式自检服务尚未部署")
	}
	workspace, err := content.OpenLayoutWorkspace(directory, snapshot.Completed)
	if err != nil {
		return err
	}
	defer workspace.Close()
	if err := workspace.LoadCheckpoint(checkpoint); err != nil {
		return fmt.Errorf("读取格式自检进度失败：%w", err)
	}
	if checkpoint.Status == "applying" || checkpoint.Status == "completed" {
		return finishLayoutRepairs(ctx, workspace, checkpoint, publish)
	}

	if err := publish(checkpoint.progress("正在组装自检文档")); err != nil {
		return err
	}
	state, err := h.planSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return err
	}
	for i := range state.Outline {
		if body, ok := snapshot.Completed[state.Outline[i].NodeID]; ok {
			state.Outline[i].Content = body
		}
	}
	req := export.Request{TenantID: tenantID, ProjectID: projectID, OwnerID: userID}
	if err := h.layout.export.prepareTechnicalExport(ctx, &req, exportRequest{}, state); err != nil {
		return err
	}
	targets := make(map[string]bool, len(snapshot.Completed))
	for id := range snapshot.Completed {
		if workspace.CanRepair(id) {
			targets[id] = true
		}
	}

	data, err := json.Marshal([]any{req.Sections, req.Format, req.AIOnlyFormat, req.BusinessTemplate, targets, facts})
	if err != nil {
		return err
	}
	fingerprint := storage.HashBytes(data)
	if checkpoint.Fingerprint != fingerprint {
		*checkpoint = layoutCheckpoint{Status: "checking", Fingerprint: fingerprint}
		if err := publish(checkpoint.progress("正在检测页栏留白")); err != nil {
			return err
		}
		gaps, err := h.layout.export.svc.MeasureLayout(ctx, req, h.layout.render, targets)
		if err != nil {
			return err
		}
		seen := make(map[[2]string]bool, len(gaps))
		for _, gap := range gaps {
			key := [2]string{gap.SectionID, fmt.Sprint(gap.BlockIndex)}
			if !targets[gap.SectionID] || gap.SuggestedWords <= 0 || seen[key] {
				continue
			}
			seen[key] = true
			checkpoint.Repairs = append(checkpoint.Repairs, layoutRepair{Gap: gap})
		}
		checkpoint.Status = "supplementing"
		if err := workspace.SaveCheckpoint(checkpoint); err != nil {
			return err
		}
	}

	if len(checkpoint.Repairs) == 0 {
		checkpoint.Status = "completed"
		return finishLayoutRepairs(ctx, workspace, checkpoint, publish)
	}
	byID := make(map[string]content.Section, len(sections))
	for _, section := range sections {
		byID[section.NodeID] = section
	}
	blocks := make(map[string][]*html.Node)
	checkpoint.Status = "supplementing"
	if err := publish(checkpoint.progress("正在补写排版留白")); err != nil {
		return err
	}
	for i := range checkpoint.Repairs {
		if err := ctx.Err(); err != nil {
			return err
		}
		repair := &checkpoint.Repairs[i]
		id := repair.Gap.SectionID
		if blocks[id] == nil {
			body, marked, err := openxml.DecodeRestrictedBody(snapshot.Completed[id])
			if err != nil || !marked {
				return fmt.Errorf("格式自检小节正文已变更：%s", byID[id].Title)
			}
			blocks[id], err = export.LayoutBodyBlocks(body.HTML)
			if err != nil {
				return err
			}
		}
		if repair.Text != "" || repair.Error != "" {
			continue
		}
		text, reason, err := h.generateLayoutParagraph(ctx, tenantID, projectID, facts, provider, model, byID[id], blocks[id], repair.Gap)
		if err != nil {
			return fmt.Errorf("补写小节 %s：%w", byID[id].Title, err)
		}
		repair.Text, repair.Error = text, reason
		if err := workspace.SaveCheckpoint(checkpoint); err != nil {
			return err
		}
		if err := publish(checkpoint.progress("正在补写排版留白")); err != nil {
			return err
		}
	}

	apply, err := buildLayoutRepairs(snapshot.Completed, blocks, checkpoint.Repairs)
	if err != nil {
		return err
	}
	for i := range req.Sections {
		if repair, ok := apply[req.Sections[i].NodeID]; ok {
			req.Sections[i].Content = repair.Content
		}
	}
	checkpoint.Status = "rechecking"
	if err := publish(checkpoint.progress("正在重新导出并复查页栏留白")); err != nil {
		return err
	}
	remaining, err := h.layout.export.svc.MeasureLayout(ctx, req, h.layout.render, targets)
	if err != nil {
		return err
	}
	checkpoint.Status = "applying"
	checkpoint.Apply = apply
	checkpoint.Remaining = remaining
	if err := workspace.SaveCheckpoint(checkpoint); err != nil {
		return err
	}
	return finishLayoutRepairs(ctx, workspace, checkpoint, publish)
}

func (h *Content) generateLayoutParagraph(
	ctx context.Context, tenantID, projectID, facts string, provider agent.Provider, model agent.ModelConfig,
	section content.Section, blocks []*html.Node, gap render.WordLayoutGap,
) (text, reason string, err error) {
	index := gap.BlockIndex
	if index < 0 || index >= len(blocks) {
		return "", "未找到对应的图片块", nil
	}
	caption, image := export.LayoutImageBlock(blocks[index])
	if !image {
		return "", "未找到对应的图片块", nil
	}
	var preceding []string
	for i := index - 1; i >= 0 && len(preceding) < 2; i-- {
		switch blocks[i].DataAtom {
		case atom.P, atom.Ol, atom.Ul:
			preceding = append(preceding, export.LayoutBlockText(blocks[i]))
		}
	}
	slices.Reverse(preceding)
	if len(preceding) == 0 && gap.PrecedingText != "" {
		preceding = append(preceding, gap.PrecedingText)
	}
	maximum := gap.SuggestedWords
	minimum := (maximum*7 + 9) / 10
	spec := agent.TextTaskSpec{
		TenantID: tenantID, ProjectID: projectID, Provider: provider, Model: model,
		System:  "为投标正文图片之前补写一段纯文本，承接前文并自然引出图片。补写与本节写作重点相关的内容，避免重复、套话和无依据的事实、数值或承诺。每个汉字计一字，连续字母或数字计一字，不计标点和空格。只输出一段正文，不用标题、列表、Markdown、HTML 或 LaTeX。",
		Prompt:  fmt.Sprintf("全局事实设定（完整内容）：\n%s\n\n本节：%s\n写作重点：%s\n图片前文：\n%s\n图注：%s\n补写字数：%d～%d 字。", facts, section.Path, section.Description, strings.Join(preceding, "\n"), caption, minimum, maximum),
		Timeout: 90 * time.Second,
	}
	for attempt := 0; attempt < 2; attempt++ {
		reply, err := h.layout.agent.RunTextTask(ctx, spec)
		if err != nil {
			return "", "", err
		}
		text := strings.TrimSpace(reply.Text)
		words := textutil.CountReadableWords(text)
		switch {
		case strings.ContainsAny(text, "<>\r\n`") || strings.HasPrefix(text, "#") || strings.HasPrefix(text, "- "):
			reason = "只输出一段纯文本"
		case words < minimum || words > maximum:
			reason = fmt.Sprintf("补写 %d 字，需要 %d～%d 字", words, minimum, maximum)
		default:
			return text, "", nil
		}
		spec.Prompt += "\n上一轮内容未通过校验：" + reason + "。请重新补写。"
	}
	return "", reason, nil
}

func buildLayoutRepairs(original map[string]string, blocks map[string][]*html.Node, repairs []layoutRepair) (map[string]layoutApply, error) {
	insertions := make(map[string]map[int]string)
	for _, repair := range repairs {
		if repair.Text == "" {
			continue
		}
		id := repair.Gap.SectionID
		if insertions[id] == nil {
			insertions[id] = make(map[int]string)
		}
		insertions[id][repair.Gap.BlockIndex] = repair.Text
	}
	out := make(map[string]layoutApply, len(insertions))
	for id, insert := range insertions {
		var markup strings.Builder
		for index, block := range blocks[id] {
			if text := insert[index]; text != "" {
				fmt.Fprintf(&markup, "<p>%s</p>\n", html.EscapeString(text))
			}
			if err := html.Render(&markup, block); err != nil {
				return nil, err
			}
		}
		body, err := openxml.EncodeRestrictedBody(markup.String())
		if err != nil {
			return nil, err
		}
		out[id] = layoutApply{OriginalHash: storage.HashBytes([]byte(original[id])), Content: body}
	}
	return out, nil
}

func finishLayoutRepairs(ctx context.Context, workspace *content.LayoutWorkspace, checkpoint *layoutCheckpoint, publish func(service.ContentLayoutProgress) error) error {
	for id, repair := range checkpoint.Apply {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := workspace.ReplaceSection(id, repair.OriginalHash, repair.Content); err != nil {
			return err
		}
	}
	checkpoint.Status = "completed"
	checkpoint.Apply = nil
	if err := workspace.SaveCheckpoint(checkpoint); err != nil {
		return err
	}
	progress := checkpoint.progress("格式自检完成")
	switch {
	case len(checkpoint.Repairs) == 0:
		progress.Message += "，未发现需要补写的明显页栏留白"
	default:
		progress.Message += fmt.Sprintf("，已补写 %d 处", len(checkpoint.Repairs)-progress.Unrepaired)
		if progress.Unrepaired > 0 {
			progress.Message += fmt.Sprintf("，%d 处未补写", progress.Unrepaired)
		}
		if len(checkpoint.Remaining) > 0 {
			var locations []string
			for _, gap := range checkpoint.Remaining[:min(6, len(checkpoint.Remaining))] {
				locations = append(locations, fmt.Sprintf("第 %d 页第 %d 栏约 %.1f 厘米", gap.Page, gap.Column, gap.GapCM))
			}
			progress.Message += fmt.Sprintf("。复查仍有 %d 处明显留白（%s）", len(checkpoint.Remaining), strings.Join(locations, "、"))
		} else {
			progress.Message += "。复查未发现需要补写的明显留白"
		}
	}
	return publish(progress)
}

func (c *layoutCheckpoint) progress(message string) service.ContentLayoutProgress {
	status := c.Status
	if status == "" {
		status = "checking"
	} else if status == "applying" {
		status = "rechecking"
	}
	successBySection := make(map[string]bool)
	failed := 0
	for _, repair := range c.Repairs {
		id := repair.Gap.SectionID
		if _, exists := successBySection[id]; !exists {
			successBySection[id] = true
		}
		if repair.Text == "" {
			successBySection[id] = false
		}
		if repair.Error != "" {
			failed++
		}
	}
	completed := 0
	for _, success := range successBySection {
		if success {
			completed++
		}
	}
	return service.ContentLayoutProgress{
		Status: status, Message: message, Completed: completed, Total: len(successBySection),
		Unrepaired: failed, Remaining: len(c.Remaining),
	}
}
