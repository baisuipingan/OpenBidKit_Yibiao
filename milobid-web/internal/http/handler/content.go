package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"

	"milobid-web/internal/events"
	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/imageplan"
	"milobid-web/internal/service/knowledge"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/settings"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/service/taskrun"
)

// Content 处理正文生成接口。
type Content struct {
	runner       *content.Runner
	planSvc      *service.TechnicalPlanService
	settings     *settings.Service
	artifacts    *artifact.Service
	bus          *events.Bus
	logger       *slog.Logger
	toolDecls    []any
	businessWord *openxml.Client
	layout       contentLayoutServices
	rulePages    *Task

	mu            sync.RWMutex
	tasks         map[string]*contentTaskState
	starting      map[[2]string]bool
	businessFills map[string]*businessFillWorker

	// taskRunLister 查任务记录（恢复时要拿旧工作区路径）
	taskRunLister TaskRunLister

	// activeTracker 把正文任务登记进 get-active 同一份内存表
	activeTracker ActiveTaskTracker

	// matcher 为章节匹配知识库素材
	matcher *knowledge.Matcher
	// useKnowledge 是否启用知识库（租户级开关）
	useKnowledge           bool
	contentPlanningEnabled bool
}

// ActiveTaskTracker 与 Task.get-active 共用的运行中任务登记。
type ActiveTaskTracker interface {
	TrackContent(taskID, tenantID, projectID string)
	MarkDone(taskID, status string)
}

// SetKnowledge 注入知识库匹配器。
func (h *Content) SetKnowledge(matcher *knowledge.Matcher, enabled bool) {
	h.matcher = matcher
	h.useKnowledge = enabled
}

// TaskRunLister 按项目列任务记录。
type TaskRunLister interface {
	ListByProject(ctx context.Context, tenantID, projectID string, limit int32) ([]taskrun.View, error)
}

type contentTaskState struct {
	TaskID    string
	Status    string
	Events    []json.RawMessage
	StartedAt time.Time
	Done      bool
	Error     string
	TenantID  string
	ProjectID string
	Pause     func(context.Context) error
}

// NewContent 创建 handler。
func NewContent(
	runner *content.Runner,
	planSvc *service.TechnicalPlanService,
	settingsSvc *settings.Service,
	artifactSvc *artifact.Service,
	bus *events.Bus,
) *Content {
	return &Content{
		runner:        runner,
		planSvc:       planSvc,
		settings:      settingsSvc,
		artifacts:     artifactSvc,
		bus:           bus,
		logger:        slog.Default(),
		tasks:         make(map[string]*contentTaskState),
		starting:      make(map[[2]string]bool),
		businessFills: make(map[string]*businessFillWorker),
	}
}

// SetTaskRunLister 注入任务记录查询（用于恢复）。
func (h *Content) SetTaskRunLister(l TaskRunLister) {
	h.taskRunLister = l
}

// SetActiveTracker 注入 get-active 任务登记。
func (h *Content) SetActiveTracker(t ActiveTaskTracker) {
	h.activeTracker = t
}

// SetTools 注入工具声明。
func (h *Content) SetTools(decls []any) {
	h.toolDecls = decls
}

// MarkDone 标记内存任务完成，避免 TASK_RUNNING 卡住。
func (h *Content) MarkDone(taskID, status string) {
	if taskID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	rec, ok := h.tasks[taskID]
	if !ok || rec == nil || rec.Done {
		return
	}
	rec.Done = true
	if status != "" {
		rec.Status = status
	}
}

// Register 注册路由。
func (h *Content) Register(g *echo.Group) {
	g.POST("/content/generate", h.Generate)
	g.POST("/tasks/confirm-business-fill-review", h.ConfirmBusinessContentReview)
	g.POST("/tasks/suppress-business-fill-review-auto-confirmation", h.SuppressBusinessContentAutoConfirmation)
	g.POST("/content/events", h.Events)
	g.POST("/content/result", h.Result)
	g.POST("/content/preview-image-plan", h.PreviewImagePlan)
	// 恢复中断的正文生成
	g.POST("/content/resume", h.Resume)
	g.POST("/tasks/pause-content-generation", h.Pause)
	// 前端通过 tasks 命名空间调用（与 startContentGeneration 保持一致）
	g.POST("/tasks/resume-content-generation", h.Resume)
}

// generateRequest 是生成正文的请求。
type generateRequest struct {
	Resume bool `json:"resume"`
	// === 知识库引用 ===
	// DisableKnowledge 关闭知识库素材引用
	DisableKnowledge bool `json:"disableKnowledge"`
	// KnowledgePerSection 每节最多引用几条（默认 3）
	KnowledgePerSection int `json:"knowledgePerSection"`
	// ManualKnowledgeOnly 只用用户手动关联的知识点，不做自动匹配
	ManualKnowledgeOnly bool `json:"manualKnowledgeOnly"`
	// KnowledgeDocumentIDs 限定参考文档范围（省略时使用项目设置）。
	KnowledgeDocumentIDs []string `json:"knowledgeDocumentIds"`

	// Provider 可选：不传从配置读
	Provider *struct {
		BaseURL string `json:"baseUrl"`
		APIKey  string `json:"apiKey"`
		Model   string `json:"model"`
	} `json:"provider"`
	// TenderMarkdownPath 招标文件路径
	TenderMarkdownPath string `json:"tenderMarkdownPath"`
	// TargetWordsPerSection 每节目标字数（0 表示按目录自动分配）
	TargetWordsPerSection int `json:"targetWordsPerSection"`
	// TotalWords 全文字数下限
	TotalWords int `json:"totalWords"`
	// NodeIDs 指定只生成某些节（空表示全部叶子节点）
	NodeIDs          []string `json:"nodeIds"`
	Requirement      string   `json:"requirement"`
	TableRequirement string   `json:"tableRequirement"`
	// Force 为 true 时重新生成已有正文的节
	Force bool `json:"force"`

	// ===== 配图编排 =====
	// TotalImages 期望配图总数（0 = 自动估算）
	TotalImages          int  `json:"totalImages"`
	ImageQuantityPercent *int `json:"imageQuantityPercent"`
	UseSavedImageLayouts bool `json:"useSavedImageLayouts"`
	// MaxImagesPerSection 单节最多几张（默认 4）
	MaxImagesPerSection int `json:"maxImagesPerSection"`
	// EnabledImageKinds 可用的生成方式，空表示全部
	EnabledImageKinds []string `json:"enabledImageKinds"`
	// AIPercent AI 图片目标占比
	AIPercent int `json:"aiPercent"`
	// DisableImages 为 true 时不配图
	DisableImages bool `json:"disableImages"`
}

// Generate 启动正文生成。
//
// 从已落库的目录树里提取叶子节点作为待生成小节。
func (h *Content) Generate(c echo.Context) error {
	tenantID, userID := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	var req generateRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if err := authorizeProviderOverride(c, req.Provider != nil); err != nil {
		return err
	}
	if req.Resume {
		state, err := h.planSvc.LoadState(c.Request().Context(), tenantID, projectID)
		if err != nil {
			return httpx.Internal(err)
		}
		taskID, _ := state.ContentGenerationTask["task_id"].(string)
		if state.ContentGenerationTask["status"] != "paused" || taskID == "" {
			return httpx.Fail(c, "NOT_PAUSED", "没有已暂停的正文生成任务")
		}
		return h.resume(c, tenantID, projectID, userID, resumeRequest{TaskID: taskID})
	}
	if t, ok := h.activeTracker.(*Task); ok {
		release, err := t.reserveBidScope(bidScopeKey{tenantID, projectID})
		if err != nil {
			return err
		}
		defer release()
	}
	if !h.beginContentStart(tenantID, projectID) {
		return httpx.Conflict("TASK_RUNNING", "已有正文生成任务在运行")
	}
	defer h.endContentStart(tenantID, projectID)

	planState, loadErr := h.planSvc.LoadState(c.Request().Context(), tenantID, projectID)
	if loadErr != nil {
		return httpx.Internal(loadErr)
	}
	if err := planState.ValidateCurrentDraft(); err != nil {
		return err
	}
	if planState.DocumentAdjustmentEnabled {
		return httpx.Conflict("DOCUMENT_ADJUSTMENT_ENABLED", "投标文件已启用 AI 调整，请先重置正文阶段再生成")
	}
	globalFacts := applyContentPlanDefaults(&req, planState)
	layoutEnabled, _ := planState.ContentGenerationOptions["layoutCheck"].(bool)
	layoutEnabled = layoutEnabled && len(req.NodeIDs) == 0

	if review := planState.BusinessContentReview; review != nil && planState.ContentGenerationTask["status"] == "running" {
		return httpx.Conflict("TASK_RUNNING", "已有商务模版填写任务在运行")
	}
	sections, err := contentSections(planState, req)
	if err != nil {
		return httpx.Fail(c, "NO_SECTIONS", err.Error())
	}
	wantBusiness := shouldReviewBusinessContent(planState, req)
	if wantBusiness && h.businessWord == nil {
		return httpx.Fail(c, "NOT_AVAILABLE", "商务模版回填助手尚未部署")
	}
	ruleInput, ruleErr := h.prepareContentRule(c.Request().Context(), tenantID, projectID, planState, len(req.NodeIDs) != 0)
	if len(sections) == 0 && !wantBusiness && ruleInput == nil && ruleErr == nil {
		return httpx.Fail(c, "NO_SECTIONS", "没有待生成的技术章节")
	}

	// 模型配置
	var provider agent.Provider
	var modelCfg agent.ModelConfig
	if req.Provider != nil && req.Provider.BaseURL != "" && req.Provider.APIKey != "" {
		provider = agent.Provider{
			BaseURL: req.Provider.BaseURL,
			APIKey:  req.Provider.APIKey,
			Model:   req.Provider.Model,
		}
		modelCfg = agent.ModelConfig{ContextLengthLimit: 128000}
	} else if len(sections) > 0 || wantBusiness || (ruleInput != nil && ruleErr == nil) {
		p, mc, err := h.settings.ProviderForProject(c.Request().Context(), tenantID, projectID)
		if err != nil {
			if len(sections) > 0 {
				return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
			}
			if ruleInput != nil {
				ruleErr = err
			}
		}
		provider, modelCfg = p, mc
	}
	if len(sections) == 0 {
		return h.startBusinessOnly(c, tenantID, projectID, userID, planState.BusinessTemplateBaseID, wantBusiness,
			ruleInput, ruleErr, provider, modelCfg)
	}
	wordRange := contentWordRange(req, planState, sections)
	postprocessing := service.ContentPostprocessing{Audit: len(req.NodeIDs) == 0, TableRequirement: req.TableRequirement}
	var target service.TargetedContentGeneration
	minWords := req.TotalWords
	if len(req.NodeIDs) > 0 {
		for _, section := range sections {
			target.NodeIDs = append(target.NodeIDs, section.NodeID)
		}
		target.Requirement = strings.TrimSpace(req.Requirement)
		for _, node := range planState.Outline {
			if slices.Contains(target.NodeIDs, node.NodeID) && strings.TrimSpace(node.Content) != "" {
				target.RetainedNodeIDs = append(target.RetainedNodeIDs, node.NodeID)
			}
		}
		minWords = 0
	}

	tenderPath, cleanup, err := requestTenderMarkdown(c, h.planSvc, tenantID, projectID)
	if err != nil {
		return err
	}
	defer cleanup()

	originalPlan, err := readOriginalPlan(c.Request().Context(), h.artifacts, tenantID, projectID, planState.OriginalPlanFile)
	if err != nil {
		return httpx.Fail(c, "ORIGINAL_PLAN_UNAVAILABLE", err.Error())
	}
	var restorationSections []content.Section
	if len(originalPlan) > 0 {
		restorationSections, err = contentSections(planState, generateRequest{Force: true})
		if err != nil {
			return httpx.Fail(c, "NO_SECTIONS", err.Error())
		}
	}

	var (
		mu       sync.Mutex
		evBuffer []json.RawMessage
		owner    string
	)

	onEvent := func(ev agent.TaskEvent) {
		mu.Lock()
		tid := owner
		if tid == "" {
			evBuffer = append(evBuffer, ev.Data)
			if len(evBuffer) > 3000 {
				evBuffer = evBuffer[len(evBuffer)-2000:]
			}
		} else {
			h.recordContentEvent(tid, ev.Data)
		}
		mu.Unlock()
		if tid == "" || ev.Type == "task_end" {
			return
		}
		if layoutEnabled || wordRange.Enabled() || postprocessing.Audit || postprocessing.CleanTables() {
			h.publishContentTask(tenantID, userID, projectID, map[string]any{"agentEvent": ev.Data})
			return
		}
		h.publishContentTask(tenantID, userID, projectID, map[string]any{
			"task": map[string]any{
				"task_id":  tid,
				"type":     "content-generation",
				"status":   "running",
				"progress": 15,
			},
			"technicalPlanPatch": map[string]any{
				"contentGenerationTask": map[string]any{
					"task_id":  tid,
					"type":     "content-generation",
					"status":   "running",
					"progress": 15,
					"logs":     []string{"正文生成进行中"},
				},
			},
			"agentEvent": json.RawMessage(ev.Data),
		})
	}

	var knowledgeFiles map[string][]byte
	if h.matcher != nil && h.useKnowledge && !req.DisableKnowledge {
		matchCtx, matchCancel := context.WithTimeout(c.Request().Context(), 30*time.Second)
		knowledgeFiles, err = h.matcher.PrepareReferences(matchCtx, tenantID, projectID, sections, knowledge.MatchOptions{
			MaxPerSection: req.KnowledgePerSection,
			ManualOnly:    req.ManualKnowledgeOnly,
			DocumentIDs:   req.KnowledgeDocumentIDs,
		})
		matchCancel()
		if err != nil {
			return httpx.Fail(c, "KNOWLEDGE_REFERENCE_UNAVAILABLE", err.Error())
		}
	}

	var planning *content.PlanningOptions
	var imagePlan *service.ContentImagePlan
	var sectionImagePlan *imageplan.Plan
	var htmlImageTypes string
	if h.contentPlanningEnabled && len(req.NodeIDs) == 0 {
		planning, err = contentPlanningOptions(planState, req, sections)
		if err != nil {
			return httpx.Internal(err)
		}
		if planning.RetainedImages != nil {
			imagePlan = &service.ContentImagePlan{Plan: *planning.RetainedImages, HTMLTypes: planning.HTMLImageTypes}
		}
	} else {
		imagePlan, err = startContentImagePlan(req, planState, sections)
		if err != nil {
			return httpx.Internal(err)
		}
		sectionImagePlan = imagePlan.Plan.ForSections(contentSectionSet(sections))
		htmlImageTypes = imagePlan.HTMLTypes
	}
	checkHTMLFigureLayout, _ := planState.ContentGenerationOptions["htmlImageOptimization"].(bool)
	ready := make(chan struct{})
	defer close(ready)
	result, err := h.runner.Start(c.Request().Context(), content.StartOptions{
		TenantID:              tenantID,
		ProjectID:             projectID,
		OwnerID:               userID,
		TenderMarkdownPath:    tenderPath,
		OriginalPlan:          originalPlan,
		RestorationSections:   restorationSections,
		Provider:              provider,
		Model:                 modelCfg,
		ToolDecls:             h.toolDecls,
		Sections:              sections,
		KnowledgeFiles:        knowledgeFiles,
		GlobalFacts:           globalFacts,
		GlobalFactsMode:       planState.GlobalFactsMode,
		MinWords:              minWords,
		ImagePlan:             sectionImagePlan,
		HTMLImageTypes:        htmlImageTypes,
		CheckHTMLFigureLayout: checkHTMLFigureLayout,
		TableRequirement:      req.TableRequirement,
		Planning:              planning,
		OnPlanning:            h.contentPlanningObserver(tenantID, projectID, userID),
		OnRestoring:           h.contentRestorationObserver(tenantID, projectID, userID),
		OnSaving:              h.contentSavingObserver(tenantID, projectID, userID),
		OnEvent:               onEvent,
		OnWordRepair:          h.contentWordRepairStage(wordRange, tenantID, projectID, userID, planState, globalFacts, provider, modelCfg, sections),
		OnAudit:               h.contentAuditStage(postprocessing.Audit, tenantID, projectID, userID, globalFacts, provider, modelCfg, planState, sections),
		OnTableCleanup:        h.contentTableCleanupStage(postprocessing.CleanTables(), tenantID, projectID, userID),
		OnLayout:              h.contentLayoutStage(layoutEnabled, tenantID, projectID, userID, globalFacts, provider, modelCfg, sections),
		OnProgress:            h.contentProgressObserver(tenantID, projectID, userID, target),
		OnPaused:              h.checkpointContentPause(tenantID, projectID, userID),
		Ready:                 ready,
	})
	if err != nil {
		return httpx.Internal(err)
	}

	mu.Lock()
	owner = result.TaskID
	buffered := append([]json.RawMessage(nil), evBuffer...)

	h.mu.Lock()
	h.tasks[owner] = &contentTaskState{
		TaskID:    owner,
		Status:    "running",
		Events:    buffered,
		StartedAt: time.Now(),
		TenantID:  tenantID,
		ProjectID: projectID,
		Pause:     result.Pause,
	}
	h.mu.Unlock()
	mu.Unlock()
	if h.activeTracker != nil {
		h.activeTracker.TrackContent(owner, tenantID, projectID)
	}

	// pending（不是 running+空 content），避免 UI 在整任务结束前永远把已完成数算成 0。
	pendingSections := map[string]any{}
	for _, sec := range sections {
		pendingSections[sec.NodeID] = map[string]any{
			"id":      sec.NodeID,
			"title":   sec.Title,
			"status":  "pending",
			"content": "",
		}
	}
	var businessReview []service.BusinessContentReview
	if wantBusiness {
		businessReview = []service.BusinessContentReview{{TaskID: result.TaskID, BaseID: planState.BusinessTemplateBaseID, Status: "filling", OwnerID: userID}}
	}
	sectionState, persistErr := h.planSvc.PersistContentGenerationStartWithLayout(
		c.Request().Context(), tenantID, projectID, result.TaskID, pendingSections, layoutEnabled, target, imagePlan, wordRange, &postprocessing, businessReview...,
	)
	if persistErr != nil {
		if h.logger != nil {
			h.logger.Warn("写入正文启动状态失败: " + persistErr.Error())
		}
	} else {
		h.startContentRule(c.Request().Context(), tenantID, projectID, userID, result.TaskID, ruleInput, ruleErr, provider, modelCfg)
		if wantBusiness {
			h.startBusinessAutoFill(tenantID, projectID, userID, result.TaskID, provider, modelCfg)
		}
	}

	// 更新步骤
	if err := h.planSvc.UpdateStep(c.Request().Context(), tenantID, projectID, "content-edit"); err != nil {
		c.Logger().Warnf("更新步骤失败: %v", err)
	}

	runningTask := map[string]any{
		"task_id":  result.TaskID,
		"type":     "content-generation",
		"status":   "running",
		"progress": 5,
		"logs":     []string{"正文生成任务已启动"},
	}
	if wantBusiness {
		h.publishBusinessContentState(c.Request().Context(), tenantID, projectID, userID)
	} else if persistErr == nil {
		h.publishContentTask(tenantID, userID, projectID, map[string]any{
			"task": runningTask,
			"technicalPlanPatch": map[string]any{
				"contentGenerationTask":     runningTask,
				"contentGenerationSections": sectionState,
			},
		})
	}

	resp := map[string]any{
		"taskId":       result.TaskID,
		"sectionCount": result.SectionCount,
		"status":       "running",
		"type":         "content-generation",
	}
	if sectionImagePlan != nil && (sectionImagePlan.TotalGroups > 0 || (!req.DisableImages && imageCountForSections(req, len(sections)) > 0)) {
		resp["imagePlan"] = sectionImagePlan
	}

	return httpx.OK(c, resp)
}

func (h *Content) contentSavingObserver(tenant, project, owner string) func(context.Context, string) {
	return func(ctx context.Context, taskID string) {
		statusCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		task, err := h.planSvc.PersistContentSaving(statusCtx, tenant, project, taskID)
		if err != nil {
			h.logger.Warn("写入正文保存阶段失败", "task_id", taskID, "error", err)
			return
		}
		h.publishContentTask(tenant, owner, project, map[string]any{
			"task": task, "technicalPlanPatch": map[string]any{"contentGenerationTask": task},
		})
	}
}

func (h *Content) contentProgressObserver(tenantID, projectID, userID string, target service.TargetedContentGeneration) func(content.ProgressSnapshot) {
	return func(snap content.ProgressSnapshot) {
		logLine := ""
		if snap.TotalCount > 0 {
			logLine = fmt.Sprintf("正文进度 %d/%d", snap.DoneCount, snap.TotalCount)
		}
		sectionState, persistErr := h.planSvc.PersistContentGenerationProgress(
			context.Background(), tenantID, projectID, snap.TaskID, snap.Progress, logLine, target.DropRetainedSections(snap.Sections),
		)
		if persistErr != nil {
			if h.logger != nil {
				h.logger.Warn("写入正文增量进度失败: " + persistErr.Error())
			}
			return
		}
		if sectionState == nil {
			return
		}
		// 已完成小节提前落到节点表，load-state 与导出可见部分成果。
		h.persistProgressedSections(tenantID, projectID, snap.Completed, target)
		h.publishContentTask(tenantID, userID, projectID, map[string]any{
			"task": map[string]any{
				"task_id":  snap.TaskID,
				"type":     "content-generation",
				"status":   "running",
				"progress": snap.Progress,
				"logs":     []string{logLine},
			},
			"technicalPlanPatch": map[string]any{
				"contentGenerationTask": map[string]any{
					"task_id":  snap.TaskID,
					"type":     "content-generation",
					"status":   "running",
					"progress": snap.Progress,
					"logs":     []string{logLine},
				},
				"contentGenerationSections": sectionState,
			},
		})
	}
}

func (h *Content) recordContentEvent(taskID string, payload json.RawMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if rec := h.tasks[taskID]; rec != nil {
		rec.Events = append(rec.Events, payload)
		if len(rec.Events) > 3000 {
			rec.Events = rec.Events[len(rec.Events)-2000:]
		}
	}
}

func (h *Content) publishContentTask(tenantID, userID, projectID string, payload map[string]any) {
	if h.bus == nil {
		return
	}
	h.bus.Publish("task", events.Scope{
		TenantID:  tenantID,
		UserID:    userID,
		ProjectID: projectID,
	}, payload)
}

// persistProgressedSections 把增量成功小节写进节点正文。
func (h *Content) persistProgressedSections(tenantID, projectID string, sections map[string]string, target service.TargetedContentGeneration) {
	if h.planSvc == nil || len(sections) == 0 {
		return
	}
	for id, body := range sections {
		if target.RetainsExistingBody(id) {
			continue
		}
		if err := h.planSvc.UpdateSectionContentByProject(context.Background(), tenantID, projectID, id, body); err != nil && h.logger != nil {
			h.logger.Warn("增量写入小节正文失败: " + err.Error())
		}
	}
}

func (h *Content) beginContentStart(tenantID, projectID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	scope := [2]string{tenantID, projectID}
	if h.starting[scope] {
		return false
	}
	for _, rec := range h.tasks {
		if rec.TenantID == tenantID && rec.ProjectID == projectID && !rec.Done {
			return false
		}
	}
	h.starting[scope] = true
	return true
}

func (h *Content) endContentStart(tenantID, projectID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.starting, [2]string{tenantID, projectID})
}

func (h *Content) checkpointContentPause(tenantID, projectID, userID string) func(context.Context, content.ProgressSnapshot) error {
	return func(ctx context.Context, snapshot content.ProgressSnapshot) error {
		if fillErr := h.pauseBusinessAutoFill(ctx, tenantID, projectID, snapshot.TaskID); fillErr != nil {
			return fillErr
		}
		task, sectionState, err := h.planSvc.PersistContentGenerationCheckpoint(
			ctx, tenantID, projectID, snapshot.TaskID, "paused", snapshot.Progress, snapshot.Sections, snapshot.Completed, snapshot.Restoration,
		)
		if ruleErr := h.pauseContentRule(ctx, tenantID, projectID, snapshot.TaskID); err == nil && ruleErr != nil {
			h.logger.Warn("暂停规则和页码编制失败", "task_id", snapshot.TaskID, "error", ruleErr)
		}
		status := "paused"
		if err != nil {
			status = "error"
			task = map[string]any{"task_id": snapshot.TaskID, "type": "content-generation", "status": status, "error": err.Error()}
		}
		h.MarkDone(snapshot.TaskID, status)
		if h.activeTracker != nil {
			h.activeTracker.MarkDone(snapshot.TaskID, status)
		}
		if state, loadErr := h.planSvc.LoadState(ctx, tenantID, projectID); err == nil && loadErr == nil && (state.BusinessContentReview != nil || state.RulePageRun != nil) {
			h.publishContentPlanState(tenantID, projectID, userID, state)
		} else {
			patch := map[string]any{"contentGenerationTask": task}
			if err == nil {
				patch["contentGenerationSections"] = sectionState
			}
			h.publishContentTask(tenantID, userID, projectID, map[string]any{
				"task": task, "technicalPlanPatch": patch,
			})
		}
		return err
	}
}

func (h *Content) Pause(c echo.Context) error {
	tenantID, userID := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	state, err := h.planSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return httpx.Internal(err)
	}
	task := state.ContentGenerationTask
	if task["status"] == "paused" {
		return httpx.OK(c, task)
	}
	taskID, _ := task["task_id"].(string)
	rule := contentRuleRun(state, taskID)
	if review := state.BusinessContentReview; review != nil && review.Status == "filling" && review.TechnicalStatus == "success" {
		if err := h.pauseBusinessAutoFill(ctx, tenantID, projectID, taskID); err != nil {
			return httpx.Fail(c, "PAUSE_FAILED", err.Error())
		}
		if err := h.pauseContentRule(ctx, tenantID, projectID, taskID); err != nil {
			return httpx.Fail(c, "PAUSE_FAILED", err.Error())
		}
		state, err = h.planSvc.LoadState(ctx, tenantID, projectID)
		if err != nil {
			return httpx.Internal(err)
		}
		// The worker may have completed while the pause request was in transit.
		if review := state.BusinessContentReview; review != nil && review.Status == "reviewing" {
			return h.pauseBusinessReview(c, tenantID, projectID, userID, taskID)
		}
		h.publishRulePageParentState(bidScopeKey{tenantID, projectID}, userID, state)
		return httpx.OK(c, state.ContentGenerationTask)
	}
	if review := state.BusinessContentReview; review != nil && review.Status == "reviewing" && review.TechnicalStatus == "success" {
		return h.pauseBusinessReview(c, tenantID, projectID, userID, taskID)
	}
	if rule != nil && rule.Status == "running" && state.ContentTechnicalStatus == "success" {
		if err := h.rulePages.stopRulePage(ctx, rule, errRulePagePaused); err != nil {
			return httpx.Fail(c, "PAUSE_FAILED", err.Error())
		}
		state, err = h.planSvc.LoadState(ctx, tenantID, projectID)
		if err != nil {
			return httpx.Internal(err)
		}
		return httpx.OK(c, state.ContentGenerationTask)
	}
	h.mu.RLock()
	var pause func(context.Context) error
	if rec := h.tasks[taskID]; rec != nil && rec.TenantID == tenantID && rec.ProjectID == projectID {
		pause = rec.Pause
	}
	h.mu.RUnlock()
	if pause == nil {
		return httpx.Fail(c, "NO_RUNNING_TASK", "当前没有正在生成的正文任务")
	}
	if err := pause(ctx); err != nil {
		return httpx.Fail(c, "PAUSE_FAILED", err.Error())
	}
	state, err = h.planSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(c, state.ContentGenerationTask)
}

// contentSections 从目录树提取待生成小节。
func contentSections(state *service.PlanState, req generateRequest) ([]content.Section, error) {
	if len(state.Outline) == 0 {
		return nil, fmt.Errorf("目录为空，请先生成目录")
	}

	// 建父子关系表，找出叶子节点
	hasChild := make(map[string]bool)
	for _, n := range state.Outline {
		if n.ParentNodeID != nil {
			hasChild[*n.ParentNodeID] = true
		}
	}

	// 指定了 NodeIDs 就只生成那些
	wanted := make(map[string]bool, len(req.NodeIDs))
	for _, id := range req.NodeIDs {
		wanted[id] = true
	}

	// 计算每节目标字数：有全文总量时按叶子均分（不再抬到 300/800）。
	targetPerSection := 0
	leafCount := 0
	for _, n := range state.Outline {
		if !hasChild[n.NodeID] && isTechnicalContentMode(n.ContentMode) {
			leafCount++
		}
	}
	if req.TotalWords > 0 && leafCount > 0 {
		targetPerSection = req.TotalWords / leafCount
		if targetPerSection < 1 {
			targetPerSection = 1
		}
	} else if req.TargetWordsPerSection > 0 {
		targetPerSection = req.TargetWordsPerSection
	}
	if targetPerSection <= 0 {
		targetPerSection = 800 // 默认每节 800 字（无总量时）
	}

	// 构造路径（如「第一章 项目总述 > 1.1 项目背景」）
	titleByID := make(map[string]string, len(state.Outline))
	parentByID := make(map[string]*string, len(state.Outline))
	for _, n := range state.Outline {
		titleByID[n.NodeID] = n.Title
		parentByID[n.NodeID] = n.ParentNodeID
	}

	buildPath := func(nodeID string) string {
		var parts []string
		cur := nodeID
		// 最多 5 层，防环
		for i := 0; i < 5 && cur != ""; i++ {
			if t, ok := titleByID[cur]; ok {
				parts = append([]string{t}, parts...)
			}
			next, ok := parentByID[cur]
			if !ok || next == nil {
				break
			}
			cur = *next
		}
		return joinPath(parts)
	}

	responses := state.ChapterResponses(req.TotalWords)
	out := make([]content.Section, 0, 32)
	for _, n := range state.Outline {
		if hasChild[n.NodeID] || !isTechnicalContentMode(n.ContentMode) {
			continue
		}
		if len(wanted) > 0 && !wanted[n.NodeID] {
			continue
		}

		// 已有正文的跳过（支持断点续生成）
		if !req.Force && n.Content != "" && len([]rune(n.Content)) > 50 {
			continue
		}

		description := n.Description
		response := responses[n.NodeID]
		words := targetPerSection
		if response.Words > 0 {
			words = response.Words
		}
		for _, point := range response.Points {
			description += "\n请结合本节职责响应评分项「" + point.Title + "」：" + point.Requirement
		}
		if requirement := strings.TrimSpace(req.Requirement); len(wanted) == 1 && requirement != "" {
			description = strings.TrimSpace(description + "\n\n本次用户补充要求：" + requirement)
		}
		out = append(out, content.Section{
			NodeID:      n.NodeID,
			Title:       n.Title,
			Path:        buildPath(n.NodeID),
			Description: description,
			TargetWords: words,
			Level:       int(n.Level),
		})
	}

	return out, nil
}

func isTechnicalContentMode(mode *string) bool {
	if mode == nil {
		return true
	}
	switch *mode {
	case "", "ai-generate", "technical":
		return true
	default:
		return false
	}
}

// joinPath 用「 > 」连接路径片段。
func joinPath(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += " > "
		}
		out += p
	}
	return out
}

// PreviewImagePlan 预览配图编排结果（不启动生成）。
//
// 用途：让用户在生成正文前先看「打算怎么配图」，
// 不满意可以调参数重试。
func (h *Content) PreviewImagePlan(c echo.Context) error {
	tenantID, _ := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	var req generateRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	state, err := h.planSvc.LoadState(c.Request().Context(), tenantID, projectID)
	if err != nil {
		return httpx.Internal(err)
	}
	if req.UseSavedImageLayouts {
		applyContentPlanDefaults(&req, state)
	}
	sections, err := contentSections(state, req)
	if err != nil {
		return httpx.Fail(c, "NO_SECTIONS", err.Error())
	}

	plan := &imageplan.Plan{}
	count := imageCountForSections(req, len(sections))
	if !req.DisableImages && (count > 0 || req.ImageQuantityPercent == nil && !req.UseSavedImageLayouts) {
		plan, err = planSectionImages(req, state, sections, count)
		if err != nil {
			return httpx.Fail(c, "PLAN_FAILED", err.Error())
		}
	}

	prompt := plan.FormatPrompt()
	if plan.TotalGroups > 0 {
		prompt = contentImagePlanPrompt(plan, contentHTMLImageTypes(state))
	}
	return httpx.OK(c, map[string]any{
		"plan":       plan,
		"promptText": prompt,
	})
}

// EventsRequest 是订阅正文生成事件的请求。
type contentEventsRequest struct {
	TaskID string `json:"taskId"`
	Since  int    `json:"since"`
}

// Events 推送正文生成事件。
func (h *Content) Events(c echo.Context) error {
	var req contentEventsRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if req.TaskID == "" {
		return httpx.BadRequest("缺少 taskId")
	}

	res := c.Response()
	res.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	res.Header().Set("Cache-Control", "no-cache, no-transform")
	res.Header().Set("Connection", "keep-alive")
	res.Header().Set("X-Accel-Buffering", "no")
	res.WriteHeader(200)

	writeSSE := func(event string, data any) {
		b, err := json.Marshal(data)
		if err != nil {
			b = []byte("{}")
		}
		fmt.Fprintf(res, "event: %s\ndata: %s\n\n", event, b)
		res.Flush()
	}

	sent := req.Since
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-c.Request().Context().Done():
			return nil
		case <-heartbeat.C:
			fmt.Fprint(res, ": ping\n\n")
			res.Flush()
		case <-ticker.C:
			h.mu.Lock()
			rec, ok := h.tasks[req.TaskID]
			if !ok {
				h.mu.Unlock()
				writeSSE("error", map[string]string{"message": "任务不存在"})
				return nil
			}
			var pending []json.RawMessage
			if sent < len(rec.Events) {
				pending = append(pending, rec.Events[sent:]...)
			}
			done := rec.Done
			status := rec.Status
			errMsg := rec.Error
			h.mu.Unlock()

			for _, ev := range pending {
				writeSSE("agent", json.RawMessage(ev))
				sent++
			}

			if done {
				payload := map[string]any{"status": status, "eventCount": sent}
				if errMsg != "" {
					payload["error"] = errMsg
				}
				writeSSE("done", payload)
				return nil
			}
		}
	}
}

// contentResultRequest 是查询结果的请求。
type contentResultRequest struct {
	TaskID       string `json:"taskId"`
	WorkspaceDir string `json:"workspaceDir"`
	// Save 为 true 时把结果写入数据库
	Save bool `json:"save"`
}

// Result 收集并可选地保存正文。
func (h *Content) Result(c echo.Context) error {
	tenantID, _ := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	var req contentResultRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if req.Save {
		if tasks, ok := h.activeTracker.(*Task); ok {
			release, err := tasks.reserveBidProject(bidScopeKey{tenantID, projectID})
			if err != nil {
				return err
			}
			defer release()
		}
	}
	workspaceDir, err := resolveTaskWorkspace(c, h.taskRunLister, tenantID, projectID, "content-generation", req.TaskID, req.WorkspaceDir)
	if err != nil {
		return err
	}
	collected, err := content.CollectResult(workspaceDir)
	if err != nil {
		return httpx.Fail(c, "PARSE_FAILED", err.Error())
	}

	saved := 0
	if req.Save {
		state, err := h.planSvc.LoadState(c.Request().Context(), tenantID, projectID)
		if err != nil {
			return httpx.Internal(err)
		}
		currentID, _ := state.ContentGenerationTask["task_id"].(string)
		if currentID != "" && req.TaskID != "" && req.TaskID != currentID {
			return httpx.Conflict("TASK_REPLACED", "该正文任务已被替换，请打开当前任务")
		}
		target := service.ContentGenerationTarget(state.ContentGenerationTask)
		if len(target.NodeIDs) > 0 && req.TaskID == "" {
			return httpx.BadRequest("缺少任务标识")
		}
		for _, sec := range collected.Sections {
			if sec.Error != "" || sec.Content == "" {
				continue
			}
			if len(target.NodeIDs) > 0 && !slices.Contains(target.NodeIDs, sec.NodeID) {
				continue
			}
			if target.RetainsExistingBody(sec.NodeID) && state.ContentGenerationTask["status"] != "success" {
				continue
			}
			if err := h.planSvc.SaveSectionContent(c.Request().Context(), tenantID, projectID, sec.NodeID, sec.Content); err != nil {
				c.Logger().Warnf("保存小节 %s 失败: %v", sec.Title, err)
				continue
			}
			saved++
		}
	}

	return httpx.OK(c, map[string]any{
		"sections":     collected.Sections,
		"totalWords":   collected.TotalWords,
		"sectionCount": len(collected.Sections),
		"savedCount":   saved,
	})
}

// resumeRequest 是恢复请求。
type resumeRequest struct {
	// TaskID 要恢复的旧任务
	TaskID string `json:"taskId"`
	// 以下可选，不传则读旧任务记录的配置
	TenderMarkdownPath    string `json:"tenderMarkdownPath"`
	TargetWordsPerSection int    `json:"targetWordsPerSection"`
	TotalWords            int    `json:"totalWords"`
	// 配图参数（沿用原任务的编排）
	TotalImages         int      `json:"totalImages"`
	MaxImagesPerSection int      `json:"maxImagesPerSection"`
	EnabledImageKinds   []string `json:"enabledImageKinds"`
	DisableImages       bool     `json:"disableImages"`
}

// Resume 从中断处继续生成正文。
//
// **恢复原理**：
//
//	不依赖 sidecar 会话（重启后已失效），而是复用旧工作区 ——
//	Agent 上次写的章节文件和 content-manifest.json 都还在磁盘上。
//
//	步骤：
//	  1. 从任务记录找到旧工作区（task_runs.workspace_dir）
//	  2. 扫描 manifest，算出已完成小节（校验文件真实存在）
//	  3. 用同一工作区重启，Prompt 列出已完成小节让 Agent 跳过
//
// **为什么 Agent 会跳过**：Prompt 里有「恢复任务」段落明确列出
// 已完成的 nodeId；manifest 也不会被覆盖（prepareInputs 在
// resume 模式跳过已存在文件）。
func (h *Content) Resume(c echo.Context) error {
	tenantID, userID := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}

	var req resumeRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if req.TaskID == "" {
		return httpx.BadRequest("缺少 taskId")
	}
	return h.resume(c, tenantID, projectID, userID, req)
}

func (h *Content) resume(c echo.Context, tenantID, projectID, userID string, req resumeRequest) error {
	if t, ok := h.activeTracker.(*Task); ok {
		scope := bidScopeKey{tenantID, projectID}
		release, err := t.reserveBidScope(scope)
		if err != nil && h.waitFailedBusinessAutoFill(c.Request().Context(), scope, req.TaskID) {
			release, err = t.reserveBidScope(scope)
		}
		if err != nil {
			return err
		}
		defer release()
	}
	if !h.beginContentStart(tenantID, projectID) {
		return httpx.Conflict("TASK_RUNNING", "已有正文生成任务在运行")
	}
	defer h.endContentStart(tenantID, projectID)

	planState, err := h.planSvc.LoadState(c.Request().Context(), tenantID, projectID)
	if err != nil {
		return httpx.Internal(err)
	}
	if err := planState.ValidateCurrentDraft(); err != nil {
		return err
	}
	if planState.DocumentAdjustmentEnabled {
		return httpx.Conflict("DOCUMENT_ADJUSTMENT_ENABLED", "投标文件已启用 AI 调整，请先重置正文阶段再生成")
	}
	rule := contentRuleRun(planState, req.TaskID)
	resumption, err := h.prepareRuleResumption(c.Request().Context(), tenantID, projectID, planState, rule)
	if err != nil {
		return httpx.Fail(c, "RESUME_FAILED", err.Error())
	}
	if review := planState.BusinessContentReview; review != nil && review.TaskID == req.TaskID && review.Status == "paused" && review.TechnicalStatus == "success" {
		return h.resumeBusinessReview(c, tenantID, projectID, userID, req.TaskID, resumption)
	}
	review := planState.BusinessContentReview
	resumeBusinessFill := review != nil && review.TaskID == req.TaskID && (review.Status == "fill-paused" || review.Status == "fill-error")
	if resumeBusinessFill && planState.ContentTechnicalStatus == "success" {
		if err := h.resumeRemainingBusinessAutoFill(c.Request().Context(), tenantID, projectID, userID, *review, resumption); err != nil {
			return httpx.Fail(c, "RESUME_FAILED", err.Error())
		}
		return httpx.OK(c, map[string]any{"taskId": req.TaskID, "status": "running", "resumed": true})
	}
	if resumption != nil && planState.ContentTechnicalStatus == "success" {
		h.trackBusinessContent(tenantID, projectID, req.TaskID)
		if err := h.resumeRule(c.Request().Context(), tenantID, projectID, userID, resumption); err != nil {
			h.finishBusinessContent(req.TaskID, "paused")
			return httpx.Fail(c, "RESUME_FAILED", err.Error())
		}
		return httpx.OK(c, map[string]any{"taskId": req.TaskID, "status": "running", "resumed": true})
	}

	// 1. 找旧任务的工作区
	if h.taskRunLister == nil {
		return httpx.Fail(c, "NOT_ENABLED", "任务记录未启用，无法恢复")
	}
	runs, err := h.taskRunLister.ListByProject(c.Request().Context(), tenantID, projectID, 200)
	if err != nil {
		return httpx.Internal(err)
	}

	var workspaceDir string
	var oldStatus string
	for _, run := range runs {
		if run.TaskID == req.TaskID && run.Kind == "content-generation" {
			workspaceDir = run.WorkspaceDir
			oldStatus = run.Status
			break
		}
	}
	if workspaceDir == "" {
		return httpx.NotFound("找不到该任务的工作区")
	}
	switch oldStatus {
	case "paused", "interrupted", "error":
	default:
		return httpx.Conflict("NOT_RESUMABLE", "该正文任务当前不可恢复")
	}

	// 2. 扫描断点
	scan, err := h.runner.ScanResumeState(workspaceDir)
	if err != nil {
		return httpx.Fail(c, "SCAN_FAILED", "扫描进度失败："+err.Error())
	}
	if len(scan.Sections) == 0 {
		return httpx.Fail(c, "NOTHING_TO_RESUME", "工作区未记录需要生成的正文小节")
	}

	// 3. 加载当前目录的小节
	sectionIDs := make([]string, 0, len(scan.Sections))
	for _, section := range scan.Sections {
		sectionIDs = append(sectionIDs, section.NodeID)
	}
	latestTaskID, _ := planState.ContentGenerationTask["task_id"].(string)
	if latestTaskID != req.TaskID {
		return httpx.Conflict("TASK_REPLACED", "该正文任务已被替换，请打开当前任务")
	}
	target := service.ContentGenerationTarget(planState.ContentGenerationTask)
	if len(target.NodeIDs) > 0 {
		actual := slices.Clone(sectionIDs)
		expected := slices.Clone(target.NodeIDs)
		slices.Sort(actual)
		slices.Sort(expected)
		if !slices.Equal(actual, expected) {
			return httpx.Conflict("OUTLINE_CHANGED", "工作区章节范围已变更，请重新启动正文生成")
		}
		sectionIDs = target.NodeIDs
	}
	originalPlan, err := readOriginalPlan(c.Request().Context(), h.artifacts, tenantID, projectID, planState.OriginalPlanFile)
	if err != nil {
		return httpx.Fail(c, "ORIGINAL_PLAN_UNAVAILABLE", err.Error())
	}
	originalHash := ""
	if len(originalPlan) > 0 {
		originalHash = storage.HashBytes(originalPlan)
	}
	if originalHash != scan.OriginalPlanHash {
		return httpx.Conflict("ORIGINAL_PLAN_CHANGED", "原方案已变更，请重新启动正文生成")
	}
	generation := generateRequest{
		TargetWordsPerSection: req.TargetWordsPerSection, TotalWords: req.TotalWords,
		NodeIDs: sectionIDs, Force: true, DisableImages: req.DisableImages,
		Requirement: target.Requirement,
		TotalImages: req.TotalImages, MaxImagesPerSection: req.MaxImagesPerSection,
		EnabledImageKinds: req.EnabledImageKinds,
	}
	globalFacts := applyContentPlanDefaults(&generation, planState)
	sections, err := contentSections(planState, generation)
	if err != nil {
		return httpx.Fail(c, "NO_SECTIONS", err.Error())
	}
	if len(sections) != len(scan.Sections) {
		return httpx.Conflict("OUTLINE_CHANGED", "目录已变更，请重新启动正文生成")
	}
	var restorationSections []content.Section
	if scan.RestorationOutlineHash != "" {
		restorationSections, err = contentSections(planState, generateRequest{Force: true})
		if err != nil || content.OriginalRestorationOutlineHash(restorationSections) != scan.RestorationOutlineHash {
			return httpx.Conflict("OUTLINE_CHANGED", "原方案对应的目录已变更，请重新启动正文生成")
		}
	}

	// 4. 只保留未完成的小节
	pending := make([]content.Section, 0, len(sections))
	for _, sec := range sections {
		if scan.Completed[sec.NodeID] {
			continue
		}
		pending = append(pending, sec)
	}

	layoutEnabled, _ := planState.ContentGenerationTask["layout_enabled"].(bool)
	wordRange := service.SavedContentWordRange(planState.ContentGenerationTask)
	postprocessing, configured := service.SavedContentPostprocessing(planState.ContentGenerationTask)
	var savedPostprocessing *service.ContentPostprocessing
	if configured {
		generation.TableRequirement = postprocessing.TableRequirement
		savedPostprocessing = &postprocessing
	}
	finalizeOnly := scan.FinalizationReady && len(pending) == 0
	if !finalizeOnly && len(pending) == 0 && !layoutEnabled && !wordRange.Enabled() && !postprocessing.Audit && !postprocessing.CleanTables() {
		items, _ := scan.WorkspaceProgress(sections)
		progressSections := content.ProgressMap(items)
		completed := make(map[string]string, len(items))
		for _, item := range items {
			if item.Status == "success" {
				completed[item.NodeID] = item.Content
			}
		}
		task, sectionState, err := h.planSvc.PersistContentGenerationCheckpoint(c.Request().Context(), tenantID, projectID, req.TaskID,
			"success", 100, progressSections, completed, scan.Restoration)
		if err != nil {
			return httpx.Fail(c, "RESUME_FAILED", err.Error())
		}
		if resumeBusinessFill {
			if err := h.resumeRemainingBusinessAutoFill(c.Request().Context(), tenantID, projectID, userID, *review, resumption); err != nil {
				return httpx.Fail(c, "RESUME_FAILED", err.Error())
			}
			return httpx.OK(c, map[string]any{"taskId": req.TaskID, "status": "running", "resumed": true})
		}
		if resumption != nil {
			h.trackBusinessContent(tenantID, projectID, req.TaskID)
			if err := h.resumeRule(c.Request().Context(), tenantID, projectID, userID, resumption); err != nil {
				h.finishBusinessContent(req.TaskID, "paused")
				return httpx.Fail(c, "RESUME_FAILED", err.Error())
			}
			return httpx.OK(c, map[string]any{"taskId": req.TaskID, "status": "running", "resumed": true})
		}
		if review := planState.BusinessContentReview; review != nil && review.Status != "completed" {
			h.trackBusinessContent(tenantID, projectID, req.TaskID)
			h.publishBusinessContentState(c.Request().Context(), tenantID, projectID, userID)
			return httpx.OK(c, map[string]any{"taskId": req.TaskID, "status": "running", "resumed": true})
		}
		h.publishContentTask(tenantID, userID, projectID, map[string]any{
			"task": task,
			"technicalPlanPatch": map[string]any{
				"contentGenerationTask": task, "contentGenerationSections": sectionState,
			},
		})
		return httpx.OK(c, map[string]any{
			"taskId":         req.TaskID,
			"status":         "already-complete",
			"message":        "该任务所有章节都已完成，无需恢复",
			"resumed":        false,
			"completedCount": len(scan.Completed),
		})
	}

	// 5. 续接仅执行尚未完成小节的原配图安排。
	var sectionImagePlan *imageplan.Plan
	var htmlImageTypes string
	checkHTMLFigureLayout, _ := planState.ContentGenerationOptions["htmlImageOptimization"].(bool)
	imagePlan, err := service.SavedContentImagePlan(planState.ContentGenerationTask)
	if err != nil {
		return httpx.Internal(err)
	}
	if imagePlan != nil {
		sectionImagePlan = imagePlan.Plan.ForSections(contentSectionSet(pending))
		htmlImageTypes = imagePlan.HTMLTypes
	} else {
		// Older tasks have no snapshot. Preserve their original fallback when first resumed.
		imageCount := imageCountForSections(generation, len(sections))
		if !generation.DisableImages && imageCount > 0 {
			if plan, planErr := planSectionImages(generation, planState, pending, imageCount); planErr == nil {
				sectionImagePlan = plan
				htmlImageTypes = contentHTMLImageTypes(planState)
			}
		}
	}

	// 6. 事件缓冲（与 Generate 一致）
	var (
		mu         sync.Mutex
		events     []json.RawMessage
		registered bool
	)
	onEvent := func(ev agent.TaskEvent) {
		mu.Lock()
		defer mu.Unlock()
		if registered {
			h.recordContentEvent(req.TaskID, ev.Data)
			return
		}
		events = append(events, ev.Data)
		if len(events) > 3000 {
			events = events[len(events)-2000:]
		}
	}

	// 恢复时用租户当前配置（不支持请求级覆盖 —— 恢复的是旧任务，
	// 模型应该沿用现在配置的，而不是旧任务当时的）
	provider, modelCfg, err := h.settings.ProviderForProject(c.Request().Context(), tenantID, projectID)
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}

	tenderPath, cleanup, err := requestTenderMarkdown(c, h.planSvc, tenantID, projectID)
	if err != nil {
		return err
	}
	defer cleanup()

	// 7. 启动恢复任务
	ready := make(chan struct{})
	defer close(ready)
	minWords := generation.TotalWords
	if len(target.NodeIDs) > 0 {
		minWords = 0
	}
	result, err := h.runner.Start(c.Request().Context(), content.StartOptions{
		TenantID:              tenantID,
		ProjectID:             projectID,
		OwnerID:               userID,
		TenderMarkdownPath:    tenderPath,
		OriginalPlan:          originalPlan,
		RestorationSections:   restorationSections,
		Provider:              provider,
		Model:                 modelCfg,
		ToolDecls:             h.toolDecls,
		Sections:              sections,
		GlobalFacts:           globalFacts,
		GlobalFactsMode:       planState.GlobalFactsMode,
		MinWords:              minWords,
		ImagePlan:             sectionImagePlan,
		HTMLImageTypes:        htmlImageTypes,
		CheckHTMLFigureLayout: checkHTMLFigureLayout,
		TableRequirement:      generation.TableRequirement,
		Resume: &content.ResumeState{
			TaskID:         req.TaskID,
			WorkspaceDir:   workspaceDir,
			BodyFormat:     scan.BodyFormat,
			SectionFiles:   scan.SectionFiles,
			Completed:      scan.Completed,
			CompletedCount: len(scan.Completed),
			FinalizeOnly:   finalizeOnly,
		},
		OnPlanning:     h.contentPlanningObserver(tenantID, projectID, userID),
		OnRestoring:    h.contentRestorationObserver(tenantID, projectID, userID),
		OnSaving:       h.contentSavingObserver(tenantID, projectID, userID),
		OnEvent:        onEvent,
		OnWordRepair:   h.contentWordRepairStage(wordRange, tenantID, projectID, userID, planState, globalFacts, provider, modelCfg, sections),
		OnAudit:        h.contentAuditStage(postprocessing.Audit, tenantID, projectID, userID, globalFacts, provider, modelCfg, planState, sections),
		OnTableCleanup: h.contentTableCleanupStage(postprocessing.CleanTables(), tenantID, projectID, userID),
		OnLayout:       h.contentLayoutStage(layoutEnabled, tenantID, projectID, userID, globalFacts, provider, modelCfg, sections),
		OnPaused:       h.checkpointContentPause(tenantID, projectID, userID),
		OnProgress:     h.contentProgressObserver(tenantID, projectID, userID, target),
		Ready:          ready,
	})
	if err != nil {
		return httpx.Fail(c, "RESUME_FAILED", err.Error())
	}

	// 8. 登记事件缓冲（沿用同一个 taskId，前端可继续订阅）
	mu.Lock()
	h.mu.Lock()
	h.tasks[result.TaskID] = &contentTaskState{
		TaskID: result.TaskID, Status: "running", Events: events, StartedAt: time.Now(),
		TenantID: tenantID, ProjectID: projectID, Pause: result.Pause,
	}
	registered = true
	h.mu.Unlock()
	mu.Unlock()
	if h.activeTracker != nil {
		h.activeTracker.TrackContent(result.TaskID, tenantID, projectID)
	}
	items, _ := scan.WorkspaceProgress(sections)
	progressSections := content.ProgressMap(items)
	if _, err := h.planSvc.PersistContentGenerationStartWithLayout(c.Request().Context(), tenantID, projectID, result.TaskID, progressSections, layoutEnabled, target, imagePlan, wordRange, savedPostprocessing); err != nil {
		return httpx.Internal(err)
	}
	if err := h.resumeRule(c.Request().Context(), tenantID, projectID, userID, resumption); err != nil {
		h.logger.Warn("恢复规则和页码任务失败", "task_id", req.TaskID, "error", err)
	}
	if resumeBusinessFill {
		if err := h.resumeBusinessAutoFill(c.Request().Context(), tenantID, projectID, userID, *review); err != nil {
			h.logger.Warn("恢复商务模版填写失败", "task_id", req.TaskID, "error", err)
		}
	}
	h.contentProgressObserver(tenantID, projectID, userID, target)(content.ProgressSnapshot{
		TaskID: result.TaskID, DoneCount: len(scan.Completed), TotalCount: len(sections),
		Progress: 10 + len(scan.Completed)*80/len(sections), Sections: progressSections,
	})

	if planState.BusinessContentReview != nil {
		h.publishBusinessContentState(c.Request().Context(), tenantID, projectID, userID)
	}

	return httpx.OK(c, map[string]any{
		"taskId":         result.TaskID,
		"resumed":        true,
		"previousStatus": oldStatus,
		"completedCount": len(scan.Completed),
		"pendingCount":   len(pending),
		"status":         "running",
	})
}
