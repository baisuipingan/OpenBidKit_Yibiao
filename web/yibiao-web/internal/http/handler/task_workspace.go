package handler

import (
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
)

// Resolve the recorded workspace of a task in the authenticated project.
func resolveTaskWorkspace(c echo.Context, lister TaskRunLister, tenantID, projectID, kind, taskID, workspaceHint string) (string, error) {
	if taskID == "" && workspaceHint == "" {
		return "", httpx.BadRequest("缺少任务标识")
	}
	if lister == nil {
		return "", httpx.NotFound("找不到该任务的工作区")
	}
	runs, err := lister.ListByProject(c.Request().Context(), tenantID, projectID, 200)
	if err != nil {
		return "", httpx.Internal(err)
	}
	for _, run := range runs {
		if run.Kind != kind || run.WorkspaceDir == "" {
			continue
		}
		if taskID != "" && run.TaskID != taskID {
			continue
		}
		if workspaceHint == "" || run.WorkspaceDir == workspaceHint {
			return run.WorkspaceDir, nil
		}
	}
	return "", httpx.NotFound("找不到该任务的工作区")
}
