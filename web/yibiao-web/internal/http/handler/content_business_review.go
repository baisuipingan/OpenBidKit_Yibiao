package handler

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func (h *Content) SetBusinessWord(client *openxml.Client) {
	h.businessWord = client
}

func shouldReviewBusinessContent(state *service.PlanState, req generateRequest) bool {
	if !state.BidTemplateExists || len(req.NodeIDs) != 0 {
		return false
	}
	fill, _ := state.ContentGenerationRuntime["business_fill"].(map[string]any)
	return req.Force || fill["phase"] != "completed"
}

func (h *Content) startBusinessOnly(c echo.Context, tenantID, projectID, userID, baseID string, wantReview bool,
	ruleInput *service.RulePageInput, ruleErr error, provider agent.Provider, model agent.ModelConfig,
) error {
	ctx := c.Request().Context()
	id := uuid.NewString()
	status := "completed"
	if wantReview {
		status = "filling"
	}
	review := service.BusinessContentReview{TaskID: id, BaseID: baseID, Only: true, Status: status, OwnerID: userID}
	if err := h.planSvc.PersistContentGenerationStart(ctx, tenantID, projectID, id, nil, review); err != nil {
		return httpx.Internal(err)
	}
	if err := h.planSvc.UpdateStep(ctx, tenantID, projectID, "content-edit"); err != nil {
		c.Logger().Warnf("更新步骤失败: %v", err)
	}
	h.trackBusinessContent(tenantID, projectID, id)
	h.startContentRule(ctx, tenantID, projectID, userID, id, ruleInput, ruleErr, provider, model)
	if wantReview {
		h.startBusinessAutoFill(tenantID, projectID, userID, id, provider, model)
	}
	if state, err := h.planSvc.LoadState(ctx, tenantID, projectID); err == nil {
		h.publishRulePageParentState(bidScopeKey{tenantID, projectID}, userID, state)
	}
	return httpx.OK(c, map[string]any{
		"taskId": id, "type": "content-generation", "status": "running", "sectionCount": 0,
	})
}

func (h *Content) trackBusinessContent(tenantID, projectID, taskID string) {
	h.mu.Lock()
	h.tasks[taskID] = &contentTaskState{
		TaskID: taskID, Status: "running", StartedAt: time.Now(), TenantID: tenantID, ProjectID: projectID,
	}
	h.mu.Unlock()
	if h.activeTracker != nil {
		h.activeTracker.TrackContent(taskID, tenantID, projectID)
	}
}

func (h *Content) publishBusinessContentState(ctx context.Context, tenantID, projectID, userID string) {
	if state, err := h.planSvc.LoadState(ctx, tenantID, projectID); err == nil {
		h.publishContentPlanState(tenantID, projectID, userID, state)
	}
}

func (h *Content) publishContentPlanState(tenantID, projectID, userID string, state *service.PlanState) {
	h.publishContentTask(tenantID, userID, projectID, map[string]any{
		"projectId": projectID,
		"task":      state.ContentGenerationTask,
		"technicalPlanPatch": map[string]any{
			"contentGenerationTask": state.ContentGenerationTask, "contentGenerationSections": state.ContentGenerationSections,
			"contentGenerationRuntime": state.ContentGenerationRuntime, "outlineData": state.OutlineData,
		},
	})
}

func (h *Content) pauseBusinessReview(c echo.Context, tenantID, projectID, userID, taskID string) error {
	ctx := c.Request().Context()
	if err := h.planSvc.SetBusinessContentReviewStatus(ctx, tenantID, projectID, taskID, "reviewing", "paused"); err != nil {
		return httpx.Fail(c, "PAUSE_FAILED", err.Error())
	}
	if err := h.pauseContentRule(ctx, tenantID, projectID, taskID); err != nil {
		h.logger.Warn("暂停规则和页码编制失败", "task_id", taskID, "error", err)
	}
	h.finishBusinessContent(taskID, "paused")
	state, err := h.planSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return httpx.Internal(err)
	}
	h.publishContentPlanState(tenantID, projectID, userID, state)
	return httpx.OK(c, state.ContentGenerationTask)
}

func (h *Content) resumeBusinessReview(c echo.Context, tenantID, projectID, userID, taskID string, rule *rulePageResumption) error {
	ctx := c.Request().Context()
	if err := h.planSvc.SetBusinessContentReviewStatus(ctx, tenantID, projectID, taskID, "paused", "reviewing"); err != nil {
		return httpx.Fail(c, "RESUME_FAILED", err.Error())
	}
	h.trackBusinessContent(tenantID, projectID, taskID)
	if err := h.resumeRule(ctx, tenantID, projectID, userID, rule); err != nil {
		if rollbackErr := h.planSvc.SetBusinessContentReviewStatus(ctx, tenantID, projectID, taskID, "reviewing", "paused"); rollbackErr != nil {
			h.logger.Warn("恢复商务确认状态失败", "task_id", taskID, "error", rollbackErr)
		}
		h.finishBusinessContent(taskID, "paused")
		return httpx.Fail(c, "RESUME_FAILED", err.Error())
	}
	h.publishBusinessContentState(ctx, tenantID, projectID, userID)
	return httpx.OK(c, map[string]any{"taskId": taskID, "status": "running", "resumed": true})
}

func (h *Content) finishBusinessContent(taskID, status string) {
	h.MarkDone(taskID, status)
	if h.activeTracker != nil {
		h.activeTracker.MarkDone(taskID, status)
	}
}

func (h *Content) ConfirmBusinessContentReview(c echo.Context) error {
	tenantID, userID := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}
	var req struct {
		TaskID string                        `json:"taskId"`
		Values []service.BusinessReviewValue `json:"values"`
	}
	if err := c.Bind(&req); err != nil || req.TaskID == "" || req.Values == nil {
		return httpx.BadRequest("缺少商务模版确认结果")
	}
	if h.businessWord == nil {
		return httpx.Fail(c, "NOT_AVAILABLE", "商务模版回填助手尚未部署")
	}
	ctx := c.Request().Context()
	state, err := h.planSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return httpx.Internal(err)
	}
	review := state.BusinessContentReview
	if review == nil || review.TaskID != req.TaskID {
		return httpx.Conflict("TASK_REPLACED", service.ErrBusinessReviewChanged.Error())
	}
	if review.Status == "completed" {
		return httpx.OK(c, map[string]any{"success": true})
	}
	if state.ContentGenerationTask["status"] != "running" || review.Status != "reviewing" {
		return httpx.Conflict("TASK_NOT_REVIEWING", "当前商务模版任务没有等待确认")
	}
	if _, err := h.planSvc.SuppressBusinessReviewAutoConfirmation(ctx, tenantID, projectID, req.TaskID); err != nil {
		return httpx.Internal(err)
	}
	if err := h.confirmBusinessContent(ctx, tenantID, projectID, userID, review, req.Values); err != nil {
		if errors.Is(err, service.ErrBusinessReviewChanged) {
			state, loadErr := h.planSvc.LoadState(ctx, tenantID, projectID)
			if loadErr == nil && state.BusinessContentReview != nil && state.BusinessContentReview.TaskID == req.TaskID && state.BusinessContentReview.Status == "completed" {
				return httpx.OK(c, map[string]any{"success": true})
			}
			return httpx.Conflict("TASK_REPLACED", err.Error())
		}
		h.publishBusinessContentState(ctx, tenantID, projectID, userID)
		return httpx.Fail(c, "BUSINESS_FILL_FAILED", err.Error())
	}
	return httpx.OK(c, map[string]any{"success": true})
}

func (h *Content) confirmBusinessContent(ctx context.Context, tenantID, projectID, userID string, review *service.BusinessContentReview, values []service.BusinessReviewValue) error {
	if err := h.planSvc.ConfirmBusinessTemplateReview(ctx, h.businessWord, tenantID, projectID, userID, *review, values); err != nil {
		return err
	}
	state, err := h.planSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return err
	}
	if status, _ := state.ContentGenerationTask["status"].(string); state.ContentGenerationTask["task_id"] == review.TaskID && status != "running" {
		h.finishBusinessContent(review.TaskID, status)
	}
	h.publishContentPlanState(tenantID, projectID, userID, state)
	return nil
}

func (h *Content) SuppressBusinessContentAutoConfirmation(c echo.Context) error {
	tenantID, userID := identity(c)
	projectID, err := projectID(c)
	if err != nil {
		return err
	}
	var req struct {
		TaskID string `json:"taskId"`
	}
	if err := c.Bind(&req); err != nil || uuid.Validate(req.TaskID) != nil {
		return httpx.BadRequest("缺少商务模版确认任务")
	}
	ctx := c.Request().Context()
	changed, err := h.planSvc.SuppressBusinessReviewAutoConfirmation(ctx, tenantID, projectID, req.TaskID)
	if err != nil {
		return httpx.Internal(err)
	}
	if changed {
		h.publishBusinessContentState(ctx, tenantID, projectID, userID)
	}
	return httpx.OK(c, map[string]any{"success": true})
}
