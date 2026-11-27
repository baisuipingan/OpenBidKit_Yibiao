package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/store"
)

func (h *Agent) monitorProject(ctx context.Context, tenantID, projectID string) (store.Project, error) {
	tenant, err := uuid.Parse(tenantID)
	if err != nil {
		return store.Project{}, httpx.Unauthorized("登录身份无效")
	}
	project, err := uuid.Parse(projectID)
	if err != nil {
		return store.Project{}, httpx.BadRequest("项目标识非法")
	}

	developerMode, err := h.settings.DeveloperMode(ctx, tenantID)
	if err != nil {
		return store.Project{}, httpx.Internal(err)
	}
	if !developerMode {
		return store.Project{}, httpx.Forbidden("请先在设置中开启开发者模式")
	}

	row, err := h.projects.GetProject(ctx, store.GetProjectParams{ID: project, TenantID: tenant})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, httpx.NotFound("项目不存在或无法访问")
	}
	if err != nil {
		return store.Project{}, httpx.Internal(err)
	}
	return row, nil
}

func (h *Agent) Monitor(c echo.Context) error {
	tenantID, userID := identity(c)
	ownerID, err := uuid.Parse(userID)
	if err != nil {
		return httpx.Unauthorized("登录身份无效")
	}
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	project, err := h.monitorProject(ctx, tenantID, pid)
	if err != nil {
		return err
	}
	pid = project.ID.String()
	phase, message, sessions := h.runtimeStatus(ctx, tenantID, userID, pid)

	type activeSession struct {
		TaskID    string    `json:"taskId"`
		Kind      string    `json:"kind"`
		StartedAt time.Time `json:"startedAt"`
	}
	active := make([]activeSession, 0, len(sessions))
	for _, session := range sessions {
		active = append(active, activeSession{session.TaskID, session.Type, session.StartedAt})
	}
	recent, err := h.taskRuns.ListMonitorHistory(ctx, project.TenantID, project.ID, ownerID)
	if err != nil {
		return httpx.Internal(err)
	}
	timeline := h.svc.MonitorTimeline(agent.EventScope{
		TenantID: project.TenantID.String(), UserID: ownerID.String(), ProjectID: pid,
	})

	c.Response().Header().Set("Cache-Control", "no-store")
	return httpx.OK(c, map[string]any{
		"projectName":    project.Name,
		"phase":          phase,
		"message":        message,
		"checkedAt":      time.Now().UTC(),
		"activeSessions": active,
		"recentTasks":    recent,
		"timeline":       timeline,
	})
}

func (h *Agent) MonitorTask(c echo.Context) error {
	tenantID, userID := identity(c)
	ownerID, err := uuid.Parse(userID)
	if err != nil {
		return httpx.Unauthorized("登录身份无效")
	}
	var req struct {
		ProjectID string `json:"projectId"`
		TaskID    string `json:"taskId"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	pid, _ := c.Get(middleware.CtxProject).(string)
	if pid == "" {
		pid = req.ProjectID
	}
	ctx := c.Request().Context()
	project, err := h.monitorProject(ctx, tenantID, pid)
	if err != nil {
		return err
	}
	taskID, err := uuid.Parse(req.TaskID)
	if err != nil {
		return httpx.BadRequest("任务标识非法")
	}

	task, err := h.taskRuns.GetMonitorTask(ctx, project.TenantID, project.ID, ownerID, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound("任务不存在或无法访问")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	outputs, hasMore, err := h.assets.ListAgentOutputs(ctx, project.TenantID, project.ID, ownerID, taskID)
	if err != nil {
		return httpx.Internal(err)
	}
	scope := agent.EventScope{TenantID: project.TenantID.String(), ProjectID: project.ID.String(), UserID: ownerID.String()}
	timeline := h.svc.MonitorTaskTimeline(scope, taskID.String())
	session, active := h.svc.LookupTask(taskID.String())
	active = active && session.TenantID == scope.TenantID && session.ProjectID == scope.ProjectID && session.UserID == scope.UserID

	c.Response().Header().Set("Cache-Control", "no-store")
	return httpx.OK(c, map[string]any{
		"task": task, "active": active, "timeline": timeline, "outputs": outputs, "hasMoreOutputs": hasMore,
	})
}

func (h *Agent) DownloadMonitorTaskOutput(c echo.Context) error {
	tenantID, userID := identity(c)
	ownerID, err := uuid.Parse(userID)
	if err != nil {
		return httpx.Unauthorized("登录身份无效")
	}
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	project, err := h.monitorProject(c.Request().Context(), tenantID, pid)
	if err != nil {
		return err
	}
	taskID, err := uuid.Parse(c.Param("taskId"))
	if err != nil {
		return httpx.BadRequest("任务标识非法")
	}
	assetID, err := uuid.Parse(c.Param("assetId"))
	if err != nil {
		return httpx.BadRequest("产物标识非法")
	}
	if _, err := h.taskRuns.GetMonitorTask(c.Request().Context(), project.TenantID, project.ID, ownerID, taskID); errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound("任务不存在或无法访问")
	} else if err != nil {
		return httpx.Internal(err)
	}

	content, asset, err := h.assets.GetAgentTaskOutput(c.Request().Context(), project.TenantID, project.ID, ownerID, taskID, assetID)
	if errors.Is(err, artifact.ErrAssetNotFound) {
		return httpx.NotFound("任务产物不存在或无法访问")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	defer content.Close()

	filename := asset.Name
	if index := strings.LastIndexAny(filename, "/\\"); index >= 0 {
		filename = filename[index+1:]
	}
	if filename == "" {
		filename = "agent-output"
	}
	response := c.Response()
	response.Header().Set(echo.HeaderCacheControl, "no-store")
	response.Header().Set(echo.HeaderContentType, asset.MimeType)
	response.Header().Set(echo.HeaderContentLength, strconv.FormatInt(asset.SizeBytes, 10))
	response.Header().Set(echo.HeaderContentDisposition,
		fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, asciiFallback(filename), urlEscape(filename)))
	response.WriteHeader(http.StatusOK)
	_, err = io.Copy(response, content)
	return err
}
