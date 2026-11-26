package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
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

func (s *TechnicalPlanService) PersistContentLayoutProgress(ctx context.Context, tenantID, projectID, taskID string, progress ContentLayoutProgress) (map[string]any, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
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
  jsonb_build_object('progress', GREATEST(COALESCE((extra #>> '{contentGenerationTask,progress}')::int, 90), 90),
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
RETURNING extra->'contentGenerationTask'`, tid, pid, taskID, progress.Message, step, stats).Scan(&raw)
	if err == pgx.ErrNoRows {
		return nil, fmt.Errorf("正文格式自检任务已变更")
	}
	if err != nil {
		return nil, err
	}
	var task map[string]any
	err = json.Unmarshal(raw, &task)
	return task, err
}
