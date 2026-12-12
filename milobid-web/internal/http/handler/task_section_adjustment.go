package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/agent/globalfacts"
	"milobid-web/internal/service/storage"
)

func (t *Task) StartSectionAdjustment(c echo.Context) error {
	var request struct {
		SectionID   string          `json:"sectionId"`
		Fix         *consistencyFix `json:"consistencyFix"`
		Requirement string          `json:"requirement"`
	}
	if err := c.Bind(&request); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if !request.Fix.valid() {
		return httpx.BadRequest("修复信息不完整")
	}
	return t.launchSectionAdjustment(c, request.SectionID, request.Requirement, request.Fix)
}

// LaunchSectionAdjustment 校验并启动单节 AI 修订任务，供直接调参和 AI 模拟评标「一键采纳改稿」共用。
func (t *Task) LaunchSectionAdjustment(c echo.Context, sectionID, requirement string) error {
	return t.launchSectionAdjustment(c, sectionID, requirement, nil)
}

func (t *Task) launchSectionAdjustment(c echo.Context, sectionID, requirement string, fix *consistencyFix) error {
	if t.textAgent == nil {
		return httpx.Fail(c, "NOT_CONFIGURED", "小节调整助手尚未就绪")
	}
	tenantID, owner := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	requirement = strings.TrimSpace(requirement)
	sectionID = strings.TrimSpace(sectionID)
	if requirement == "" || utf8.RuneCountInString(requirement) > 8000 {
		return httpx.BadRequest("请输入 1 到 8000 字的调整要求")
	}
	if sectionID == "" {
		return httpx.BadRequest("请选择已有正文的 AI 生成小节")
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
	if fix != nil && (!state.SameLot() || state.DocumentID != c.Request().Header.Get("X-Document-Id")) {
		return httpx.BadRequest("当前标段或方案已变化，请刷新后核对")
	}
	switch state.ContentGenerationTask["status"] {
	case "running", "paused", "pausing":
		return httpx.Conflict("TASK_RUNNING", "请先完成或重置当前正文任务")
	}
	section, err := t.tpSvc.SectionAdjustmentInput(ctx, tenantID, pid, sectionID, state)
	if errors.Is(err, service.ErrSectionAdjustmentUnavailable) {
		return httpx.Fail(c, "MISSING_SECTION_BODY", err.Error())
	}
	if err != nil {
		return httpx.Internal(err)
	}
	provider, model, err := t.settings.ProviderForProject(ctx, tenantID, pid)
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}
	tenderPath, cleanup, err := requestTenderMarkdown(c, t.planSvc, tenantID, pid)
	if err != nil {
		return err
	}
	defer cleanup()

	facts, err := json.MarshalIndent(map[string]any{"groups": state.GlobalFacts}, "", "  ")
	if err != nil {
		return httpx.Internal(err)
	}
	files := service.BuildGlobalFactsPrepareContent(state)
	files[content.SectionAdjustmentInputFile] = []byte(section.Content)
	files[globalfacts.AdjustmentRequirementFile] = []byte(requirement)
	files["section-context.md"] = []byte(fmt.Sprintf("# %s\n\n%s\n\n全局事实见 global-facts.current.json。", section.Title, section.Description))
	files[globalfacts.CurrentFactsFile] = facts
	figureKinds, figureLimit, checkHTMLLayout := t.prepareAdjustmentFigures(files, state.ContentGenerationOptions)
	projectScope := storage.Scope{TenantID: tenantID, ProjectID: pid}
	// Validation and completion must wait for the start snapshot to be durable.
	persisted := make(chan struct{})
	var taskID string
	var mu sync.Mutex
	var candidate *service.SectionAdjustmentCandidate
	var validationErr error
	tools := []string{"read", "write", "edit", "grep"}
	handle, err := t.textAgent.StartTask(ctx, agent.TaskSpec{
		TenantID: tenantID, ProjectID: pid, OwnerID: owner,
		Type: content.SectionAdjustmentTaskType, Provider: provider, Model: model, Timeout: 30 * time.Minute,
		WorkspaceInstructions: "仅使用当前工作区材料修改指定小节，保存完整的新正文。",
		ActiveTools:           tools, PrepareFiles: map[string]string{"tender.md": tenderPath}, PrepareContent: files,
		Stages: []agent.Stage{{
			ID: content.SectionAdjustmentTaskType, Prompt: content.SectionAdjustmentPrompt,
			OutputFile: content.SectionAdjustmentOutputFile, Tools: tools, MaxRetries: 1,
		}},
		StageValidators: map[string]agent.StageValidator{
			content.SectionAdjustmentTaskType: func(runCtx context.Context, workspace string) error {
				select {
				case <-persisted:
				case <-runCtx.Done():
					return runCtx.Err()
				}
				if taskID == "" {
					return errors.New("小节调整任务启动失败")
				}
				mu.Lock()
				defer mu.Unlock()
				root, err := os.OpenRoot(workspace)
				if err != nil {
					validationErr = err
					return err
				}
				defer root.Close()
				candidate, validationErr = service.PrepareSectionAdjustment(runCtx, root, section.Content, t.documentAdjustmentImages,
					projectScope, taskID, figureKinds, figureLimit, checkHTMLLayout)
				return validationErr
			},
		},
		FinishAfterCommit: true,
		OnComplete: func(runCtx context.Context, _, id string, succeeded bool) error {
			<-persisted
			if taskID == "" {
				return errors.New("小节调整任务启动失败")
			}
			defer release()
			mu.Lock()
			defer mu.Unlock()
			err := validationErr
			if err == nil && (!succeeded || candidate == nil) {
				err = errors.New("小节调整未完成，请检查文本模型设置后重试")
			}
			return t.finishSectionAdjustment(runCtx, scope, owner, id, requirement, section, candidate, err, fix)
		},
	}, nil)
	if err != nil {
		return httpx.Fail(c, "TASK_FAILED", err.Error())
	}
	t.track(handle.TaskID, content.SectionAdjustmentTaskType, scope)
	task := sectionAdjustmentTask(handle.TaskID, section.ID, "running", requirement, "正在调整小节正文")
	if fix != nil {
		task["consistencyFix"] = fix
		task["message"] = "正在核对并修订：" + fix.Subjects[0]
	}
	if err := t.tpSvc.SaveSectionAdjustmentTask(ctx, tenantID, pid, "", task); err != nil {
		close(persisted)
		handle.Cancel()
		t.MarkDone(handle.TaskID, "error")
		return httpx.Fail(c, "TASK_FAILED", err.Error())
	}
	t.publishTask(tenantID, owner, pid, map[string]any{
		"task": task, "technicalPlanPatch": map[string]any{"sectionAdjustmentTask": task, "documentId": state.DocumentID},
	})
	started = true
	taskID = handle.TaskID
	close(persisted)
	return httpx.OK(c, map[string]any{"success": true, "status": "running", "taskId": handle.TaskID, "task": task})
}

func sectionAdjustmentTask(id, sectionID, status, requirement, message string) map[string]any {
	task := adjustmentTask(id, status, requirement, message)
	task["type"] = content.SectionAdjustmentTaskType
	task["section_id"] = sectionID
	return task
}

func (t *Task) finishSectionAdjustment(ctx context.Context, scope bidScopeKey, owner, id, requirement string, section service.SectionAdjustmentInput, candidate *service.SectionAdjustmentCandidate, err error, fix *consistencyFix) error {
	task := sectionAdjustmentTask(id, section.ID, "success", requirement, "小节正文已调整")
	if err == nil {
		if fix != nil {
			task["consistencyFix"] = fix
		}
		err = t.tpSvc.ApplySectionAdjustment(ctx, scope.tenantID, scope.projectID, owner, id, section, candidate, task)
	}
	if err != nil {
		task = sectionAdjustmentTask(id, section.ID, "error", requirement, err.Error())
		if fix != nil {
			task["consistencyFix"] = fix
		}
		if saveErr := t.tpSvc.SaveSectionAdjustmentTask(ctx, scope.tenantID, scope.projectID, id, task); saveErr != nil {
			t.logger.Error("保存小节调整失败状态失败", "error", saveErr)
		}
	}
	t.MarkDone(id, task["status"].(string))
	patch := map[string]any{"sectionAdjustmentTask": task}
	if state, loadErr := t.tpSvc.LoadState(ctx, scope.tenantID, scope.projectID); loadErr == nil {
		patch["resolvedConsistencyIssues"] = state.ResolvedConsistencyIssues
		patch["documentId"] = state.DocumentID
		patch["outlineData"] = state.OutlineData
		patch["contentGenerationTask"] = state.ContentGenerationTask
		patch["contentGenerationSections"] = state.ContentGenerationSections
		patch["contentGenerationPlans"] = state.ContentGenerationPlans
		patch["contentGenerationRuntime"] = state.ContentGenerationRuntime
	}
	t.publishTask(scope.tenantID, owner, scope.projectID, map[string]any{"task": task, "technicalPlanPatch": patch})
	return err
}
