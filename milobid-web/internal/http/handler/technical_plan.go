package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/http/middleware"
	"milobid-web/internal/service"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/upload"
	"milobid-web/internal/store"
)

// TechnicalPlan 处理技术方案接口。
//
// 路由命名刻意与 bridge 方法对齐（kebab-case），
// 这样前端 web.ts 的 Proxy 适配层可以直接映射，无需映射表。
// 见 docs/web-migration/01-bridge-contract.md。
type TechnicalPlan struct {
	blind        *Blind
	rejection    *Rejection
	duplicate    *Duplicate
	svc          *service.TechnicalPlanService
	uploadSvc    *upload.Service
	q            *store.Queries
	tasks        *Task
	businessWord *openxml.Client
}

func (h *TechnicalPlan) SetChecks(b *Blind, r *Rejection, d *Duplicate) {
	h.blind = b
	h.rejection = r
	h.duplicate = d
}

func (h *TechnicalPlan) SetTasks(tasks *Task) {
	h.tasks = tasks
}

func (h *TechnicalPlan) reserveTenderMutation(tenantID, projectID string) (func(), error) {
	if h.tasks == nil {
		return func() {}, nil
	}
	return h.tasks.reserveBidScope(bidScopeKey{tenantID, projectID})
}

// SetQueries 注入 SQL 查询（用于少量直查）。
func (h *TechnicalPlan) SetQueries(q *store.Queries) {
	h.q = q
}

// NewTechnicalPlan 创建 handler。
func NewTechnicalPlan(svc *service.TechnicalPlanService, uploadSvc *upload.Service) *TechnicalPlan {
	return &TechnicalPlan{svc: svc, uploadSvc: uploadSvc}
}

// Register 注册路由。已登录 + 项目作用域。
func (h *TechnicalPlan) Register(g *echo.Group) {
	g.POST("/technical-plan/load-state", h.LoadState)
	g.POST("/tasks/project-status", h.ProjectTaskStatus)
	g.POST("/technical-plan/update-step", h.UpdateStep)
	g.POST("/technical-plan/save-project-foundation", h.SaveProjectFoundation)
	g.POST("/technical-plan/review-delivery", h.ReviewDelivery)
	g.POST("/technical-plan/delivery-field", h.DeliveryField)
	g.POST("/technical-plan/review-project-foundation", h.ReviewProjectFoundation)
	g.POST("/technical-plan/import-tender-document", h.ImportTenderDocument)
	g.POST("/technical-plan/read-tender-markdown", h.ReadTenderMarkdown)
	g.POST("/technical-plan/remove-tender-document", h.RemoveTenderDocument)
	g.POST("/technical-plan/import-original-plan-document", h.ImportOriginalPlanDocument)
	// 保存单节正文（手工编辑 / 测试用）
	g.POST("/technical-plan/save-section-content", h.SaveSectionContent)
	g.POST("/technical-plan/save-reference-knowledge", h.SaveReferenceKnowledge)
	h.registerExtraRoutes(g)
}

func (h *TechnicalPlan) ProjectTaskStatus(c echo.Context) error {
	tenant, _ := identity(c)
	project, err := projectID(c)
	if err != nil {
		return err
	}
	history := c.QueryParam("history") == "1"
	tasks, err := h.svc.ProjectTaskStatuses(c.Request().Context(), tenant, project, history)
	if err != nil {
		return err
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	if !history && h.blind != nil {
		pid, _ := uuid.Parse(project)
		_, blindBusy := h.blind.busy.Load(pid)
		_, rejectionBusy := h.rejection.active.Load(pid)
		_, duplicateBusy := h.duplicate.running.Load(pid)
		visible := tasks[:0]
		for _, task := range tasks {
			if strings.HasPrefix(task.Type, "blind-") && !blindBusy || strings.HasPrefix(task.Type, "rejection-") && !rejectionBusy || task.Type == "duplicate-check" && !duplicateBusy {
				continue
			}
			visible = append(visible, task)
		}
		tasks = visible
	}
	return httpx.OK(c, tasks)
}

// LoadState 对应 bridge 的 technicalPlan.loadState()。
func (h *TechnicalPlan) LoadState(c echo.Context) error {
	tenantID, _ := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	state, err := h.svc.LoadState(c.Request().Context(), tenantID, projectID)
	if err != nil {
		return err
	}
	return httpx.OK(c, state)
}

func (h *TechnicalPlan) ReviewDelivery(c echo.Context) error {
	tenant, user := identity(c)
	project, err := projectID(c)
	if err != nil {
		return err
	}
	var req struct {
		DocumentID string `json:"documentId"`
		service.DeliveryConfirmation
	}
	if err = c.Bind(&req); err != nil {
		return httpx.BadRequest("请检查方案编号")
	}
	req.Reviewer = user
	if req.Asset != "" {
		release, e := h.reserveTenderMutation(tenant, project)
		if e != nil {
			return e
		}
		defer release()
	}
	check, err := h.svc.ReviewDelivery(c.Request().Context(), tenant, project, req.DocumentID, req.DeliveryConfirmation)
	if err != nil {
		return err
	}
	return httpx.OK(c, check)
}

func (h *TechnicalPlan) SaveProjectFoundation(c echo.Context) error {
	tenant, _ := identity(c)
	project, err := projectID(c)
	if err != nil {
		return err
	}
	var req struct {
		Revision        string                    `json:"revision"`
		Facts           string                    `json:"facts"`
		Confirm         bool                      `json:"confirm"`
		Rules           *service.CompilationRules `json:"rules"`
		ConfirmAnalysis bool                      `json:"confirmAnalysis"`
	}
	if err := c.Bind(&req); err != nil || req.Revision == "" {
		return httpx.BadRequest("缺少项目底料版本")
	}
	release, err := h.reserveTenderMutation(tenant, project)
	if err != nil {
		return err
	}
	defer release()
	if req.ConfirmAnalysis && req.Confirm {
		err = h.svc.ConfirmCompilation(c.Request().Context(), tenant, project, req.Revision, req.Facts, req.Rules)
	} else if req.ConfirmAnalysis {
		err = h.svc.ConfirmProjectAnalysis(c.Request().Context(), tenant, project, req.Revision)
	} else {
		err = h.svc.SaveProjectFoundation(c.Request().Context(), tenant, project, req.Revision, req.Facts, req.Confirm)
	}
	if err != nil {
		return err
	}
	return h.LoadState(c)
}

func (h *TechnicalPlan) ReviewProjectFoundation(c echo.Context) error {
	tenant, _ := identity(c)
	project, err := projectID(c)
	if err != nil {
		return err
	}
	var req struct {
		Revision string `json:"revision"`
	}
	if err := c.Bind(&req); err != nil || req.Revision == "" {
		return httpx.BadRequest("缺少项目底料版本")
	}
	release, err := h.reserveTenderMutation(tenant, project)
	if err != nil {
		return err
	}
	defer release()
	if err := h.svc.ReviewProjectFoundation(c.Request().Context(), tenant, project, req.Revision); err != nil {
		return err
	}
	return h.LoadState(c)
}

type updateStepRequest struct {
	Step string `json:"step"`
}

// UpdateStep 对应 bridge 的 technicalPlan.updateStep(step)。
func (h *TechnicalPlan) UpdateStep(c echo.Context) error {
	tenantID, _ := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	var req updateStepRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	if err := h.svc.UpdateStep(c.Request().Context(), tenantID, projectID, req.Step); err != nil {
		return err
	}
	return httpx.OK(c, map[string]bool{"success": true})
}

// --- 公共小工具 ---

func identity(c echo.Context) (tenantID, userID string) {
	t, _ := c.Get(middleware.CtxTenantID).(string)
	u, _ := c.Get(middleware.CtxUserID).(string)
	return t, u
}

func projectID(c echo.Context) (string, error) {
	p, _ := c.Get(middleware.CtxProject).(string)
	if p == "" {
		// 允许放在 body 里，兼容 bridge 的调用形态
		var body struct {
			ProjectID string `json:"projectId"`
		}
		_ = c.Bind(&body)
		p = body.ProjectID
	}
	if p == "" {
		return "", httpx.BadRequest("缺少项目标识（X-Project-Id 或 projectId）")
	}
	return p, nil
}

// ImportTenderRequest 是导入招标文件的请求。
//
// 前端传的是路径数组（桌面版是本地绝对路径，Web 版是 upload:// 伪路径）。
type ImportTenderRequest struct {
	// Paths 为兼容前端 importTenderDocument(filePaths) 的调用形态，
	// 可能是 ["path1"] 或直接被展开成 {"0":"path1"}（取决于序列化）
	Paths []string `json:"paths"`
	// 兼容：前端只传一个路径时
	SinglePath string `json:"singlePath"`
}

// ImportTenderDocument 导入招标文件。
//
// 对应前端 `technicalPlan.importTenderDocument()`。
//
// 流程：
//  1. 把 upload:// 伪路径解析成真实路径
//  2. 解析文档（docx/pdf → markdown）
//  3. 保存为资产
//  4. 更新 technical_plan_meta 的引用
func (h *TechnicalPlan) ImportTenderDocument(c echo.Context) error {
	tenantID, userID := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	// 前端可能传数组也可能传单个字符串，用通用方式接收
	body := c.Request().Body
	raw, readErr := io.ReadAll(io.LimitReader(body, 1<<20))
	if readErr != nil {
		return httpx.BadRequest("读取请求失败")
	}

	paths := parseImportPaths(raw)
	if len(paths) == 0 {
		return httpx.Fail(c, "MISSING_FILE", "未选择招标文件")
	}

	resolved, err := h.resolveUploadPaths(requestUploadOwner(c), paths)
	if err != nil {
		return httpx.Fail(c, "UPLOAD_PENDING", err.Error())
	}

	release, err := h.reserveTenderMutation(tenantID, projectID)
	if err != nil {
		return err
	}
	defer release()
	result, err := h.svc.ImportTender(c.Request().Context(), tenantID, projectID, userID, resolved)
	if err != nil {
		return httpx.Fail(c, "IMPORT_FAILED", err.Error())
	}

	return httpx.OK(c, result)
}

// parseImportPaths 从请求体里提取文件路径数组。
//
// 兼容三种形态：
//   - ["a", "b"]                     标准数组
//   - {"paths": ["a"]}               带包装
//   - "a"                            单个字符串
func parseImportPaths(raw []byte) []string {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return nil
	}

	// 尝试数组
	var arr []string
	if err := json.Unmarshal([]byte(s), &arr); err == nil {
		return arr
	}

	// 尝试带包装的对象
	var obj struct {
		Paths      []string `json:"paths"`
		FilePaths  []string `json:"filePaths"`
		SinglePath string   `json:"path"`
	}
	if err := json.Unmarshal([]byte(s), &obj); err == nil {
		if len(obj.Paths) > 0 {
			return obj.Paths
		}
		if len(obj.FilePaths) > 0 {
			return obj.FilePaths
		}
		if obj.SinglePath != "" {
			return []string{obj.SinglePath}
		}
	}

	// 尝试单个字符串
	var str string
	if err := json.Unmarshal([]byte(s), &str); err == nil && str != "" {
		return []string{str}
	}

	return nil
}

// resolveUploadPaths 把 upload:// 伪路径解析成真实路径。
func (h *TechnicalPlan) resolveUploadPaths(owner upload.Owner, paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		real, err := h.uploadSvc.Resolve(owner, p)
		if err != nil {
			return nil, fmt.Errorf("文件 %s 尚不可用: %w", p, err)
		}
		out = append(out, real)
	}
	return out, nil
}

// SetUploadService 注入上传服务。
func (h *TechnicalPlan) SetUploadService(svc *upload.Service) {
	h.uploadSvc = svc
}

// ReadTenderMarkdown 读取招标文件正文。
//
// 对应前端 `technicalPlan.readTenderMarkdown()`。
func (h *TechnicalPlan) ReadTenderMarkdown(c echo.Context) error {
	tenantID, _ := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	content, err := h.svc.ReadTenderMarkdown(c.Request().Context(), tenantID, projectID)
	if err != nil {
		return httpx.Fail(c, "READ_FAILED", err.Error())
	}

	return httpx.OK(c, map[string]any{"markdown": content})
}

// ImportOriginalPlanDocument 导入原方案（扩写模式用）。
func (h *TechnicalPlan) ImportOriginalPlanDocument(c echo.Context) error {
	tenantID, userID := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	raw, readErr := io.ReadAll(io.LimitReader(c.Request().Body, 1<<20))
	if readErr != nil {
		return httpx.BadRequest("读取请求失败")
	}

	paths := parseImportPaths(raw)
	if len(paths) == 0 {
		return httpx.Fail(c, "MISSING_FILE", "未选择原方案文件")
	}

	resolved, err := h.resolveUploadPaths(requestUploadOwner(c), paths)
	if err != nil {
		return httpx.Fail(c, "UPLOAD_PENDING", err.Error())
	}

	result, err := h.svc.ImportOriginalPlan(c.Request().Context(), tenantID, projectID, userID, resolved)
	if err != nil {
		return httpx.Fail(c, "IMPORT_FAILED", err.Error())
	}

	return httpx.OK(c, result)
}

// saveSectionContentRequest 是保存单节正文的请求。
type saveSectionContentRequest struct {
	NodeID  string `json:"nodeId"`
	Content string `json:"content"`
}

// SaveSectionContent 保存单节正文。
//
// 用途：手工编辑正文、或者测试时注入内容。
// 正文生成任务不走这个接口（它用 SaveSectionContent 的内部实现）。
func (h *TechnicalPlan) SaveSectionContent(c echo.Context) error {
	tenantID, _ := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	var req saveSectionContentRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if req.NodeID == "" {
		return httpx.BadRequest("缺少 nodeId")
	}

	release, err := h.reserveTenderMutation(tenantID, projectID)
	if err != nil {
		return err
	}
	defer release()
	state, err := h.svc.LoadState(c.Request().Context(), tenantID, projectID)
	if err != nil {
		return httpx.Internal(err)
	}
	if state.DocumentAdjustmentEnabled {
		return httpx.Conflict("DOCUMENT_ADJUSTMENT_ENABLED", "请通过整本 AI 调整修改正文，或重置正文阶段")
	}

	if err := h.svc.SaveSectionContent(c.Request().Context(), tenantID, projectID, req.NodeID, req.Content); err != nil {
		return httpx.Internal(err)
	}

	return httpx.OK(c, map[string]any{"success": true, "chars": len([]rune(req.Content))})
}

// RemoveTenderDocument 移除招标文件。
func (h *TechnicalPlan) RemoveTenderDocument(c echo.Context) error {
	tenantID, userID := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}
	var req struct {
		SourceID string `json:"sourceId"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if strings.TrimSpace(req.SourceID) == "" {
		return httpx.BadRequest("缺少招标源文件标识")
	}
	release, err := h.reserveTenderMutation(tenantID, projectID)
	if err != nil {
		return err
	}
	defer release()
	result, err := h.svc.RemoveTender(c.Request().Context(), tenantID, projectID, userID, req.SourceID)
	if errors.Is(err, service.ErrTenderSourceNotFound) {
		return httpx.Fail(c, "MISSING_FILE", err.Error())
	}
	if err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(c, result)
}

// saveReferenceKnowledgeRequest 保存参考知识库文档。
type saveReferenceKnowledgeRequest struct {
	// DocumentIDs 勾选的文档 ID 列表
	DocumentIDs []string `json:"documentIds"`
}

// SaveReferenceKnowledge 保存「正文生成参考哪些知识库文档」。
//
// 用户可能在设置页勾选特定文档作为素材来源（而不是用全部）。
// 这个选择在全项目范围内生效（目录生成和正文生成共用）。
func (h *TechnicalPlan) SaveReferenceKnowledge(c echo.Context) error {
	tenantStr, _ := identity(c)
	projectStr, err := projectID(c)
	if err != nil {
		return err
	}

	var req saveReferenceKnowledgeRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	tenantUUID, err := uuid.Parse(tenantStr)
	if err != nil {
		return httpx.Unauthorized("租户标识非法")
	}
	projectUUID, err := uuid.Parse(projectStr)
	if err != nil {
		return httpx.BadRequest("项目标识非法")
	}

	if err := h.q.SetReferenceKnowledgeDocs(c.Request().Context(), store.SetReferenceKnowledgeDocsParams{
		ProjectID:                     projectUUID,
		TenantID:                      tenantUUID,
		ReferenceKnowledgeDocumentIds: req.DocumentIDs,
	}); err != nil {
		return httpx.Internal(fmt.Errorf("保存失败: %w", err))
	}

	return httpx.OK(c, map[string]any{
		"success": true,
		"count":   len(req.DocumentIDs),
	})
}
