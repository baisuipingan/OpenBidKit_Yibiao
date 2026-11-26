package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/feasibility"
	"github.com/patrick/yibiao-web/internal/service/knowledge"
	"github.com/patrick/yibiao-web/internal/service/textutil"
	"github.com/patrick/yibiao-web/internal/store"
)

func (h *Feasibility) StartOutline(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	var req saveOutlineConfigRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	ctx := c.Request().Context()
	report, err := h.q.GetFeasibilityReport(ctx, store.GetFeasibilityReportParams{TenantID: tenantID, ProjectID: projectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.BadRequest("请先完成资料分析")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	if strings.TrimSpace(report.AnalysisMarkdown) == "" {
		return httpx.BadRequest("请先完成资料分析")
	}
	var project feasibilityProjectInfo
	if err := json.Unmarshal(report.ProjectInfo, &project); err != nil {
		return httpx.Internal(err)
	}
	if strings.TrimSpace(project.ProjectName) == "" {
		return httpx.BadRequest("请先填写项目名称")
	}

	cfg := feasibility.OutlineConfig{Template: report.OutlineTemplate, TargetWords: int(report.TargetWords)}
	if req.OutlineTemplate != "" {
		cfg.Template = req.OutlineTemplate
	}
	if req.TargetWords != 0 {
		cfg.TargetWords = req.TargetWords
	}
	if !feasibility.HasOutlineTemplate(cfg.Template) || cfg.TargetWords < 1000 || cfg.TargetWords > 2_000_000_000 {
		return httpx.BadRequest("请选择有效大纲，目标字数应为 1000 至 20 亿")
	}
	references := report.ReferenceDocumentIds
	if req.ReferenceDocumentIDs != nil {
		references = req.ReferenceDocumentIDs
	}
	knowledge, err := h.feasibilityKnowledge(ctx, tenantID, projectID, references)
	if err != nil {
		return httpx.Internal(err)
	}
	provider, model, err := h.settings.Provider(ctx, tenantID.String())
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}
	task, err := h.beginFeasibilityTask(ctx, report.ID, "outlineTask", "feasibility-outline", "正在按所选大纲编制报告目录")
	if err != nil {
		return err
	}

	scope := events.Scope{TenantID: tenantID.String(), ProjectID: projectID.String()}
	h.publishFeasibilityTask(scope, "outlineTask", task, nil)
	spec := agent.TextTaskSpec{TenantID: scope.TenantID, ProjectID: scope.ProjectID, Provider: provider, Model: model}
	go h.runOutline(scope, report, cfg, project.ProjectName, references, knowledge, spec, task)
	return feasibilityTaskStarted(c, task)
}

func (h *Feasibility) feasibilityKnowledge(ctx context.Context, tenantID, projectID uuid.UUID, references []string) ([]feasibility.KnowledgeItem, error) {
	items, err := h.feasibilityKnowledgeRows(ctx, tenantID, projectID, references, 80)
	if err != nil {
		return nil, err
	}
	var catalog []feasibility.KnowledgeItem
	for _, item := range items {
		catalog = append(catalog, feasibility.KnowledgeItem{
			ID: item.DocumentID.String() + "::" + item.ItemID, Title: item.Title, Summary: textutil.Truncate(item.Resume, 180),
		})
	}
	return catalog, nil
}

func (h *Feasibility) feasibilityKnowledgeRows(ctx context.Context, tenantID, projectID uuid.UUID, references []string, limit int32) ([]store.ListKnowledgeItemsRow, error) {
	var rows []store.ListKnowledgeItemsRow
	seen := map[uuid.UUID]bool{}
	for _, ref := range references {
		docID, err := uuid.Parse(strings.TrimSpace(ref))
		if err != nil || seen[docID] {
			continue
		}
		seen[docID] = true
		document, err := h.q.GetKnowledgeDocument(ctx, store.GetKnowledgeDocumentParams{DocumentID: docID, TenantID: tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if document.Status != knowledge.StatusReady || (document.ProjectID != nil && *document.ProjectID != projectID) {
			continue
		}
		items, err := h.q.ListKnowledgeItems(ctx, store.ListKnowledgeItemsParams{
			TenantID: tenantID, DocumentID: &docID, Lim: limit - int32(len(rows)),
		})
		if err != nil {
			return nil, err
		}
		rows = append(rows, items...)
		if len(rows) >= int(limit) {
			break
		}
	}
	return rows, nil
}

func (h *Feasibility) runOutline(scope events.Scope, report store.FeasibilityReport, cfg feasibility.OutlineConfig, projectName string, refs []string, knowledge []feasibility.KnowledgeItem, spec agent.TextTaskSpec, task feasibilityTask) {
	ctx, cancel := context.WithTimeout(context.Background(), feasibilityTaskTimeout)
	defer cancel()
	outline, runErr := feasibility.GenerateOutline(ctx, h.agent, spec, cfg, projectName, report.ProjectInfo, report.AnalysisMarkdown, knowledge)
	persistCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	if runErr == nil {
		task.Status, task.Progress, task.UpdatedAt = "success", 100, time.Now().UTC()
		task.Logs = append(task.Logs, "报告目录生成完成")
		raw, _ := json.Marshal(task)
		data, _ := json.Marshal(outline)
		tag, err := h.pool.Exec(persistCtx, `UPDATE feasibility_reports
SET outline_data = $3::jsonb, key_parameters_markdown = '', outline_template = $4, target_words = $5,
    reference_document_ids = $6, updated_at = now(),
    tasks = jsonb_set(tasks - ARRAY['outlineAdjustmentTask', 'parametersTask', 'contentTask', 'humanWritingTask'], '{outlineTask}', $7::jsonb)
WHERE id = $1 AND tasks #>> '{outlineTask,task_id}' = $2
  AND project_info = $8::jsonb AND analysis_markdown = $9
  AND outline_data IS NOT DISTINCT FROM $10::jsonb`,
			report.ID, task.ID, data, cfg.Template, cfg.TargetWords, refs, raw,
			report.ProjectInfo, report.AnalysisMarkdown, report.OutlineData)
		if err == nil && tag.RowsAffected() == 1 {
			h.publishFeasibilityTask(scope, "outlineTask", task, map[string]any{
				"outlineData": outline, "outlineTemplate": cfg.Template, "targetWords": cfg.TargetWords,
				"referenceDocumentIds": refs, "keyParametersMarkdown": "", "outlineAdjustmentTask": nil,
				"parametersTask": nil, "contentTask": nil, "humanWritingTask": nil,
			})
			return
		}
		runErr = err
		if runErr == nil {
			runErr = fmt.Errorf("资料分析或目录在生成期间已发生变化，请重新生成")
		}
	}
	h.failFeasibilityTask(persistCtx, scope, report.ID, "outlineTask", task, runErr)
}
