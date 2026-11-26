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
	"github.com/patrick/yibiao-web/internal/service/agent/outline"
)

func (t *Task) StartOutlineAdjustment(c echo.Context) error {
	if t.textAgent == nil {
		return httpx.Fail(c, "NOT_CONFIGURED", "目录调整助手尚未就绪")
	}
	tenantID, owner := identity(c)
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
	if state.OutlineData == nil || len(state.OutlineData.Outline) == 0 ||
		len(state.OutlineWordControlSnapshot) == 0 {
		return httpx.Fail(c, "MISSING_OUTLINE", "请先生成有有效字数控制配置的目录")
	}
	switch state.ContentGenerationTask["status"] {
	case "running", "paused", "pausing":
		return httpx.Conflict("TASK_RUNNING", "请先完成或重置当前正文任务")
	}
	if (service.HasGeneratedTechnicalContent(state) || state.BidTemplateExists) && !request.ConfirmInvalidateContent {
		return httpx.Fail(c, "CONFIRM_CONTENT_INVALIDATION", "调整目录会清空已生成的正文及商务模版，请确认后继续")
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

	existing := service.OutlineAdjustmentInput(state)
	source, err := json.MarshalIndent(map[string]any{"outline": existing}, "", "  ")
	if err != nil {
		return httpx.Internal(err)
	}
	files := service.BuildGlobalFactsPrepareContent(state)
	files[outline.CurrentOutlineFile] = source
	files[globalfacts.AdjustmentRequirementFile] = []byte(requirement)
	persisted := make(chan bool, 1)
	tools := []string{"read", "write", "edit", "grep"}
	handle, err := t.textAgent.StartTask(ctx, agent.TaskSpec{
		TenantID:              tenantID,
		ProjectID:             pid,
		OwnerID:               owner,
		Type:                  outline.AdjustmentTaskType,
		Provider:              provider,
		Model:                 model,
		Timeout:               30 * time.Minute,
		WorkspaceInstructions: "只读取本工作区材料，按用户要求修改目录并保存指定的完整 JSON 结果。",
		ActiveTools:           tools,
		PrepareFiles:          map[string]string{"tender.md": tenderPath},
		PrepareContent:        files,
		Stages: []agent.Stage{{
			ID: outline.AdjustmentTaskType, Prompt: outline.AdjustmentPrompt,
			OutputFile: outline.AdjustmentFile, Tools: tools, MaxRetries: 1,
		}},
		OnComplete: func(runCtx context.Context, workspace, id string, succeeded bool) error {
			if !<-persisted {
				return errors.New("目录调整任务启动失败")
			}
			defer release()
			return t.finishOutlineAdjustment(runCtx, scope, owner, id, workspace, requirement, state, existing, succeeded)
		},
	}, nil)
	if err != nil {
		return httpx.Fail(c, "TASK_FAILED", err.Error())
	}
	t.Track(handle.TaskID, outline.AdjustmentTaskType)
	task := outlineAdjustmentTask(handle.TaskID, "running", requirement, "目录调整进行中")
	if err := t.tpSvc.BeginOutlineAdjustment(ctx, tenantID, pid, task); err != nil {
		persisted <- false
		handle.Cancel()
		t.MarkDone(handle.TaskID, "error")
		return httpx.Fail(c, "TASK_FAILED", err.Error())
	}
	t.publishTask(tenantID, owner, pid, map[string]any{
		"task": task, "technicalPlanPatch": map[string]any{"outlineAdjustmentTask": task},
	})
	started = true
	persisted <- true
	return httpx.OK(c, map[string]any{"success": true, "status": "running", "taskId": handle.TaskID, "task": task})
}

func outlineAdjustmentTask(taskID, status, requirement, message string) map[string]any {
	task := adjustmentTask(taskID, status, requirement, message)
	task["type"] = outline.AdjustmentTaskType
	return task
}

func (t *Task) finishOutlineAdjustment(ctx context.Context, scope bidScopeKey, owner, id, workspace, requirement string, before *service.PlanState, existing []*outline.AdjustmentNode, succeeded bool) error {
	result, err := loadOutlineAdjustment(workspace, existing, succeeded)
	task := outlineAdjustmentTask(id, "success", requirement, result.Summary)
	if err == nil {
		err = t.tpSvc.CompleteOutlineAdjustment(ctx, scope.tenantID, scope.projectID, id, before, result.Outline, task)
	}
	if err != nil {
		task = outlineAdjustmentTask(id, "error", requirement, err.Error())
		if saveErr := t.tpSvc.FailOutlineAdjustment(ctx, scope.tenantID, scope.projectID, id, task); saveErr != nil {
			t.logger.Error("保存目录调整失败状态失败", "error", saveErr)
		}
	}
	t.MarkDone(id, task["status"].(string))
	patch := map[string]any{"outlineAdjustmentTask": task}
	if state, loadErr := t.tpSvc.LoadState(ctx, scope.tenantID, scope.projectID); loadErr == nil {
		patch["outlineData"] = state.OutlineData
		patch["globalFacts"] = state.GlobalFacts
		patch["contentGenerationTask"] = state.ContentGenerationTask
		patch["contentGenerationSections"] = state.ContentGenerationSections
		patch["contentGenerationPlans"] = state.ContentGenerationPlans
		patch["contentGenerationRuntime"] = state.ContentGenerationRuntime
		patch["bidTemplateExists"] = state.BidTemplateExists
		patch["bidTemplateChapterIds"] = state.BidTemplateChapterIDs
	}
	t.publishTask(scope.tenantID, owner, scope.projectID, map[string]any{"task": task, "technicalPlanPatch": patch})
	return err
}

func loadOutlineAdjustment(workspace string, existing []*outline.AdjustmentNode, succeeded bool) (outline.AdjustmentResult, error) {
	if !succeeded {
		return outline.AdjustmentResult{}, errors.New("目录调整未完成，请检查文本模型设置后重试")
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return outline.AdjustmentResult{}, err
	}
	defer root.Close()
	return outline.ReadAdjustment(root, existing)
}
