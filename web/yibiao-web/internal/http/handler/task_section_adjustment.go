package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/agent/globalfacts"
)

func (t *Task) StartSectionAdjustment(c echo.Context) error {
	if t.textAgent == nil {
		return httpx.Fail(c, "NOT_CONFIGURED", "小节调整助手尚未就绪")
	}
	tenantID, owner := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	var request struct {
		SectionID   string `json:"sectionId"`
		Requirement string `json:"requirement"`
	}
	if err := c.Bind(&request); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	requirement := strings.TrimSpace(request.Requirement)
	if requirement == "" || utf8.RuneCountInString(requirement) > 8000 {
		return httpx.BadRequest("请输入 1 到 8000 字的调整要求")
	}
	if strings.TrimSpace(request.SectionID) == "" {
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
	switch state.ContentGenerationTask["status"] {
	case "running", "paused", "pausing":
		return httpx.Conflict("TASK_RUNNING", "请先完成或重置当前正文任务")
	}
	section, err := t.tpSvc.SectionAdjustmentInput(ctx, tenantID, pid, strings.TrimSpace(request.SectionID), state)
	if errors.Is(err, service.ErrSectionAdjustmentUnavailable) {
		return httpx.Fail(c, "MISSING_SECTION_BODY", err.Error())
	}
	if err != nil {
		return httpx.Internal(err)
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

	facts, err := json.MarshalIndent(map[string]any{"groups": state.GlobalFacts}, "", "  ")
	if err != nil {
		return httpx.Internal(err)
	}
	files := service.BuildGlobalFactsPrepareContent(state)
	files[content.SectionAdjustmentInputFile] = []byte(section.Content)
	files[globalfacts.AdjustmentRequirementFile] = []byte(requirement)
	files["section-context.md"] = []byte(fmt.Sprintf("# %s\n\n%s\n\n全局事实见 global-facts.current.json。", section.Title, section.Description))
	files[globalfacts.CurrentFactsFile] = facts
	// The completion callback waits for the start snapshot to be durable.
	persisted := make(chan bool, 1)
	tools := []string{"read", "write", "edit", "grep"}
	var validators map[string]agent.StageValidator
	if content.SectionHasOriginalImages(section.Content) {
		validators = map[string]agent.StageValidator{
			content.SectionAdjustmentTaskType: func(ctx context.Context, workspace string) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				_, err := readAdjustedSection(workspace, section.Content, true)
				return err
			},
		}
	}
	handle, err := t.textAgent.StartTask(ctx, agent.TaskSpec{
		TenantID: tenantID, ProjectID: pid, OwnerID: owner,
		Type: content.SectionAdjustmentTaskType, Provider: provider, Model: model, Timeout: 30 * time.Minute,
		WorkspaceInstructions: "仅使用当前工作区材料修改指定小节，保存完整的新正文。",
		ActiveTools:           tools, PrepareFiles: map[string]string{"tender.md": tenderPath}, PrepareContent: files,
		Stages: []agent.Stage{{
			ID: content.SectionAdjustmentTaskType, Prompt: content.SectionAdjustmentPrompt,
			OutputFile: content.SectionAdjustmentOutputFile, Tools: tools, MaxRetries: 1,
		}},
		StageValidators: validators,
		OnComplete: func(runCtx context.Context, workspace, id string, succeeded bool) error {
			if !<-persisted {
				return errors.New("小节调整任务启动失败")
			}
			defer release()
			return t.finishSectionAdjustment(runCtx, scope, owner, id, workspace, requirement, section, succeeded)
		},
	}, nil)
	if err != nil {
		return httpx.Fail(c, "TASK_FAILED", err.Error())
	}
	t.Track(handle.TaskID, content.SectionAdjustmentTaskType)
	task := sectionAdjustmentTask(handle.TaskID, section.ID, "running", requirement, "正在调整小节正文")
	if err := t.tpSvc.SaveSectionAdjustmentTask(ctx, tenantID, pid, "", task); err != nil {
		persisted <- false
		handle.Cancel()
		t.MarkDone(handle.TaskID, "error")
		return httpx.Fail(c, "TASK_FAILED", err.Error())
	}
	t.publishTask(tenantID, owner, pid, map[string]any{
		"task": task, "technicalPlanPatch": map[string]any{"sectionAdjustmentTask": task},
	})
	started = true
	persisted <- true
	return httpx.OK(c, map[string]any{"success": true, "status": "running", "taskId": handle.TaskID, "task": task})
}

func sectionAdjustmentTask(id, sectionID, status, requirement, message string) map[string]any {
	task := adjustmentTask(id, status, requirement, message)
	task["type"] = content.SectionAdjustmentTaskType
	task["section_id"] = sectionID
	return task
}

func (t *Task) finishSectionAdjustment(ctx context.Context, scope bidScopeKey, owner, id, workspace, requirement string, section service.SectionAdjustmentInput, succeeded bool) error {
	body, err := readAdjustedSection(workspace, section.Content, succeeded)
	task := sectionAdjustmentTask(id, section.ID, "success", requirement, "小节正文已调整")
	if err == nil {
		err = t.tpSvc.ApplySectionAdjustment(ctx, scope.tenantID, scope.projectID, id, section, body, task)
	}
	if err != nil {
		task = sectionAdjustmentTask(id, section.ID, "error", requirement, err.Error())
		if saveErr := t.tpSvc.SaveSectionAdjustmentTask(ctx, scope.tenantID, scope.projectID, id, task); saveErr != nil {
			t.logger.Error("保存小节调整失败状态失败", "error", saveErr)
		}
	}
	t.MarkDone(id, task["status"].(string))
	patch := map[string]any{"sectionAdjustmentTask": task}
	if state, loadErr := t.tpSvc.LoadState(ctx, scope.tenantID, scope.projectID); loadErr == nil {
		patch["outlineData"] = state.OutlineData
		patch["contentGenerationTask"] = state.ContentGenerationTask
		patch["contentGenerationSections"] = state.ContentGenerationSections
		patch["contentGenerationPlans"] = state.ContentGenerationPlans
		patch["contentGenerationRuntime"] = state.ContentGenerationRuntime
	}
	t.publishTask(scope.tenantID, owner, scope.projectID, map[string]any{"task": task, "technicalPlanPatch": patch})
	return err
}

func readAdjustedSection(workspace, current string, succeeded bool) (content.NormalizedSectionBody, error) {
	if !succeeded {
		return content.NormalizedSectionBody{}, errors.New("小节调整未完成，请检查文本模型设置后重试")
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return content.NormalizedSectionBody{}, err
	}
	defer root.Close()
	return content.ReadSectionAdjustment(root, current)
}
