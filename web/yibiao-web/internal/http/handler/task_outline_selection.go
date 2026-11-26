package handler

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent/outline"
)

func (t *Task) waitForOutlineSelection(ctx context.Context, tenantID, projectID, ownerID, taskID string, initial outline.Selection, recovery *service.OutlineRecoveryPlan) (outline.Selection, error) {
	entry, err := t.tpSvc.LoadOutlineSelection(ctx, tenantID, projectID, taskID)
	if errors.Is(err, service.ErrOutlineSelectionChanged) {
		if err := t.tpSvc.StartOutlineSelection(ctx, tenantID, projectID, taskID, initial, recovery); err != nil {
			return outline.Selection{}, err
		}
		entry = service.WaitingOutlineSelection{Selection: initial}
		t.publishOutlineSelection(ctx, tenantID, projectID, ownerID)
	} else if err != nil {
		return outline.Selection{}, err
	}

	// Reuse the exact submission checks for defaults. Ambiguous candidates remain manual.
	defaults, defaultErr := initial.Confirm(outline.ConfirmationRequest{SelectedIDs: initial.SelectedIDs})
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		if entry.Selection.Confirmed {
			return entry.Selection, nil
		}
		enabled := false
		if defaultErr == nil && !entry.Suppressed {
			enabled, err = t.settings.AgentAutoAnswer(ctx, tenantID)
			if err != nil {
				return outline.Selection{}, err
			}
		}
		deadline := entry.Selection.AutoAnswerAt
		if enabled != (deadline != nil) && !entry.Suppressed {
			changed, err := t.tpSvc.ChangeOutlineSelectionDeadline(ctx, tenantID, projectID, taskID, enabled)
			if err != nil {
				return outline.Selection{}, err
			}
			if changed {
				t.publishOutlineSelection(ctx, tenantID, projectID, ownerID)
			}
		} else if enabled && deadline != nil && !time.Now().Before(*deadline) {
			err := t.tpSvc.CommitOutlineSelection(ctx, tenantID, projectID, taskID, defaults, deadline)
			if err == nil {
				t.publishOutlineSelection(ctx, tenantID, projectID, ownerID)
				return defaults, nil
			}
			if !errors.Is(err, service.ErrOutlineSelectionChanged) {
				return outline.Selection{}, err
			}
		}

		select {
		case <-ctx.Done():
			return outline.Selection{}, ctx.Err()
		case <-tick.C:
		}
		entry, err = t.tpSvc.LoadOutlineSelection(ctx, tenantID, projectID, taskID)
		if err != nil {
			return outline.Selection{}, err
		}
	}
}

func (t *Task) publishOutlineSelection(ctx context.Context, tenantID, projectID, ownerID string) {
	latest, err := t.tpSvc.LoadOutlineRuntime(ctx, tenantID, projectID)
	if err != nil {
		return
	}
	task := latest["outlineGenerationTask"]
	t.publishTask(tenantID, ownerID, projectID, map[string]any{
		"projectId": projectID, "task": task,
		"technicalPlanPatch": map[string]any{"outlineGenerationTask": task},
	})
}

func (t *Task) ConfirmInitialOutline(c echo.Context) error {
	tenantID, ownerID := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	var request outline.ConfirmationRequest
	if err := c.Bind(&request); err != nil || uuid.Validate(request.TaskID) != nil {
		return httpx.BadRequest("缺少一级目录确认结果")
	}
	ctx := c.Request().Context()
	if t.outlineRecoveryDone != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.outlineRecoveryDone:
		}
	}
	entry, err := t.tpSvc.LoadOutlineSelection(ctx, tenantID, pid, request.TaskID)
	if errors.Is(err, service.ErrOutlineSelectionChanged) {
		return httpx.Conflict("TASK_NOT_REVIEWING", err.Error())
	}
	if err != nil {
		return err
	}
	if !t.HasRunning(request.TaskID) {
		return httpx.Conflict("TASK_NOT_REVIEWING", "目录任务尚未恢复，请刷新后重试")
	}
	if entry.Selection.Confirmed {
		return httpx.OK(c, map[string]bool{"success": true})
	}
	selected, err := entry.Selection.Confirm(request)
	if err != nil {
		return httpx.BadRequest(err.Error())
	}
	if err := t.tpSvc.CommitOutlineSelection(ctx, tenantID, pid, request.TaskID, selected, nil); err != nil {
		if errors.Is(err, service.ErrOutlineSelectionChanged) {
			return httpx.Conflict("TASK_NOT_REVIEWING", err.Error())
		}
		return err
	}
	t.publishOutlineSelection(ctx, tenantID, pid, ownerID)
	return httpx.OK(c, map[string]bool{"success": true})
}

func (t *Task) SuppressInitialOutlineAutoConfirmation(c echo.Context) error {
	tenantID, ownerID := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	var request struct {
		TaskID string `json:"taskId"`
	}
	if err := c.Bind(&request); err != nil || uuid.Validate(request.TaskID) != nil {
		return httpx.BadRequest("缺少一级目录确认任务")
	}
	ctx := c.Request().Context()
	changed, err := t.tpSvc.SuppressOutlineSelection(ctx, tenantID, pid, request.TaskID)
	if err != nil {
		return err
	}
	if changed {
		t.publishOutlineSelection(ctx, tenantID, pid, ownerID)
	}
	return httpx.OK(c, map[string]bool{"success": true})
}

func (t *Task) publishOutlineWordAdjustment(ctx context.Context, tenantID, projectID, ownerID, taskID string, status outline.WordAdjustmentStatus) error {
	task, err := t.tpSvc.PersistOutlineWordAdjustment(ctx, tenantID, projectID, taskID, status)
	if err != nil {
		return err
	}
	if task != nil && status.Phase != "done" {
		t.publishTask(tenantID, ownerID, projectID, map[string]any{
			"projectId": projectID, "task": task,
			"technicalPlanPatch": map[string]any{"outlineGenerationTask": task},
		})
	}
	return nil
}
