package handler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/agent/globalfacts"
)

func (t *Task) StartGlobalFactsAdjustment(c echo.Context) error {
	if t.textAgent == nil {
		return httpx.Fail(c, "NOT_CONFIGURED", "全局事实调整助手尚未就绪")
	}
	tenantID, userID := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	var request struct {
		Requirement              string `json:"requirement"`
		ConfirmInvalidateContent bool   `json:"confirmInvalidateContent"`
	}
	if err := c.Bind(&request); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	requirement := strings.TrimSpace(request.Requirement)
	if requirement == "" || utf8.RuneCountInString(requirement) > 8000 {
		return httpx.BadRequest("请输入 1 到 8000 字的调整要求")
	}
	scope := bidScopeKey{tenantID, pid}
	release, err := t.reserveBidScope(scope)
	if err != nil {
		return err
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()

	ctx := c.Request().Context()
	state, err := t.tpSvc.LoadState(ctx, tenantID, pid)
	if err != nil {
		return httpx.Internal(err)
	}
	if len(state.GlobalFacts) == 0 {
		return httpx.Fail(c, "MISSING_FACTS", "请先完成全局事实设定")
	}
	switch state.ContentGenerationTask["status"] {
	case "running", "paused", "pausing":
		return httpx.Conflict("TASK_RUNNING", "请先完成或重置当前正文任务")
	}
	if service.HasGeneratedTechnicalContent(state) && !request.ConfirmInvalidateContent {
		return httpx.Fail(c, "CONFIRM_CONTENT_INVALIDATION", "调整全局事实会清空已生成的正文，请确认后继续")
	}
	provider, model, err := t.settings.Provider(ctx, tenantID)
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}
	tenderPath, cleanup, err := requestTenderMarkdown(c, t.planSvc, tenantID, pid)
	if err != nil {
		return err
	}
	defer cleanup()

	source, err := json.MarshalIndent(map[string]any{"groups": state.GlobalFacts}, "", "  ")
	if err != nil {
		return httpx.Internal(err)
	}
	files := service.BuildGlobalFactsPrepareContent(state)
	files[globalfacts.CurrentFactsFile] = source
	files[globalfacts.AdjustmentRequirementFile] = []byte(requirement)

	// Fast model responses may finish before StartTask returns. Publish and
	// commit the running state before allowing the completion callback to write.
	persisted := make(chan bool, 1)
	tools := []string{"read", "write", "edit", "grep"}
	handle, err := t.textAgent.StartTask(ctx, agent.TaskSpec{
		TenantID:              tenantID,
		ProjectID:             pid,
		OwnerID:               userID,
		Type:                  globalfacts.AdjustmentTaskType,
		Provider:              provider,
		Model:                 model,
		Timeout:               30 * time.Minute,
		WorkspaceInstructions: globalfacts.BuildWorkspaceInstructions(),
		ActiveTools:           tools,
		PrepareFiles:          map[string]string{"tender.md": tenderPath},
		PrepareContent:        files,
		Stages: []agent.Stage{{
			ID: globalfacts.AdjustmentTaskType, Prompt: globalfacts.AdjustmentPrompt,
			OutputFile: globalfacts.AdjustmentFile, Tools: tools, MaxRetries: 1,
		}},
		OnComplete: func(runCtx context.Context, workspace, id string, succeeded bool) error {
			if !<-persisted {
				return errors.New("全局事实调整任务启动失败")
			}
			defer release()
			return t.finishGlobalFactsAdjustment(runCtx, scope, userID, id, workspace, requirement, state, succeeded)
		},
	}, nil)
	if err != nil {
		return httpx.Fail(c, "TASK_FAILED", err.Error())
	}
	t.Track(handle.TaskID, globalfacts.AdjustmentTaskType)
	task := adjustmentTask(handle.TaskID, "running", requirement, "全局事实调整进行中")
	if err := t.tpSvc.BeginGlobalFactsAdjustment(ctx, tenantID, pid, state.GlobalFacts, task); err != nil {
		persisted <- false
		handle.Cancel()
		t.MarkDone(handle.TaskID, "error")
		return httpx.Fail(c, "TASK_FAILED", err.Error())
	}
	t.publishTask(tenantID, userID, pid, map[string]any{
		"task": task, "technicalPlanPatch": map[string]any{"globalFactsAdjustmentTask": task},
	})
	started = true
	persisted <- true
	return httpx.OK(c, map[string]any{"success": true, "status": "running", "taskId": handle.TaskID, "task": task})
}

func adjustmentTask(taskID, status, requirement, message string) map[string]any {
	task := map[string]any{
		"task_id": taskID, "type": globalfacts.AdjustmentTaskType, "status": status,
		"message": message, "logs": []string{message},
		"stats": map[string]any{"adjustment": map[string]any{"requirement": requirement}},
	}
	if status == "running" {
		task["progress"], task["started_at"] = 10, time.Now().UTC()
	} else {
		task["progress"], task["finished_at"] = 100, time.Now().UTC()
	}
	if status == "error" {
		task["error"] = message
	}
	if status == "success" {
		task["stats"] = map[string]any{"adjustment": map[string]any{"requirement": requirement, "summary": message}}
	}
	return task
}

func (t *Task) finishGlobalFactsAdjustment(ctx context.Context, scope bidScopeKey, owner, id, workspace, requirement string, before *service.PlanState, succeeded bool) error {
	result, err := loadGlobalFactsAdjustment(workspace, succeeded)
	task := adjustmentTask(id, "success", requirement, result.Summary)
	if err == nil {
		err = t.tpSvc.CompleteGlobalFactsAdjustment(ctx, scope.tenantID, scope.projectID, id, before, result.Groups, task)
	}
	if err != nil {
		task = adjustmentTask(id, "error", requirement, err.Error())
		if saveErr := t.tpSvc.FailGlobalFactsAdjustment(ctx, scope.tenantID, scope.projectID, id, task); saveErr != nil {
			t.logger.Error("保存全局事实调整任务失败", "error", saveErr)
		}
	}
	t.MarkDone(id, task["status"].(string))
	patch := map[string]any{"globalFactsAdjustmentTask": task}
	if state, loadErr := t.tpSvc.LoadState(ctx, scope.tenantID, scope.projectID); loadErr == nil {
		patch["globalFacts"] = state.GlobalFacts
		patch["outlineData"] = state.OutlineData
		patch["contentGenerationTask"] = state.ContentGenerationTask
		patch["contentGenerationSections"] = state.ContentGenerationSections
		patch["contentGenerationPlans"] = state.ContentGenerationPlans
		patch["contentGenerationRuntime"] = state.ContentGenerationRuntime
	}
	t.publishTask(scope.tenantID, owner, scope.projectID, map[string]any{"task": task, "technicalPlanPatch": patch})
	return err
}

func loadGlobalFactsAdjustment(workspace string, succeeded bool) (globalfacts.AdjustmentResult, error) {
	if !succeeded {
		return globalfacts.AdjustmentResult{}, errors.New("全局事实调整未完成，请检查文本模型设置后重试")
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return globalfacts.AdjustmentResult{}, err
	}
	defer root.Close()
	return globalfacts.ReadAdjustment(root)
}
