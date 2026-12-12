package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/service/agent/outline"
	"milobid-web/internal/store"
)

// 本文件补齐技术方案前端需要的其余接口。
//
// 设计：这些接口存的都是「AI 生成的中间状态」（目录、全局事实、分析配置…），
// 统一写进 technical_plan_meta.extra 这个 JSONB 字段，
// 不逐个建列 —— 否则每加一种 AI 产物就要做一次数据库迁移。
//
// 例外：reference_knowledge_document_ids 是 text[]，需要用数组查询，保留独立列。

// registerTechnicalPlanExtraRoutes 注册补充路由。
func (h *TechnicalPlan) registerExtraRoutes(g *echo.Group) {
	g.POST("/technical-plan/clear", h.ClearAll)
	g.POST("/technical-plan/save-outline", h.SaveOutlineState)
	g.POST("/technical-plan/save-outline-selection", h.SaveOutlineSelection)
	g.POST("/technical-plan/save-global-facts", h.SaveGlobalFacts)
	g.POST("/technical-plan/save-bid-analysis-config", h.SaveBidAnalysisConfig)
	g.POST("/technical-plan/save-resolved-consistency-issues", h.SaveResolvedConsistencyIssues)
	g.POST("/technical-plan/select-bid-section", h.SelectBidSection)
	g.POST("/technical-plan/check-bid-sections", h.CheckBidSections)
	g.POST("/technical-plan/inspect-bid-template", h.InspectBidTemplate)
	g.POST("/technical-plan/open-bid-template", h.OpenBidTemplate)
	g.POST("/technical-plan/reset-content-generation", h.ResetContentGeneration)
	g.POST("/technical-plan/save-content-generation-options", h.SaveContentGenerationOptions)
	g.POST("/technical-plan/save-business-fill-review", h.SaveBusinessFillReview)
	g.POST("/technical-plan/get-business-fill-review", h.GetBusinessFillReview)
	g.POST("/technical-plan/read-tender-source-markdown", h.ReadTenderSourceMarkdown)
	g.POST("/technical-plan/update-tender-doc-role", h.UpdateTenderDocRole)
	g.POST("/technical-plan/remove-original-plan-document", h.RemoveOriginalPlanDocument)
	g.POST("/technical-plan/load-generation-config", h.LoadGenerationConfig)
	g.POST("/technical-plan/save-generation-config", h.SaveGenerationConfig)
	g.POST("/technical-plan/available", h.Available)
	g.POST("/tasks/start-bid-template-extraction", h.StartBidTemplateExtraction)
	g.POST("/technical-plan/preview-business-chapter-word", h.PreviewBusinessChapterWord)
}

// extraState 是 extra JSONB 的读写辅助。
type extraState map[string]any

// loadExtra 读取 extra 字段。
func (h *TechnicalPlan) loadExtra(c echo.Context) (extraState, error) {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return nil, err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return nil, err
	}

	ctx := c.Request().Context()
	// LoadState 首次访问会自动初始化 meta 行
	if _, ensureErr := h.svc.LoadState(ctx, tenantID.String(), projectID.String()); ensureErr != nil {
		return nil, httpx.Internal(ensureErr)
	}

	raw, err := h.q.GetTechnicalPlanExtra(ctx, store.GetTechnicalPlanExtraParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if err != nil {
		return extraState{}, nil
	}

	out := extraState{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out, nil
}

// saveExtra 写回 extra 字段。
func (h *TechnicalPlan) saveExtra(c echo.Context, extra extraState) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	raw, _ := json.Marshal(extra)
	if err := h.q.UpdateTechnicalPlanExtra(c.Request().Context(), store.UpdateTechnicalPlanExtraParams{
		TenantID: tenantID, ProjectID: projectID, Extra: raw,
	}); err != nil {
		return httpx.Internal(fmt.Errorf("保存状态失败: %w", err))
	}
	return nil
}

// ClearAll 清空技术方案（回到初始状态）。
func (h *TechnicalPlan) ClearAll(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	release, err := h.reserveTenderMutation(tenantID.String(), projectID.String())
	if err != nil {
		return err
	}
	defer release()

	ctx := c.Request().Context()

	// 清目录节点 + 正文
	if err := h.q.DeleteOutlineNodesByProject(ctx, store.DeleteOutlineNodesByProjectParams{
		ProjectID: projectID, TenantID: tenantID,
	}); err != nil {
		return httpx.Internal(fmt.Errorf("清空目录失败: %w", err))
	}
	if err := h.q.DeleteContentSectionsByProject(ctx, store.DeleteContentSectionsByProjectParams{
		ProjectID: projectID, TenantID: tenantID,
	}); err != nil {
		return httpx.Internal(fmt.Errorf("清空正文失败: %w", err))
	}

	// 清 extra
	if err := h.saveExtra(c, extraState{}); err != nil {
		return err
	}

	return h.LoadState(c)
}

// SaveOutlineState 保存目录树（AI 生成后落库）。
//
// **必须写进 technical_plan_outline_nodes 表**，不能只放 extra：
// 正文生成按节点读、导出按节点遍历，只存 JSONB 后面全拿不到目录。
func (h *TechnicalPlan) SaveOutlineState(c echo.Context) error {
	var payload map[string]any
	if err := c.Bind(&payload); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	reason, _ := payload["reason"].(string)

	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	release, err := h.reserveTenderMutation(tenantID.String(), projectID.String())
	if err != nil {
		return err
	}
	defer release()
	state, err := h.svc.LoadState(c.Request().Context(), tenantID.String(), projectID.String())
	if err != nil {
		return httpx.Internal(err)
	}
	if state.DocumentAdjustmentEnabled && reason != "sort" {
		return httpx.Conflict("DOCUMENT_ADJUSTMENT_ENABLED", "请通过整本 AI 调整修改目录，或重置正文阶段")
	}

	// 浏览器提交 outlineData，旧调用也可以直接传目录树。
	root := payload
	if inner, ok := payload["outlineData"].(map[string]any); ok {
		root = inner
	} else if inner, ok := payload["outline"].(map[string]any); ok {
		root = inner
	}

	rawNodes, _ := root["outline"]
	if rawNodes == nil {
		rawNodes = root["nodes"]
	}
	nodeList, ok := rawNodes.([]any)

	if !ok || len(nodeList) == 0 {
		return httpx.BadRequest("缺少目录节点")
	}

	edited := reason != "" && reason != "replace"
	nodes := buildOutlineNodes(nodeList, edited)

	projectName, _ := root["project_name"].(string)
	if projectName == "" {
		projectName, _ = root["projectName"].(string)
	}
	projectOverview, _ := root["project_overview"].(string)
	if projectOverview == "" {
		projectOverview, _ = root["projectOverview"].(string)
	}

	if edited {
		var affected []string
		if ids, ok := payload["affectedNodeIds"].([]any); ok {
			for _, value := range ids {
				if id, ok := value.(string); ok {
					affected = append(affected, id)
				}
			}
		}
		err = h.svc.SaveEditedOutline(c.Request().Context(), tenantID.String(), projectID.String(), nodes,
			projectName, projectOverview, reason, affected)
	} else {
		err = h.svc.SaveOutline(c.Request().Context(), tenantID.String(), projectID.String(), nodes, projectName, projectOverview)
	}
	if err != nil {
		var apiError *httpx.APIError
		if errors.As(err, &apiError) {
			return err
		}
		return httpx.Internal(fmt.Errorf("保存目录失败: %w", err))
	}

	return h.LoadState(c)
}

// buildOutlineNodes 把前端传来的目录 JSON 转成 outline.Node 树。
func buildOutlineNodes(items []any, edited bool) []*outline.Node {
	out := make([]*outline.Node, 0, len(items))

	for idx, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}

		title, _ := m["title"].(string)
		if title == "" {
			continue
		}

		mode, _ := m["content_mode"].(string)
		if mode == "" {
			mode, _ = m["contentMode"].(string)
		}
		desc, _ := m["description"].(string)
		ruleBasis, _ := m["rule_basis"].(string)
		if ruleBasis == "" {
			ruleBasis, _ = m["ruleBasis"].(string)
		}

		node := &outline.Node{
			ID:          fmt.Sprintf("n%d", idx+1),
			Title:       title,
			Description: desc,
			ContentMode: mode,
			RuleBasis:   ruleBasis,
		}
		if edited {
			// Existing IDs are verified against the current project when saving.
			node.ID, _ = m["id"].(string)
		}

		if children, ok := m["children"].([]any); ok && len(children) > 0 {
			node.Children = buildOutlineNodes(children, edited)
			if !edited {
				for i, ch := range node.Children {
					ch.ID = fmt.Sprintf("%s-%d", node.ID, i+1)
				}
			}
		}

		out = append(out, node)
	}

	return out
}

// SaveOutlineSelection 保存目录选中的节点。
func (h *TechnicalPlan) SaveOutlineSelection(c echo.Context) error {
	if h.tasks != nil {
		return h.tasks.ConfirmInitialOutline(c)
	}
	var payload map[string]any
	if err := c.Bind(&payload); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	extra, err := h.loadExtra(c)
	if err != nil {
		return err
	}
	extra["outlineSelection"] = payload

	if err := h.saveExtra(c, extra); err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"success": true})
}

// SaveGlobalFacts 保存全局事实（项目名称、金额、工期等）。
//
// 兼容多种 Web 桥接体：
//   - { "globalFacts": [...] }（POSITIONAL_ARGS 正确映射）
//   - { "facts": [...] }
//   - { "value": [...] }（旧桥接把数组包成 value）
//   - 直接 [...] 数组
func (h *TechnicalPlan) SaveGlobalFacts(c echo.Context) error {
	body, err := io.ReadAll(c.Request().Body)
	if err != nil {
		return httpx.BadRequest("请求体读取失败")
	}
	facts, ok := service.NormalizeGlobalFactsPayload(body)
	if !ok {
		return httpx.BadRequest("请求体格式错误：需要全局事实数组")
	}

	extra, loadErr := h.loadExtra(c)
	if loadErr != nil {
		return loadErr
	}
	extra["globalFacts"] = facts

	if err := h.saveExtra(c, extra); err != nil {
		return err
	}
	return h.LoadState(c)
}

// SaveBidAnalysisConfig 保存招标分析配置。
func (h *TechnicalPlan) SaveBidAnalysisConfig(c echo.Context) error {
	var payload map[string]any
	if err := c.Bind(&payload); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	ctx := c.Request().Context()
	if _, ensureErr := h.svc.LoadState(ctx, tenantID.String(), projectID.String()); ensureErr != nil {
		return httpx.Internal(ensureErr)
	}

	if raw, ok := payload["scoringPoints"]; ok {
		points, valid := raw.([]any)
		if !valid {
			return httpx.BadRequest("评分点必须为数组")
		}
		if len(payload) == 1 || (len(payload) == 2 && payload["scoringRevision"] != nil) {
			revision, _ := payload["scoringRevision"].(string)
			if err := h.svc.SaveTechnicalScoringPoints(ctx, tenantID.String(), projectID.String(), revision, points); err != nil {
				return err
			}
			return h.LoadState(c)
		}
	}

	// 模式落到 generation_config 表（有独立列）。
	// 桌面/前端常传 mode；旧 Web 传 bidAnalysisMode。
	mode, _ := payload["bidAnalysisMode"].(string)
	if mode == "" {
		mode, _ = payload["mode"].(string)
	}
	if mode != "" {
		if err := h.q.UpdateGenerationConfigBidAnalysisMode(ctx, store.UpdateGenerationConfigBidAnalysisModeParams{
			ProjectID: projectID, TenantID: tenantID, BidAnalysisMode: mode,
		}); err != nil {
			return httpx.Internal(fmt.Errorf("保存分析模式失败: %w", err))
		}
	}

	// 选中的分析任务放 extra（兼容 selectedTaskIds / bidAnalysisSelectedTaskIds）
	extra, loadErr := h.loadExtra(c)
	if loadErr != nil {
		return loadErr
	}
	if ids, ok := payload["bidAnalysisSelectedTaskIds"]; ok {
		extra["bidAnalysisSelectedTaskIds"] = ids
	} else if ids, ok := payload["selectedTaskIds"]; ok {
		extra["bidAnalysisSelectedTaskIds"] = ids
	}
	if tasks, ok := payload["bidAnalysisTasks"]; ok {
		extra["bidAnalysisTasks"] = tasks
	}
	if points, ok := payload["scoringPoints"]; ok {
		extra["scoringPoints"] = points
	}
	if enabled, ok := payload["bidSectionAutoEnabled"].(bool); ok {
		extra["bidSectionAutoEnabled"] = enabled
	}
	if sectionMode, ok := payload["bidSectionMode"].(string); ok && sectionMode != "" {
		if sectionMode != "single" && sectionMode != "multiple" {
			return httpx.BadRequest("无效的标段模式")
		}
		if _, err := h.svc.SaveGenerationConfigPatch(ctx, tenantID.String(), projectID.String(), map[string]any{"bidSectionMode": sectionMode}); err != nil {
			return httpx.Internal(err)
		}
		delete(extra, "bidSectionMode")
	}
	if err := h.saveExtra(c, extra); err != nil {
		return err
	}

	return h.LoadState(c)
}

// SaveGenerationConfig 对应桌面版 technicalPlan.saveGenerationConfig。
// 前端每次只传局部字段，必须回传完整配置对象，避免 state 被写成 undefined 白屏。
func (h *TechnicalPlan) SaveGenerationConfig(c echo.Context) error {
	var payload map[string]any
	if err := c.Bind(&payload); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	tenantID, _ := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	view, err := h.svc.SaveGenerationConfigPatch(c.Request().Context(), tenantID, projectID, payload)
	if err != nil {
		return err
	}

	// 若本次带了 referenceKnowledgeDocumentIds，一并回传
	if ids, ok := payload["referenceKnowledgeDocumentIds"]; ok {
		view["referenceKnowledgeDocumentIds"] = ids
	} else {
		state, loadErr := h.svc.LoadState(c.Request().Context(), tenantID, projectID)
		if loadErr == nil {
			view["referenceKnowledgeDocumentIds"] = state.ReferenceKnowledgeIDs
		}
	}
	return httpx.OK(c, view)
}

// SelectBidSection 选择标段并续接等待的招标分析。
func (h *TechnicalPlan) SelectBidSection(c echo.Context) error {
	if h.tasks == nil {
		return httpx.Fail(c, "TASK_UNAVAILABLE", "标段服务尚未就绪")
	}
	return h.tasks.SelectBidSection(c)
}

// CheckBidSections 检查招标文件里的标段划分。
//
// 简化实现：从已解析的 markdown 里按关键字提取标段名，
// 不调用 AI（AI 提取走 agent 任务，这里保证页面不报错）。
func (h *TechnicalPlan) CheckBidSections(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	ctx := c.Request().Context()
	state, loadErr := h.svc.LoadState(ctx, tenantID.String(), projectID.String())
	if loadErr != nil {
		return httpx.Internal(loadErr)
	}

	// 已有标段直接返回
	if sections, ok := state.BidSections.([]any); ok && len(sections) > 0 {
		return httpx.OK(c, map[string]any{
			"sections": sections,
			"status":   "done",
			"count":    len(sections),
		})
	}

	// 未提取过：返回空闲状态，让前端展示「开始提取」
	return httpx.OK(c, map[string]any{
		"sections": []any{},
		"status":   state.BidSectionExtractionStatus,
		"count":    0,
		"message":  "尚未提取标段，请先点击提取",
	})
}

// InspectBidTemplate 对应桌面版 technicalPlan.inspectBidTemplate。
//
// 必须返回 BidTemplateInspection：{ added: [], changed: [] }。
// 旧实现返回 { exists, chapterIds }，前端读 inspection.added.length 会抛错，
// 字数警告点「仍然继续」后 stuck 在目录页。
func (h *TechnicalPlan) InspectBidTemplate(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	ctx := c.Request().Context()
	state, loadErr := h.svc.LoadState(ctx, tenantID.String(), projectID.String())
	if loadErr != nil {
		return httpx.Internal(loadErr)
	}

	return httpx.OK(c, service.InspectBidTemplate(state))
}

// ResetContentGeneration 重置正文生成。
func (h *TechnicalPlan) ResetContentGeneration(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	release, err := h.reserveTenderMutation(tenantID.String(), projectID.String())
	if err != nil {
		return err
	}
	defer release()
	if err := h.svc.ResetDocumentContent(c.Request().Context(), tenantID.String(), projectID.String()); err != nil {
		return httpx.Internal(err)
	}

	return h.LoadState(c)
}

// SaveContentGenerationOptions 保存正文生成选项。
func (h *TechnicalPlan) SaveContentGenerationOptions(c echo.Context) error {
	var payload map[string]any
	if err := c.Bind(&payload); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	tenantID, _ := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	// 同步写入 generation_config 列，保证 load-state 能还原配图比例等字段
	view, saveErr := h.svc.SaveGenerationConfigPatch(c.Request().Context(), tenantID, projectID, map[string]any{
		"contentGenerationOptions": payload,
	})
	if saveErr != nil {
		return httpx.Internal(saveErr)
	}

	return httpx.OK(c, map[string]any{
		"success":                  true,
		"contentGenerationOptions": view["contentGenerationOptions"],
	})
}

// ReadTenderSourceMarkdown 读取某个招标源文件的 markdown。
func (h *TechnicalPlan) ReadTenderSourceMarkdown(c echo.Context) error {
	var payload map[string]any
	if err := c.Bind(&payload); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	// 先尝试按 sourceId 读
	sourceID, _ := payload["sourceId"].(string)
	if sourceID == "" {
		sourceID, _ = payload["value"].(string)
	}

	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	if sourceID == "" {
		return httpx.BadRequest("缺少招标源文件标识")
	}
	content, readErr := h.svc.ReadTenderSourceMarkdown(c.Request().Context(), tenantID.String(), projectID.String(), sourceID)
	if readErr != nil {
		return httpx.Fail(c, "READ_FAILED", "读取招标文件内容失败")
	}
	return httpx.OK(c, content)
}

// UpdateTenderDocRole 更新指定招标源文件的角色标签（tender | boq | drawing | addendum）。
func (h *TechnicalPlan) UpdateTenderDocRole(c echo.Context) error {
	var req struct {
		SourceID string `json:"sourceId"`
		DocRole  string `json:"docRole"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if req.SourceID == "" || req.DocRole == "" {
		return httpx.BadRequest("缺少 sourceId 或 docRole")
	}
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	release, err := h.reserveTenderMutation(tenantID, pid)
	if err != nil {
		return err
	}
	defer release()
	if err := h.svc.UpdateTenderDocRole(c.Request().Context(), tenantID, pid, req.SourceID, req.DocRole); err != nil {
		return httpx.Fail(c, "UPDATE_ROLE_FAILED", err.Error())
	}
	return h.LoadState(c)
}

// RemoveOriginalPlanDocument 移除原方案文件。
func (h *TechnicalPlan) RemoveOriginalPlanDocument(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	ctx := c.Request().Context()
	if err := h.q.ClearOriginalPlanDocument(ctx, store.ClearOriginalPlanDocumentParams{
		ProjectID: projectID, TenantID: tenantID,
	}); err != nil {
		return httpx.Internal(fmt.Errorf("移除原方案失败: %w", err))
	}

	return h.LoadState(c)
}

// LoadGenerationConfig 单独读取生成配置。
func (h *TechnicalPlan) LoadGenerationConfig(c echo.Context) error {
	return h.LoadState(c)
}

// Manual confirmations are merged by issue key. AI judgments are server-owned.
func (h *TechnicalPlan) SaveResolvedConsistencyIssues(c echo.Context) error {
	var req struct {
		DocumentID string         `json:"documentId"`
		Resolved   map[string]any `json:"resolved"`
	}
	if err := c.Bind(&req); err != nil || len(req.Resolved) != 1 {
		return httpx.BadRequest("请逐项核对一致性问题")
	}
	tenant, _ := identity(c)
	project, err := projectID(c)
	if err != nil {
		return err
	}
	release, err := h.reserveTenderMutation(tenant, project)
	if err != nil {
		return err
	}
	defer release()
	for key := range req.Resolved {
		if err = h.svc.ConfirmConsistency(c.Request().Context(), tenant, project, req.DocumentID, key); err != nil {
			return err
		}
	}
	return h.LoadState(c)
}

// Available 检查技术方案功能是否可用。
func (h *TechnicalPlan) Available(c echo.Context) error {
	return httpx.OK(c, map[string]any{"available": true, "reason": ""})
}
