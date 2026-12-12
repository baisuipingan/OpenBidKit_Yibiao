package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/events"
	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/service/charts"
	"milobid-web/internal/service/commercial"
	"milobid-web/internal/service/export"
	"milobid-web/internal/store"
)

// Export 处理 Word 导出接口。
type Export struct {
	svc           *export.Service
	planSvc       *service.TechnicalPlanService
	chartsSvc     *charts.Service
	commercialSvc *commercial.Service
	templates     *store.Queries
	bus           *events.Bus
	tasks         *Task
}

// NewExport 创建 handler。svc 可为 nil（未部署 OpenXmlHelper 时仍注册路由，避免 404）。
func NewExport(svc *export.Service, planSvc *service.TechnicalPlanService, templates *store.Queries) *Export {
	return &Export{svc: svc, planSvc: planSvc, templates: templates}
}

// SetCharts 注入施工图件服务，用于在导出 Word 时自动嵌入绑定章节的进度图与总平面布置图。
func (h *Export) SetCharts(svc *charts.Service) {
	h.chartsSvc = svc
}

// SetCommercial 注入商业化权益服务，用于检查付费解锁与试看页数限制。
func (h *Export) SetCommercial(svc *commercial.Service) {
	h.commercialSvc = svc
}

func (h *Export) SetTasks(tasks *Task) {
	h.tasks = tasks
	tasks.documentExport = h
}

func (h *Export) SetEventBus(bus *events.Bus) {
	h.bus = bus
}

// Register 注册路由。
//
// 同时挂 /export/word（文档约定）与 /export/export-word（前端 auto-kebab
// `export.exportWord`），两者共用同一处理函数。
func (h *Export) Register(g *echo.Group) {
	g.POST("/export/word", h.ExportWord)
	g.POST("/export/export-word", h.ExportWord)
	g.POST("/export/preview-word-pdf", h.PreviewWordPDF)
	g.POST("/technical-plan/preview-content-word", h.PreviewContentWord)
}

// exportRequest 是导出请求。
type exportRequest struct {
	CheckOnly bool `json:"checkOnly"`
	// TemplatePath 仅用于检测旧客户端请求的本地模板路径。
	TemplatePath string `json:"templatePath"`
	// TemplateID 导出模板 ID（前端 generation config 的 exportTemplateId）
	TemplateID string `json:"templateId"`
	// TargetID 模板里正文占位符的 tag（默认 technical-plan）
	TargetID string `json:"targetId"`
	// NodeIDs 只导出指定节点（空表示全部有正文的）
	NodeIDs []string `json:"nodeIds"`
	// SkipLayoutCheck 跳过格式自检（调试用）
	SkipLayoutCheck bool `json:"skipLayoutCheck"`
	// RequestID 将进度事件关联到浏览器发起的导出。
	RequestID         string                          `json:"requestId"`
	ExportScope       string                          `json:"-"`
	CandidateBusiness *service.BusinessTemplateExport `json:"-"`
	Source            string                          `json:"source"`
	ExportFormat      json.RawMessage                 `json:"export_format"`
	SampleHTML        string                          `json:"template_html"`
	ProjectName       string                          `json:"project_name"`
	Feasibility       *feasibilityExportOptions       `json:"feasibility_options"`
}

// wordExportResponse 对齐桌面 WordExportResult，并附带 Web 下载字段。
type wordExportResponse struct {
	Success             bool                      `json:"success"`
	Path                string                    `json:"path"`
	Message             string                    `json:"message"`
	Warnings            []string                  `json:"warnings,omitempty"`
	AdjustmentFailureID string                    `json:"adjustment_failure_id,omitempty"`
	SectionIssues       []export.SectionBodyIssue `json:"sectionIssues,omitempty"`
	AutoRepairError     string                    `json:"autoRepairError,omitempty"`
	AssetID             string                    `json:"assetId,omitempty"`
	FileName            string                    `json:"fileName,omitempty"`
	SizeBytes           int64                     `json:"sizeBytes,omitempty"`
	DownloadURL         string                    `json:"downloadUrl,omitempty"`
	Locked              bool                      `json:"locked,omitempty"`
	PreviewPages        int                       `json:"previewPages,omitempty"`
}

// ExportWord 导出技术方案为 Word。
//
// 这是整条链路的终点：目录 + 正文 → 排版 → docx。
func (h *Export) ExportWord(c echo.Context) error {
	if h.svc == nil {
		return httpx.Fail(c, "EXPORT_FAILED",
			"Word 导出助手未配置（缺少 OPENXML_BINARY / OpenXmlHelper），请部署后再试")
	}

	tenantID, userID := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	var req exportRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	if strings.TrimSpace(req.TemplatePath) != "" {
		return httpx.BadRequest("网页导出请使用已保存的模板设置")
	}

	exportReq := export.Request{
		TenantID: tenantID, ProjectID: projectID, OwnerID: userID,
		Format: req.ExportFormat, TargetID: req.TargetID,
	}
	if h.bus != nil && req.RequestID != "" {
		scope := events.Scope{TenantID: tenantID, UserID: userID, ProjectID: projectID}
		publish := func(phase string, progress int, message string) {
			h.bus.Publish("export.progress", scope, map[string]any{
				"requestId": req.RequestID, "phase": phase, "progress": progress, "message": message,
			})
		}
		publish("running", 10, "正在读取项目与排版设置")
		exportReq.OnProgress = func(progress int, message string) { publish("running", progress, message) }
	}
	scope := bidScopeKey{tenantID, projectID}
	var release func()
	defer releaseUnlessStarted(&release)
	var plan *service.PlanState
	var basis string
	var checkCharts []store.EngineeringChart
	if req.SampleHTML != "" {
		if err := validateTemplatePreview(req.SampleHTML, req.ExportFormat); err != nil {
			return err
		}
		exportReq.SampleHTML = req.SampleHTML
		exportReq.ProjectName = firstNonEmpty(req.ProjectName, "模板样张")
		exportReq.DocumentType = "模板样张"
	} else if req.Feasibility != nil {
		if err := h.prepareFeasibilityExport(c, &exportReq, *req.Feasibility); err != nil {
			return err
		}
	} else {
		if h.tasks != nil {
			release, err = h.tasks.reserveBidProject(scope)
			if err != nil {
				return err
			}
		}
		state, err := h.planSvc.LoadState(c.Request().Context(), tenantID, projectID)
		if err != nil {
			return httpx.Internal(err)
		}
		if blocked := service.DocumentAdjustmentBlocker(state); blocked != "" {
			return httpx.Conflict("TASK_RUNNING", blocked)
		}
		if state.DocumentType == "technical_plan" && !state.SameLot() {
			return httpx.BadRequest("请切回本方案所属标段后再导出")
		}
		if len(req.ExportFormat) == 0 && len(req.NodeIDs) == 0 && (req.TemplateID == "" || req.TemplateID == state.ExportTemplateID) && (req.TargetID == "" || req.TargetID == "technical-plan") {
			plan = state
			if state.DocumentType == "technical_plan" && state.DocumentID != "" {
				basis, checkCharts, err = h.planSvc.DeliveryBasis(c.Request().Context(), tenantID, projectID, state)
				if err != nil {
					return httpx.BadRequest("无法读取当前方案的图件或模板，请检查编制方案")
				}
			}
		}
		if err := h.prepareTechnicalExport(c.Request().Context(), &exportReq, req, state); err != nil {
			return err
		}
	}

	result, err := h.svc.ExportWord(c.Request().Context(), exportReq)
	if err != nil {
		if !req.CheckOnly && plan != nil && c.Request().Context().Err() == nil {
			snapshot := documentExportFailure(err, exportReq.Format, plan.ExportTemplateScope)
			failure, captureErr := h.planSvc.CaptureDocumentExportFailure(c.Request().Context(), tenantID, projectID, plan, snapshot)
			if captureErr == nil {
				message := err.Error()
				var autoRepairError string
				if plan.DocumentAdjustmentEnabled && release != nil {
					repair := documentAdjustmentRequest{Requirement: documentExportRepairRequirement}
					if _, repairErr := h.tasks.startDocumentAdjustment(c.Request().Context(), scope, userID, plan, repair, failure, release); repairErr == nil {
						release = nil
						return httpx.OK(c, wordExportResponse{Success: false, Message: "已开始诊断并修复投标文件，请在 AI 调整结束后下载修复后的 Word。"})
					} else {
						autoRepairError = "无法自动修复：" + repairErr.Error()
						message += "\n" + autoRepairError
					}
				}
				return httpx.OK(c, wordExportResponse{
					Success: false, Message: message, AdjustmentFailureID: failure.ID, SectionIssues: snapshot.SectionIssues,
					AutoRepairError: autoRepairError,
				})
			}
		}
		var invalidBody *export.InvalidSectionBodyError
		if errors.As(err, &invalidBody) {
			return httpx.FailWithDetail(c, "INVALID_SECTION_BODY", invalidBody.Error(), map[string]any{
				"sectionId": invalidBody.Issues[0].SectionID, "sectionIssues": invalidBody.Issues,
			})
		}
		return httpx.Fail(c, "EXPORT_FAILED", err.Error())
	}

	downloadURL := result.DownloadURL
	if downloadURL == "" && result.AssetID != "" {
		downloadURL = "/api/assets/" + result.AssetID + "/download"
	}
	// 将导出的 Word 资产绑定至当前活跃方案/文本，方便产物中心按方案分组展示
	if req.SampleHTML == "" && req.Feasibility == nil && result.AssetID != "" && h.templates != nil {
		if tid, tErr := uuid.Parse(tenantID); tErr == nil {
			if pid, pErr := uuid.Parse(projectID); pErr == nil {
				if aid, aErr := uuid.Parse(result.AssetID); aErr == nil {
					if activeID, gErr := h.templates.GetActiveDocumentID(c.Request().Context(), tid, pid); gErr == nil && activeID != nil {
						_ = h.templates.TagAssetDocument(c.Request().Context(), tid, aid, *activeID)
						if plan != nil && (plan.DocumentID == "" || activeID.String() == plan.DocumentID) {
							_ = h.templates.UpdateBidDocumentLatestAsset(c.Request().Context(), tid, pid, *activeID, aid)
						}
					}
				}
			}
		}
	}
	msg := "Word 已导出，请打开文档核对图片、表格和版式。"
	if basis != "" {
		check := service.DeliveryCheck{WordFields: result.WordFields, FieldsScanned: result.FieldsScanned, Revision: basis, AssetID: result.AssetID, FileName: result.FileName, Pages: result.MeasuredPages}
		if result.Warning != "" {
			check.Warnings = strings.Split(result.Warning, "\n")
		}
		if plan.ExportTemplateID == "" {
			check.Warnings = append(check.Warnings, "未选择专用模板，已使用默认排版叠加已确认的格式要求，请核对实际版式")
		}
		for _, ch := range checkCharts {
			if ch.SectionID != "" && len(exportReq.FigureData[charts.ChartAssetRef(ch)]) == 0 {
				check.Blockers = append(check.Blockers, "已绑定图件《"+ch.Title+"》未能插入，请核实关联章节和图件渲染")
			}
		}
		if err := h.planSvc.RecordDelivery(c.Request().Context(), tenantID, projectID, plan, check, checkCharts); err != nil {
			result.Warning += "\n检查结果未能关联到当前方案，请重新合成"
		}
		msg = "检查稿已合成，请在交付页复核本版文件。"
	}
	locked := false
	previewPages := 0
	if req.SampleHTML == "" && h.commercialSvc != nil {
		if unlocked, requirePay, uerr := h.commercialSvc.IsProjectExportUnlocked(c.Request().Context(), tenantID, projectID); uerr == nil && requirePay && !unlocked {
			locked = true
			previewPages = h.commercialSvc.PreviewPageLimit()
			downloadURL = ""
			msg = "已生成试看版本（仅开放前 " + strconv.Itoa(previewPages) + " 页 PDF 预览，消耗额度解锁后可下载完整 DOCX）。"
		}
	}
	var warnings []string
	if result.Warning != "" {
		warnings = strings.Split(result.Warning, "\n")
	}

	return httpx.OK(c, wordExportResponse{
		Success:      true,
		Path:         downloadURL,
		Message:      msg,
		Warnings:     warnings,
		AssetID:      result.AssetID,
		FileName:     result.FileName,
		SizeBytes:    result.SizeBytes,
		DownloadURL:  downloadURL,
		Locked:       locked,
		PreviewPages: previewPages,
	})
}

func (h *Export) prepareTechnicalExport(ctx context.Context, exportReq *export.Request, req exportRequest, state *service.PlanState) error {
	tenantID, projectID := exportReq.TenantID, exportReq.ProjectID
	if len(state.Outline) == 0 {
		return httpx.NewAPIError(http.StatusOK, "NO_OUTLINE", "目录为空，请先生成目录")
	}

	flat := flattenOutline(state.Outline)
	if len(flat) == 0 {
		return httpx.NewAPIError(http.StatusOK, "NO_OUTLINE", "没有可导出的目录内容")
	}
	enrichFlatFromSections(flat, state.ContentGenerationSections)
	wholeDocument := len(req.NodeIDs) == 0 && (req.TargetID == "" || req.TargetID == "technical-plan")
	var businessIDs, ruleReferences map[string]bool
	if wholeDocument {
		business := req.CandidateBusiness
		if business == nil {
			var err error
			business, err = h.planSvc.BusinessTemplateForExport(ctx, tenantID, projectID, state)
			if errors.Is(err, service.ErrBusinessTemplateChanged) {
				return httpx.NewAPIError(http.StatusOK, "BUSINESS_TEMPLATE_CHANGED", err.Error())
			}
			if err != nil {
				return httpx.Internal(err)
			}
		}
		if business != nil {
			exportReq.BusinessTemplate, businessIDs = selectBusinessExportChapters(flat, business)
			if exportReq.BusinessTemplate != nil {
				ruleReferences = business.RulePageReferences
			}
		}
	}
	if wholeDocument {
		exportReq.Sections, exportReq.Warnings = wholeTechnicalSections(flat, businessIDs)
	} else {
		exportReq.Sections = filterSections(flat, req.NodeIDs)
	}
	if firstNonEmpty(req.ExportScope, state.ExportTemplateScope) == "ai-only" {
		exportReq.AIOnlyFormat = true
		applyAIOnlyFormatting(flat, exportReq.Sections)
	}
	export.AttachRulePageAnchors(exportReq.Sections, ruleReferences)
	h.attachEngineeringCharts(ctx, exportReq, state, flat, req.NodeIDs, wholeDocument)
	if len(exportReq.Sections) == 0 {
		return httpx.NewAPIError(http.StatusOK, "NO_CONTENT", "没有任何章节有正文内容，请先生成正文")
	}
	switch state.OutlineMode {
	case "standalone-business":
		exportReq.DocumentType = "商务标"
	case "response-file":
		exportReq.DocumentType = "投标文件"
	default:
		exportReq.DocumentType = "技术方案"
	}
	if state.OutlineMode != "standalone-business" && state.DocumentType != "business_response" {
		exportReq.Technical = &export.TechnicalCheck{Blind: state.BidFormatMode == "blind", Monochrome: state.Monochrome()}
		if r := state.ProjectFoundation.Rules; r != nil {
			exportReq.Technical.PageLimit = int(r.PageLimit)
		}
	}
	exportReq.ProjectName = firstNonEmpty(state.OutlineProjectName, state.TenderFileName, exportReq.DocumentType)
	templateID := firstNonEmpty(req.TemplateID, state.ExportTemplateID)
	if len(exportReq.Format) > 0 && !isFormatObject(exportReq.Format) {
		return httpx.BadRequest("排版配置格式错误")
	}
	if len(exportReq.Format) == 0 {
		format, err := h.technicalExportFormat(ctx, tenantID, templateID)
		if err != nil {
			return err
		}
		exportReq.Format = format
	}
	if exportReq.Technical != nil {
		exportReq.Format = state.CompilationFormat(exportReq.Format)
	}
	return nil
}

func (h *Export) technicalExportFormat(ctx context.Context, tenantID, templateID string) (json.RawMessage, error) {
	if templateID == "" {
		return nil, nil
	}
	id, err := uuid.Parse(templateID)
	if err != nil {
		return nil, httpx.BadRequest("模板标识非法")
	}
	tenant, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, httpx.BadRequest("租户标识非法")
	}
	row, err := h.templates.GetExportTemplate(ctx, store.GetExportTemplateParams{ID: id, TenantID: tenant})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.NewAPIError(http.StatusOK, "MISSING_TEMPLATE", "已选导出模板不存在，请到“长嘛样”重新选择")
	}
	if err != nil {
		return nil, httpx.Internal(err)
	}
	return row.Config, nil
}

func applyAIOnlyFormatting(flat []flatEntry, sections []export.Section) {
	baseStyle := make(map[string]bool, len(flat))
	firstChild := make(map[string]string, len(flat))
	hasChild := make(map[string]bool, len(flat))
	for _, entry := range flat {
		if entry.Parent != "" {
			hasChild[entry.Parent] = true
			if firstChild[entry.Parent] == "" {
				firstChild[entry.Parent] = entry.NodeID
			}
		}
	}
	basePage := make(map[string]bool, len(flat))
	for i := len(flat) - 1; i >= 0; i-- {
		entry := flat[i]
		if !hasChild[entry.NodeID] {
			baseStyle[entry.NodeID] = !isTechnicalContentMode(&entry.Mode)
			basePage[entry.NodeID] = baseStyle[entry.NodeID]
		} else {
			basePage[entry.NodeID] = basePage[firstChild[entry.NodeID]]
		}
		if entry.Parent != "" && baseStyle[entry.NodeID] {
			baseStyle[entry.Parent] = true
		}
	}
	for i := range sections {
		id := sections[i].NodeID
		sections[i].BaseStyle = baseStyle[id]
		sections[i].BasePage = basePage[id]
	}
}

// flatEntry 是拍平后的目录项。
type flatEntry struct {
	NodeID  string
	Title   string
	Content string
	Level   int
	Sort    int32
	Parent  string
	Number  string
	Mode    string
	Note    string
	Leaf    bool
}

// flattenOutline 把目录树按深度优先拍平。
func flattenOutline(nodes []service.OutlineNode) []flatEntry {
	// 先建父子索引
	children := make(map[string][]service.OutlineNode)
	var roots []service.OutlineNode
	for _, n := range nodes {
		if n.ParentNodeID == nil || *n.ParentNodeID == "" {
			roots = append(roots, n)
		} else {
			children[*n.ParentNodeID] = append(children[*n.ParentNodeID], n)
		}
	}

	// 按 sortOrder 排序
	sortNodes(roots)

	var out []flatEntry
	var walk func([]service.OutlineNode, int, string, string)
	walk = func(list []service.OutlineNode, level int, parent, prefix string) {
		for i, n := range list {
			number := prefix + strconv.Itoa(i+1)
			mode := ""
			if n.ContentMode != nil {
				mode = *n.ContentMode
			}
			kids := children[n.NodeID]
			entry := flatEntry{
				NodeID: n.NodeID, Title: n.Title, Content: n.Content, Level: level,
				Sort: n.SortOrder, Parent: parent, Number: number, Mode: mode, Leaf: len(kids) == 0,
			}
			if n.ContentModeNote != nil {
				entry.Note = *n.ContentModeNote
			}
			out = append(out, entry)
			if len(kids) > 0 {
				sortNodes(kids)
				walk(kids, level+1, n.NodeID, number+".")
			}
		}
	}
	walk(roots, 1, "", "")
	return out
}

// enrichFlatFromSections 用 contentGenerationSections 回填空节点正文。
func enrichFlatFromSections(flat []flatEntry, sections map[string]any) {
	if len(sections) == 0 {
		return
	}
	for i := range flat {
		if strings.TrimSpace(flat[i].Content) != "" {
			continue
		}
		raw, ok := sections[flat[i].NodeID]
		if !ok {
			continue
		}
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		content, _ := m["content"].(string)
		if strings.TrimSpace(content) != "" {
			flat[i].Content = content
		}
	}
}

// sortNodes 按 sortOrder 排序（插入排序，目录通常不大）。
func sortNodes(nodes []service.OutlineNode) {
	for i := 1; i < len(nodes); i++ {
		for j := i; j > 0 && nodes[j].SortOrder < nodes[j-1].SortOrder; j-- {
			nodes[j], nodes[j-1] = nodes[j-1], nodes[j]
		}
	}
}

// filterSections 保留已有正文、商务模版或附属材料的章节及其上级标题。
func filterSections(flat []flatEntry, nodeIDs []string) []export.Section {
	wanted := make(map[string]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		wanted[id] = true
	}

	included := make(map[string]bool, len(flat))
	var toc string
	for _, entry := range flat {
		if len(wanted) > 0 && !wanted[entry.NodeID] {
			continue
		}
		if entry.Mode == "directory-generate" && toc == "" {
			toc = entry.NodeID
		}
		if strings.TrimSpace(entry.Content) != "" {
			included[entry.NodeID] = true
		}
	}
	if len(included) == 0 {
		return nil
	}
	if toc != "" {
		included[toc] = true
	}
	for i := len(flat) - 1; i >= 0; i-- {
		entry := flat[i]
		if included[entry.NodeID] && entry.Parent != "" {
			included[entry.Parent] = true
		}
	}

	out := make([]export.Section, 0, len(included))
	for _, entry := range flat {
		if included[entry.NodeID] {
			content := entry.Content
			isTOC := entry.NodeID == toc
			if isTOC {
				content = ""
			}
			out = append(out, export.Section{
				NodeID: entry.NodeID, Title: entry.Title, Number: entry.Number,
				Level: entry.Level, Content: content, TOC: isTOC,
			})
		}
	}
	return out
}

// firstNonEmpty 返回第一个非空字符串。
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
