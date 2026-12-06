package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
)

type ContentLayoutProgress struct {
	Status     string
	Message    string
	Error      string
	Total      int
	Completed  int
	Unrepaired int
	Remaining  int
}

func (s *TechnicalPlanService) PersistContentRestorationProgress(ctx context.Context, tenant, project, taskID string, complete bool) (map[string]any, error) {
	if complete {
		return s.persistContentPhase(ctx, tenant, project, taskID, "原方案还原完成", 10,
			map[string]any{"phase": "generating"}, nil)
	}
	const message = "正在核对原方案与本次目录"
	return s.persistContentPhase(ctx, tenant, project, taskID, message, 10,
		map[string]any{"phase": "restoring"}, map[string]any{
			"mode": "full", "phase": "restoring", "phase_label": "原方案还原",
			"step_label": message, "indeterminate": true,
		})
}

func (s *TechnicalPlanService) PersistContentWordRepairProgress(ctx context.Context, tenant, project, taskID string, progress content.WordRepairProgress) (map[string]any, error) {
	message := fmt.Sprintf("当前正文 %d 字，正在校正字数", progress.CurrentWords)
	percent := 0
	if progress.Planned > 0 {
		percent = min(100, progress.Completed*100/progress.Planned)
	}
	if progress.Status == "completed" {
		percent = 100
		message = fmt.Sprintf("字数校正完成，共 %d 字", progress.CurrentWords)
		if !progress.InRange {
			message += "，仍未达到设定范围"
		}
	}
	fields := map[string]any{
		"phase": "word-adjusting", "minimum_words": progress.MinimumWords, "maximum_words": progress.MaximumWords,
		"current_words": progress.CurrentWords, "word_repair_error": "",
		"word_repair": map[string]any{
			"status": progress.Status, "inRange": progress.InRange, "currentWords": progress.CurrentWords,
			"initialWords": progress.InitialWords, "round": progress.Round, "rewritten": progress.Rewritten,
			"failures": progress.Failures,
		},
	}
	detail := map[string]any{
		"mode": "full", "phase": "word-adjusting", "phase_label": "字数校正",
		"phase_progress": percent, "step": progress.Status, "step_label": message,
		"completed": progress.Completed, "total": progress.Planned, "unit": "节", "indeterminate": progress.Planned == 0 && percent == 0,
	}
	return s.persistContentPhase(ctx, tenant, project, taskID, message, 91, fields, detail)
}

func (s *TechnicalPlanService) PersistContentWordRepairFailure(ctx context.Context, tenant, project, taskID, reason string) (map[string]any, error) {
	return s.persistContentPhase(ctx, tenant, project, taskID, "字数校正失败，可从原进度继续", 91,
		map[string]any{"phase": "word-adjusting", "word_repair_error": reason}, nil)
}

func (s *TechnicalPlanService) PersistContentLayoutProgress(ctx context.Context, tenantID, projectID, taskID string, progress ContentLayoutProgress) (map[string]any, error) {
	fields := map[string]any{
		"phase": "layout-checking", "layout_status": progress.Status,
		"layout_total": progress.Total, "layout_completed": progress.Completed,
		"layout_unrepaired": progress.Unrepaired, "layout_remaining": progress.Remaining,
		"layout_error": progress.Error,
	}
	percent := 0
	if progress.Total > 0 {
		percent = progress.Completed * 100 / progress.Total
	}
	if progress.Status == "completed" {
		percent = 100
	}
	detail := map[string]any{
		"mode": "full", "phase": "layout-checking", "phase_label": "格式自检",
		"phase_progress": percent, "step": progress.Status, "step_label": progress.Message,
		"completed": progress.Completed, "total": progress.Total,
		"indeterminate": progress.Status == "checking" || progress.Status == "rechecking",
	}
	if progress.Status == "supplementing" {
		detail["unit"] = "节"
	}
	if progress.Status == "completed" {
		fields["layout_summary"] = progress.Message
	}
	return s.persistContentPhase(ctx, tenantID, projectID, taskID, progress.Message, 90, fields, detail)
}

func (s *TechnicalPlanService) persistContentPhase(ctx context.Context, tenantID, projectID, taskID, message string, floor int, fields, detail map[string]any) (map[string]any, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	stats, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	step, err := json.Marshal(detail)
	if err != nil {
		return nil, err
	}
	var raw []byte
	err = s.pool.QueryRow(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{contentGenerationTask}', extra->'contentGenerationTask' ||
  jsonb_build_object('progress', GREATEST(COALESCE((extra #>> '{contentGenerationTask,progress}')::int, $7::int), $7::int),
    'message', $4::text, 'progress_detail', $5::jsonb,
    'logs', (CASE WHEN extra #>> '{contentGenerationTask,message}' = $4::text
      THEN COALESCE(extra #> '{contentGenerationTask,logs}', '[]'::jsonb)
      ELSE COALESCE(extra #> '{contentGenerationTask,logs}', '[]'::jsonb) || jsonb_build_array($4::text) END),
    'stats', COALESCE(extra #> '{contentGenerationTask,stats}', '{}'::jsonb) ||
      jsonb_build_object('content', COALESCE(extra #> '{contentGenerationTask,stats,content}', '{}'::jsonb) || $6::jsonb))),
  updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{contentGenerationTask,task_id}' = $3
  AND extra #>> '{contentGenerationTask,status}' = 'running'
RETURNING extra->'contentGenerationTask'`, tid, pid, taskID, message, step, stats, floor).Scan(&raw)
	if err == pgx.ErrNoRows {
		return nil, fmt.Errorf("正文生成任务已变更")
	}
	if err != nil {
		return nil, err
	}
	var task map[string]any
	err = json.Unmarshal(raw, &task)
	return task, err
}

func (s *TechnicalPlanService) PersistContentSaving(ctx context.Context, tenant, project, taskID string) (map[string]any, error) {
	const message = "正在保存正文"
	return s.persistContentPhase(ctx, tenant, project, taskID, message, 99,
		map[string]any{"phase": "saving"},
		map[string]any{"mode": "full", "phase": "saving", "phase_label": "保存正文", "step_label": message, "indeterminate": true})
}

func (s *TechnicalPlanService) PersistContentAuditProgress(ctx context.Context, tenant, project, taskID string, progress content.ConsistencyAuditProgress, failure string) (map[string]any, error) {
	message := progress.Summary
	if message == "" {
		message = "正在核对正文事实"
	}
	if failure != "" {
		message = "一致性审计失败，可从原进度继续"
	}
	fields := map[string]any{
		"phase": "auditing", "consistency_status": progress.Status,
		"consistency_summary": progress.Summary, "consistency_remaining_issues": progress.Remaining,
		"consistency_issue_details":     progress.IssueDetails,
		"consistency_extract_completed": progress.Completed, "consistency_extract_total": progress.Total,
		"consistency_error": failure,
	}
	percent := 0
	switch progress.Status {
	case "extracting":
		if progress.Total > 0 {
			percent = progress.Completed * 50 / progress.Total
		}
	case "running":
		percent = 60
	case "completed":
		percent = 100
	}
	detail := map[string]any{
		"mode": "full", "phase": "auditing", "phase_label": "一致性审计",
		"phase_progress": percent, "step": progress.Status, "step_label": message,
		"completed": progress.Completed, "total": progress.Total, "unit": "批", "indeterminate": percent == 0,
	}
	return s.persistContentPhase(ctx, tenant, project, taskID, message, 93, fields, detail)
}
