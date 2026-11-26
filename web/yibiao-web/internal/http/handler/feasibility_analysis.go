package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/feasibility"
	"github.com/patrick/yibiao-web/internal/store"
)

const feasibilityTaskTimeout = 20 * time.Minute

type feasibilityTask struct {
	ID        string                   `json:"task_id"`
	Type      string                   `json:"type"`
	Status    string                   `json:"status"`
	Progress  int                      `json:"progress"`
	Logs      []string                 `json:"logs"`
	StartedAt time.Time                `json:"started_at"`
	UpdatedAt time.Time                `json:"updated_at"`
	Error     string                   `json:"error,omitempty"`
	Stats     *feasibilityContentStats `json:"stats,omitempty"`
}

func (t *feasibilityTask) expire() {
	lastActivity := t.StartedAt
	if t.Type == "feasibility-content" && !t.UpdatedAt.IsZero() {
		lastActivity = t.UpdatedAt
	}
	if (t.Status == "running" || t.Status == "pausing") && time.Since(lastActivity) > feasibilityTaskTimeout {
		t.Status, t.Progress = "error", 100
		t.Error = "上次任务已中断，请重新启动"
	}
}

func (h *Feasibility) StartAnalysis(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	if h.agent == nil || h.settings == nil {
		return httpx.Fail(c, "NOT_CONFIGURED", "资料分析助手尚未就绪")
	}

	ctx := c.Request().Context()
	report, err := h.q.EnsureFeasibilityReport(ctx, store.EnsureFeasibilityReportParams{TenantID: tenantID, ProjectID: projectID})
	if err != nil {
		return httpx.Internal(err)
	}
	var info feasibilityProjectInfo
	if err := json.Unmarshal(report.ProjectInfo, &info); err != nil {
		return httpx.Internal(err)
	}
	if strings.TrimSpace(info.ProjectName) == "" {
		return httpx.BadRequest("请先填写项目名称")
	}
	provider, model, err := h.settings.Provider(ctx, tenantID.String())
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}
	rows, err := h.q.ListFeasibilitySources(ctx, report.ID)
	if err != nil {
		return httpx.Internal(err)
	}
	sources := make([]feasibility.Source, 0, len(rows))
	sourceIDs := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		sourceIDs = append(sourceIDs, row.ID)
		sources = append(sources, feasibility.Source{Name: row.FileName, Markdown: row.Markdown})
	}
	task, err := h.beginFeasibilityTask(ctx, report.ID, "analysisTask", "feasibility-analysis", "正在提取项目资料中的事实")
	if err != nil {
		return err
	}
	scope := events.Scope{TenantID: tenantID.String(), ProjectID: projectID.String()}
	h.publishFeasibilityTask(scope, "analysisTask", task, nil)

	spec := agent.TextTaskSpec{TenantID: scope.TenantID, ProjectID: scope.ProjectID, Provider: provider, Model: model}
	go h.runAnalysis(scope, report, sourceIDs, sources, spec, task)

	return feasibilityTaskStarted(c, task)
}

func (h *Feasibility) beginFeasibilityTask(ctx context.Context, reportID uuid.UUID, key, kind, message string) (feasibilityTask, error) {
	now := time.Now().UTC()
	task := feasibilityTask{
		ID: uuid.NewString(), Type: kind, Status: "running", Progress: 10,
		Logs: []string{message}, StartedAt: now, UpdatedAt: now,
	}
	raw, err := json.Marshal(task)
	if err != nil {
		return feasibilityTask{}, httpx.Internal(err)
	}
	tag, err := h.pool.Exec(ctx, `UPDATE feasibility_reports
SET tasks = jsonb_set(tasks, ARRAY[$2::text], $3::jsonb), updated_at = now()
WHERE id = $1 AND NOT EXISTS (
    SELECT 1 FROM jsonb_each(tasks) AS item(key, value)
    WHERE value->>'status' IN ('running', 'pausing', 'paused')
      AND ((value->>'status') = 'paused' OR COALESCE(value->>'updated_at', value->>'started_at')::timestamptz > $4)
)`, reportID, key, raw, now.Add(-feasibilityTaskTimeout))
	if err != nil {
		return feasibilityTask{}, httpx.Internal(err)
	}
	if tag.RowsAffected() != 1 {
		return feasibilityTask{}, httpx.Conflict("TASK_RUNNING", "当前已有可研任务在运行")
	}
	return task, nil
}

func feasibilityTaskStarted(c echo.Context, task feasibilityTask) error {
	return httpx.OK(c, map[string]any{"task": task, "taskId": task.ID, "status": task.Status, "success": true})
}

func (h *Feasibility) runAnalysis(
	scope events.Scope,
	report store.FeasibilityReport,
	sourceIDs []uuid.UUID,
	sources []feasibility.Source,
	spec agent.TextTaskSpec,
	task feasibilityTask,
) {
	ctx, cancel := context.WithTimeout(context.Background(), feasibilityTaskTimeout)
	defer cancel()
	markdown, runErr := feasibility.Analyze(ctx, h.agent, spec, report.ProjectInfo, sources)

	persistCtx, cancelPersist := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelPersist()
	task.Progress, task.UpdatedAt = 100, time.Now().UTC()
	if runErr == nil {
		task.Status, task.Logs = "success", append(task.Logs, "资料分析已完成")
		raw, _ := json.Marshal(task)
		tag, err := h.pool.Exec(persistCtx, `UPDATE feasibility_reports
SET analysis_markdown = $3, key_parameters_markdown = '', outline_data = NULL, updated_at = now(),
    tasks = jsonb_set(tasks - ARRAY['outlineTask', 'outlineAdjustmentTask', 'parametersTask', 'contentTask', 'humanWritingTask'], '{analysisTask}', $4::jsonb)
WHERE id = $1 AND tasks #>> '{analysisTask,task_id}' = $2
  AND project_info = $5::jsonb AND analysis_markdown = $6
  AND (SELECT array_agg(id ORDER BY id) FROM feasibility_sources WHERE report_id = $1)
      IS NOT DISTINCT FROM (SELECT array_agg(id ORDER BY id) FROM unnest($7::uuid[]) AS input(id))`,
			report.ID, task.ID, markdown, raw, report.ProjectInfo, report.AnalysisMarkdown, sourceIDs)
		if err == nil && tag.RowsAffected() == 1 {
			h.publishFeasibilityTask(scope, "analysisTask", task, map[string]any{
				"analysisMarkdown": markdown, "outlineData": nil, "keyParametersMarkdown": "",
				"outlineTask": nil, "outlineAdjustmentTask": nil, "parametersTask": nil, "contentTask": nil, "humanWritingTask": nil,
			})
			return
		}
		runErr = err
		if runErr == nil {
			runErr = fmt.Errorf("项目资料已发生变化，请重新分析")
		}
	}
	h.failFeasibilityTask(persistCtx, scope, report.ID, "analysisTask", task, runErr)
}

func (h *Feasibility) failFeasibilityTask(ctx context.Context, scope events.Scope, reportID uuid.UUID, key string, task feasibilityTask, runErr error) {
	task.Status, task.Error = "error", runErr.Error()
	task.Progress, task.UpdatedAt = 100, time.Now().UTC()
	task.Logs = append(task.Logs, "任务失败")
	raw, _ := json.Marshal(task)
	tag, err := h.pool.Exec(ctx, `UPDATE feasibility_reports
SET tasks = jsonb_set(tasks, ARRAY[$2::text], $4::jsonb), updated_at = now()
WHERE id = $1 AND tasks #>> ARRAY[$2::text, 'task_id'] = $3`, reportID, key, task.ID, raw)
	if err == nil && tag.RowsAffected() == 1 {
		h.publishFeasibilityTask(scope, key, task, nil)
	}
}

func (h *Feasibility) publishFeasibilityTask(scope events.Scope, key string, task feasibilityTask, patch map[string]any) {
	if h.bus == nil {
		return
	}
	if patch == nil {
		patch = map[string]any{}
	}
	patch[key] = task
	h.bus.Publish("task", scope, map[string]any{"task": task, "feasibilityReportPatch": patch})
}
