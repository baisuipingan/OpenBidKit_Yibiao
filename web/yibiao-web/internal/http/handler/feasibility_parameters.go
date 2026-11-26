package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/feasibility"
	"github.com/patrick/yibiao-web/internal/store"
)

func (h *Feasibility) StartParameters(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	report, err := h.q.GetFeasibilityReport(ctx, store.GetFeasibilityReportParams{TenantID: tenantID, ProjectID: projectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.BadRequest("请先生成报告目录")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	outline, hasOutline, err := feasibility.OutlineWithoutContent(report.OutlineData)
	if err != nil {
		return httpx.Internal(err)
	}
	if !hasOutline {
		return httpx.BadRequest("请先生成报告目录")
	}
	knowledge, err := h.feasibilityKnowledge(ctx, tenantID, projectID, report.ReferenceDocumentIds)
	if err != nil {
		return httpx.Internal(err)
	}
	provider, model, err := h.settings.Provider(ctx, tenantID.String())
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}
	task, err := h.beginFeasibilityTask(ctx, report.ID, "parametersTask", "feasibility-parameters", "正在整理关键参数与编制口径")
	if err != nil {
		return err
	}
	scope := events.Scope{TenantID: tenantID.String(), ProjectID: projectID.String()}
	h.publishFeasibilityTask(scope, "parametersTask", task, nil)
	spec := agent.TextTaskSpec{TenantID: scope.TenantID, ProjectID: scope.ProjectID, Provider: provider, Model: model}
	go h.runParameters(scope, report, outline, knowledge, spec, task)
	return feasibilityTaskStarted(c, task)
}

func (h *Feasibility) runParameters(scope events.Scope, report store.FeasibilityReport, outline json.RawMessage, knowledge []feasibility.KnowledgeItem, spec agent.TextTaskSpec, task feasibilityTask) {
	ctx, cancel := context.WithTimeout(context.Background(), feasibilityTaskTimeout)
	defer cancel()
	markdown, runErr := feasibility.GenerateParameters(ctx, h.agent, spec, report.ProjectInfo, outline, report.AnalysisMarkdown, knowledge)
	persistCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	if runErr == nil {
		task.Status, task.Progress, task.UpdatedAt = "success", 100, time.Now().UTC()
		task.Logs = append(task.Logs, "关键参数已生成，请核对待补充和待确认项")
		raw, _ := json.Marshal(task)
		tag, err := h.pool.Exec(persistCtx, `UPDATE feasibility_reports
SET key_parameters_markdown = $3, outline_data = $4::jsonb, updated_at = now(),
    tasks = jsonb_set(tasks - ARRAY['contentTask', 'humanWritingTask'], '{parametersTask}', $5::jsonb)
WHERE id = $1 AND tasks #>> '{parametersTask,task_id}' = $2
  AND outline_data = $6::jsonb AND project_info = $7::jsonb AND analysis_markdown = $8
  AND key_parameters_markdown = $9 AND reference_document_ids = $10`,
			report.ID, task.ID, markdown, outline, raw, report.OutlineData, report.ProjectInfo,
			report.AnalysisMarkdown, report.KeyParametersMarkdown, report.ReferenceDocumentIds)
		if err == nil && tag.RowsAffected() == 1 {
			h.publishFeasibilityTask(scope, "parametersTask", task, map[string]any{
				"keyParametersMarkdown": markdown, "outlineData": outline, "contentTask": nil, "humanWritingTask": nil,
			})
			return
		}
		runErr = err
		if runErr == nil {
			runErr = fmt.Errorf("生成期间资料或目录已发生变化，请重新生成")
		}
	}
	h.failFeasibilityTask(persistCtx, scope, report.ID, "parametersTask", task, runErr)
}
