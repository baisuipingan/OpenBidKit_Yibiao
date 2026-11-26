package handler

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/bidsection"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

const bidSectionTaskType = "bid-section-extraction"

type bidScopeKey struct {
	tenantID, projectID string
}

type pendingBidAnalysis struct {
	originalHash string
	request      startBidAnalysisRequest
}

func (t *Task) SetTextAgent(s *agent.Service) {
	t.textAgent = s
}

// reserveBidScope retains the existing blocking checks for starting a task or changing the tender scope.
func (t *Task) reserveBidScope(scope bidScopeKey) (func(), error) {
	return t.reserveBidProjectWithTasks(scope, true)
}

// reserveBidProject holds one project's data stable while it is read or written.
func (t *Task) reserveBidProject(scope bidScopeKey) (func(), error) {
	return t.reserveBidProjectWithTasks(scope, false)
}

func (t *Task) reserveBidProjectWithTasks(scope bidScopeKey, checkOtherProjects bool) (func(), error) {
	t.bidScopeMu.Lock()
	defer t.bidScopeMu.Unlock()
	if t.bidScopeBusy[scope] || t.hasRunningBidTask(scope, checkOtherProjects) {
		return nil, httpx.Conflict("TASK_RUNNING", "当前投标文件任务正在运行，请稍后再试")
	}
	t.bidScopeBusy[scope] = true
	var once sync.Once
	return func() {
		once.Do(func() {
			t.bidScopeMu.Lock()
			delete(t.bidScopeBusy, scope)
			t.bidScopeMu.Unlock()
		})
	}, nil
}

func (t *Task) hasRunningBidTask(scope bidScopeKey, checkOtherProjects bool) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, task := range t.tasks {
		if task.Done {
			continue
		}
		switch task.Type {
		case "bid-analysis", "outline-generation", "global-facts-generation":
			if task.Scope == scope || checkOtherProjects {
				return true
			}
		case "content-generation":
			if task.Scope == scope || task.Scope == (bidScopeKey{}) {
				return true
			}
		}
	}
	return false
}

func (t *Task) setPendingBidAnalysis(scope bidScopeKey, pending *pendingBidAnalysis) {
	t.bidScopeMu.Lock()
	defer t.bidScopeMu.Unlock()
	if pending == nil {
		delete(t.pendingBidAnalyses, scope)
		return
	}
	t.pendingBidAnalyses[scope] = *pending
}

func (t *Task) CancelPendingBidAnalysis(c echo.Context) error {
	tenantID, projectID, err := t.scopeOf(c)
	if err != nil {
		return err
	}
	t.setPendingBidAnalysis(bidScopeKey{tenantID, projectID}, nil)
	return httpx.OK(c, map[string]bool{"success": true})
}

func (t *Task) SelectBidSection(c echo.Context) error {
	tenantID, userID := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}
	var req struct {
		SectionID json.RawMessage `json:"sectionId"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	var sectionID string
	if json.Unmarshal(req.SectionID, &sectionID) != nil {
		var section struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(req.SectionID, &section)
		sectionID = section.ID
	}
	if sectionID == "" {
		return httpx.BadRequest("请选择一个标段")
	}
	scope := bidScopeKey{tenantID, projectID}
	release, err := t.reserveBidScope(scope)
	if err != nil {
		return err
	}
	defer release()
	ctx := c.Request().Context()
	state, err := t.planSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return err
	}
	if state.TenderFile == nil || state.BidSectionExtractionStatus != "success" {
		return httpx.BadRequest("请先识别招标文件中的标段")
	}
	sections := decodeBidSections(state.BidSections)
	var title string
	for _, section := range sections {
		if section.ID == sectionID {
			title = section.Title
			break
		}
	}
	if title == "" {
		return httpx.BadRequest("所选标段已失效，请重新识别")
	}
	original, err := t.planSvc.ReadTenderOriginalMarkdown(ctx, tenantID, projectID)
	if err != nil {
		return err
	}
	markdown, err := bidsection.ScopeMarkdown(original, sections, sectionID)
	if err != nil {
		return httpx.BadRequest(err.Error())
	}
	originalHash := state.TenderFile.OriginalContentHash
	if err := t.planSvc.SaveTenderWorkingMarkdown(ctx, tenantID, projectID, userID, originalHash, sectionID, title, markdown); err != nil {
		return err
	}
	t.bidScopeMu.Lock()
	pending, ok := t.pendingBidAnalyses[scope]
	delete(t.pendingBidAnalyses, scope)
	t.bidScopeMu.Unlock()
	message := "已选择【" + title + "】"
	if ok && pending.originalHash == originalHash {
		if _, err := t.launchBidAnalysis(ctx, tenantID, userID, projectID, pending.request); err != nil {
			message += "，解析未启动：" + err.Error()
		}
	}
	return httpx.OK(c, map[string]any{"success": true, "message": message, "markdown": markdown})
}

func decodeBidSections(value any) []bidsection.Section {
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var sections []bidsection.Section
	if json.Unmarshal(data, &sections) != nil {
		return nil
	}
	return sections
}

func hasSelectedBidSection(state *service.PlanState, sections []bidsection.Section) bool {
	for _, section := range sections {
		if section.ID == state.SelectedSectionID && section.Title == state.SelectedSectionTitle {
			return true
		}
	}
	return false
}

func (t *Task) startBidAnalysisForScope(c echo.Context, ctx context.Context, scope bidScopeKey, userID string, req startBidAnalysisRequest) error {
	release, err := t.reserveBidScope(scope)
	if err != nil {
		return err
	}
	state, err := t.planSvc.LoadState(ctx, scope.tenantID, scope.projectID)
	if err != nil || state.TenderFile == nil {
		release()
		if err != nil {
			return err
		}
		return httpx.BadRequest("请先上传招标文件，再开始解析")
	}
	mode := state.BidSectionMode
	if state.BidSectionAutoEnabled {
		mode = ""
		if state.BidSectionAutoMode != nil {
			mode = *state.BidSectionAutoMode
		}
	}
	sections := decodeBidSections(state.BidSections)
	listReady := state.BidSectionExtractionStatus == "success" && len(sections) >= 2
	pending := pendingBidAnalysis{originalHash: state.TenderFile.OriginalContentHash, request: req}
	if mode != state.BidSectionMode || (mode == bidsection.ModeMultiple && !listReady) ||
		(mode == bidsection.ModeSingle && state.SelectedSectionID != "") {
		taskID, err := t.beginBidSectionPreparation(ctx, scope, userID, state, mode, &pending, release)
		if err != nil {
			release()
			return err
		}
		return httpx.OK(c, map[string]any{"success": true, "phase": "preparing", "taskId": taskID})
	}
	defer release()
	if mode == bidsection.ModeMultiple && !hasSelectedBidSection(state, sections) {
		t.setPendingBidAnalysis(scope, &pending)
		return httpx.OK(c, map[string]any{"success": true, "phase": "waiting-selection"})
	}
	t.setPendingBidAnalysis(scope, nil)
	taskID, err := t.launchBidAnalysis(ctx, scope.tenantID, userID, scope.projectID, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"success": true, "phase": "analysis-started", "taskId": taskID, "type": "bid-analysis", "status": "running"})
}

func (t *Task) StartBidSectionExtraction(c echo.Context) error {
	tenantID, userID := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	scope := bidScopeKey{tenantID, projectID}
	release, err := t.reserveBidScope(scope)
	if err != nil {
		return err
	}
	state, err := t.planSvc.LoadState(ctx, tenantID, projectID)
	if err != nil || state.TenderFile == nil {
		release()
		if err != nil {
			return err
		}
		return httpx.BadRequest("请先上传招标文件，再识别标段")
	}
	taskID, err := t.beginBidSectionPreparation(ctx, scope, userID, state, bidsection.ModeMultiple, nil, release)
	if err != nil {
		release()
		return err
	}
	return httpx.OK(c, map[string]any{"success": true, "taskId": taskID, "task_id": taskID})
}

func (t *Task) beginBidSectionPreparation(ctx context.Context, scope bidScopeKey, userID string, state *service.PlanState, mode string, pending *pendingBidAnalysis, release func()) (string, error) {
	taskID := uuid.NewString()
	originalHash := state.TenderFile.OriginalContentHash
	task := map[string]any{
		"task_id": taskID, "type": bidSectionTaskType, "status": "running",
		"progress": 0, "started_at": time.Now().UTC(),
	}
	if err := t.planSvc.SaveBidSectionUpdate(ctx, scope.tenantID, scope.projectID, service.BidSectionUpdate{
		OriginalHash: originalHash, Status: "running", Task: task,
	}); err != nil {
		return "", err
	}
	t.setPendingBidAnalysis(scope, pending)
	t.Track(taskID, bidSectionTaskType)
	t.publishBidSectionState(ctx, scope, userID, task)
	go func(task map[string]any) {
		defer release()
		runCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		preparedMode, err := t.prepareBidSections(runCtx, scope, userID, state, mode, pending)
		finalCtx, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		if err == nil && preparedMode == bidsection.ModeSingle && pending != nil {
			t.bidScopeMu.Lock()
			waiting, stillPending := t.pendingBidAnalyses[scope]
			delete(t.pendingBidAnalyses, scope)
			t.bidScopeMu.Unlock()
			current, loadErr := t.planSvc.LoadState(finalCtx, scope.tenantID, scope.projectID)
			if loadErr != nil {
				err = loadErr
			} else if stillPending && current.TenderFile != nil && current.TenderFile.OriginalContentHash == waiting.originalHash {
				_, err = t.launchBidAnalysis(finalCtx, scope.tenantID, userID, scope.projectID, waiting.request)
			}
		}
		status, message := "success", ""
		if err != nil {
			status, message = "error", err.Error()
			t.setPendingBidAnalysis(scope, nil)
		}
		task["status"], task["progress"], task["finished_at"] = status, 100, time.Now().UTC()
		if message != "" {
			task["error"] = message
		}
		if saveErr := t.planSvc.SaveBidSectionUpdate(finalCtx, scope.tenantID, scope.projectID, service.BidSectionUpdate{
			OriginalHash: originalHash, Status: status, Error: message, Task: task,
		}); saveErr != nil && !errors.Is(saveErr, service.ErrTenderSourceChanged) {
			t.logger.Error("保存标段任务状态失败", "error", saveErr)
		}
		t.MarkDone(taskID, status)
		release()
		t.publishBidSectionState(finalCtx, scope, userID, task)
	}(map[string]any{
		"task_id": taskID, "type": bidSectionTaskType, "started_at": task["started_at"],
	})
	return taskID, nil
}

func (t *Task) prepareBidSections(ctx context.Context, scope bidScopeKey, userID string, state *service.PlanState, mode string, pending *pendingBidAnalysis) (string, error) {
	markdown, err := t.planSvc.ReadTenderOriginalMarkdown(ctx, scope.tenantID, scope.projectID)
	if err != nil {
		return "", err
	}
	if storage.HashBytes([]byte(markdown)) != state.TenderFile.OriginalContentHash {
		return "", service.ErrTenderSourceChanged
	}
	configuredProvider, model, providerErr := t.settings.Provider(ctx, scope.tenantID)
	if pending != nil && pending.request.Provider != nil {
		provider := pending.request.Provider
		configuredProvider = agent.Provider{BaseURL: provider.BaseURL, APIKey: provider.APIKey, Model: provider.Model}
		model, providerErr = agent.ModelConfig{ContextLengthLimit: 128000}, nil
	}
	text := func(ctx context.Context, system, prompt string) (string, error) {
		if providerErr != nil {
			return "", providerErr
		}
		if t.textAgent == nil {
			return "", errors.New("文本模型服务未就绪")
		}
		result, err := t.textAgent.RunTextTask(ctx, agent.TextTaskSpec{
			TenantID: scope.tenantID, ProjectID: scope.projectID, Provider: configuredProvider, Model: model, System: system, Prompt: prompt, MaxTokens: 4096,
		})
		if err != nil {
			return "", err
		}
		return result.Text, nil
	}
	if mode == "" {
		var probability bidsection.ProbabilityFunc
		if jev, err := t.settings.JevProvider(ctx, scope.tenantID); err == nil && jev.APIKey != "" {
			probability = func(ctx context.Context, state, instructions string) (float64, error) {
				return settings.RequestJevNoul(ctx, jev, state, instructions)
			}
		}
		mode, err = bidsection.DetectMode(ctx, markdown, model.ContextLengthLimit, probability, text)
		if err != nil {
			return "", err
		}
	}
	var sections []bidsection.Section
	if mode == bidsection.ModeMultiple {
		sections, err = bidsection.Extract(ctx, markdown, model.ContextLengthLimit, text)
		if err != nil {
			return "", err
		}
	}
	if state.SelectedSectionID != "" {
		if err := t.planSvc.SaveTenderWorkingMarkdown(ctx, scope.tenantID, scope.projectID, userID,
			state.TenderFile.OriginalContentHash, "", "", markdown); err != nil {
			return "", err
		}
	}
	err = t.planSvc.SaveBidSectionUpdate(ctx, scope.tenantID, scope.projectID, service.BidSectionUpdate{
		OriginalHash: state.TenderFile.OriginalContentHash, Mode: mode, Automatic: state.BidSectionAutoEnabled && pending != nil,
		ReplaceList: true, Sections: sections, Status: "running",
	})
	return mode, err
}

func (t *Task) publishBidSectionState(ctx context.Context, scope bidScopeKey, userID string, task map[string]any) {
	state, err := t.planSvc.LoadState(ctx, scope.tenantID, scope.projectID)
	if err == nil {
		t.publishTask(scope.tenantID, userID, scope.projectID, map[string]any{"task": task, "technicalPlanPatch": state})
	}
}
