package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/feasibility"
	"github.com/patrick/yibiao-web/internal/store"
)

const feasibilityOutlineAdjustment = "outlineAdjustmentTask"

func (h *Feasibility) StartOutlineAdjustment(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	var req struct {
		Requirement string `json:"requirement"`
		Confirm     bool   `json:"confirmInvalidateContent"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	requirement := strings.TrimSpace(req.Requirement)
	if requirement == "" || utf8.RuneCountInString(requirement) > 4000 {
		return httpx.BadRequest("请填写 1 至 4000 字的目录调整要求")
	}
	ctx := c.Request().Context()
	report, err := h.q.GetFeasibilityReport(ctx, store.GetFeasibilityReportParams{TenantID: tenantID, ProjectID: projectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.BadRequest("请先保存可研报告目录")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	var current feasibility.Outline
	if json.Unmarshal(report.OutlineData, &current) != nil || len(current.Nodes) == 0 {
		return httpx.BadRequest("请先保存可研报告目录")
	}
	hadContent, err := feasibility.OutlineHasContent(report.OutlineData)
	if err != nil {
		return httpx.Internal(err)
	}
	if !req.Confirm && (hadContent || strings.TrimSpace(report.KeyParametersMarkdown) != "") {
		return httpx.Conflict("CONFIRM_INVALIDATE_CONTENT", "目录调整成功后会清空关键参数和已生成正文，请确认后重试")
	}
	if h.agent == nil || h.settings == nil {
		return httpx.Fail(c, "NOT_CONFIGURED", "可研目录助手尚未就绪")
	}
	knowledge, err := h.feasibilityKnowledge(ctx, tenantID, projectID, report.ReferenceDocumentIds)
	if err != nil {
		return httpx.Internal(err)
	}
	provider, model, err := h.settings.Provider(ctx, tenantID.String())
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}
	task, err := h.beginFeasibilityTask(ctx, report.ID, feasibilityOutlineAdjustment, "feasibility-outline-adjustment", "正在按要求调整已保存的可研目录")
	if err != nil {
		return err
	}
	scope := events.Scope{TenantID: tenantID.String(), ProjectID: projectID.String()}
	h.publishFeasibilityTask(scope, feasibilityOutlineAdjustment, task, nil)
	spec := agent.TextTaskSpec{TenantID: scope.TenantID, ProjectID: scope.ProjectID, Provider: provider, Model: model}
	go h.runOutlineAdjustment(scope, report, current, requirement, knowledge, spec, task)
	return feasibilityTaskStarted(c, task)
}

func (h *Feasibility) runOutlineAdjustment(scope events.Scope, report store.FeasibilityReport, current feasibility.Outline, requirement string, knowledge []feasibility.KnowledgeItem, spec agent.TextTaskSpec, task feasibilityTask) {
	ctx, cancel := context.WithTimeout(context.Background(), feasibilityTaskTimeout)
	defer cancel()
	outline, summary, runErr := feasibility.AdjustOutline(ctx, h.agent, spec, current, requirement, knowledge)
	persistCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	if runErr != nil {
		h.failFeasibilityTask(persistCtx, scope, report.ID, feasibilityOutlineAdjustment, task, runErr)
		return
	}
	task.Status, task.Progress, task.UpdatedAt = "success", 100, time.Now().UTC()
	task.Logs = append(task.Logs, "可研报告目录 AI 调整完成", summary)
	task.Stats = &feasibilityContentStats{Adjustment: &feasibilityAdjustmentStats{Requirement: requirement, Summary: summary}}
	data, _ := json.Marshal(outline)
	raw, _ := json.Marshal(task)
	tag, err := h.pool.Exec(persistCtx, `
UPDATE feasibility_reports SET outline_data = $3::jsonb, key_parameters_markdown = '', updated_at = now(),
    tasks = jsonb_set(tasks - ARRAY['parametersTask', 'contentTask', 'humanWritingTask'], '{outlineAdjustmentTask}', $4::jsonb)
WHERE id = $1 AND tasks #>> '{outlineAdjustmentTask,task_id}' = $2
  AND outline_data = $5::jsonb AND project_info = $6::jsonb AND analysis_markdown = $7
  AND key_parameters_markdown = $8 AND reference_document_ids = $9
  AND outline_template = $10 AND target_words = $11`,
		report.ID, task.ID, data, raw, report.OutlineData, report.ProjectInfo, report.AnalysisMarkdown,
		report.KeyParametersMarkdown, report.ReferenceDocumentIds, report.OutlineTemplate, report.TargetWords)
	if err == nil && tag.RowsAffected() == 1 {
		h.publishFeasibilityTask(scope, feasibilityOutlineAdjustment, task, map[string]any{
			"outlineData": outline, "keyParametersMarkdown": "",
			"parametersTask": nil, "contentTask": nil, "humanWritingTask": nil,
		})
		return
	}
	if err == nil {
		err = fmt.Errorf("目录、资料或参数在调整期间已变化，请基于最新版本重新调整")
	}
	h.failFeasibilityTask(persistCtx, scope, report.ID, feasibilityOutlineAdjustment, task, err)
}
