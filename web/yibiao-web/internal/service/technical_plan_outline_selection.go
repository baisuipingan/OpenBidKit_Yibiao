package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patrick/yibiao-web/internal/service/agent/outline"
)

var ErrOutlineSelectionChanged = errors.New("当前任务已经离开一级目录确认阶段")

type WaitingOutlineSelection struct {
	Selection  outline.Selection
	Suppressed bool
}

func (s *TechnicalPlanService) StartOutlineSelection(ctx context.Context, tenantID, projectID, taskID string, selection outline.Selection, recovery *OutlineRecoveryPlan) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(selection)
	if err != nil {
		return err
	}
	plan, err := json.Marshal(recovery)
	if err != nil {
		return err
	}
	result, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{outlineGenerationTask}', extra->'outlineGenerationTask'
  || jsonb_build_object('message', '一级目录已生成，等待确认',
       'stats', COALESCE(extra #> '{outlineGenerationTask,stats}', '{}'::jsonb) || jsonb_build_object('outline_selection', $4::jsonb)))
  || jsonb_build_object('outlineRecovery', $5::jsonb)
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{outlineGenerationTask,task_id}' = $3
  AND extra #>> '{outlineGenerationTask,status}' = 'running'
  AND extra #> '{outlineGenerationTask,stats,outline_selection}' IS NULL
`, tid, pid, taskID, raw, plan)
	if err == nil && result.RowsAffected() != 1 {
		return ErrOutlineSelectionChanged
	}
	return err
}

func (s *TechnicalPlanService) LoadOutlineSelection(ctx context.Context, tenantID, projectID, taskID string) (WaitingOutlineSelection, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return WaitingOutlineSelection{}, err
	}
	if err := s.ensureProject(ctx, tid, pid); err != nil {
		return WaitingOutlineSelection{}, err
	}
	var result WaitingOutlineSelection
	var raw []byte
	err = s.pool.QueryRow(ctx, `
SELECT extra #> '{outlineGenerationTask,stats,outline_selection}',
       COALESCE(extra #>> '{outlineGenerationTask,stats,outline_selection,auto_suppressed}' = 'true', false)
FROM technical_plan_meta
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{outlineGenerationTask,task_id}' = $3
  AND extra #>> '{outlineGenerationTask,status}' = 'running'
  AND extra #> '{outlineGenerationTask,stats,outline_selection}' IS NOT NULL
`, tid, pid, taskID).Scan(&raw, &result.Suppressed)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrOutlineSelectionChanged
	}
	if err == nil {
		err = json.Unmarshal(raw, &result.Selection)
	}
	return result, err
}

// LoadConfirmedOutlineSelection reads the server-confirmed tree for applying task artifacts.
func (s *TechnicalPlanService) LoadConfirmedOutlineSelection(ctx context.Context, tenantID, projectID, taskID string) (outline.Selection, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return outline.Selection{}, err
	}
	var raw []byte
	err = s.pool.QueryRow(ctx, `
SELECT extra #> '{outlineGenerationTask,stats,outline_selection}'
FROM technical_plan_meta
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{outlineGenerationTask,task_id}' = $3
  AND extra #>> '{outlineGenerationTask,status}' IN ('running', 'error')
  AND extra #>> '{outlineGenerationTask,stats,outline_selection,confirmed}' = 'true'
`, tid, pid, taskID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return outline.Selection{}, ErrOutlineSelectionChanged
	}
	var selection outline.Selection
	if err == nil {
		err = json.Unmarshal(raw, &selection)
	}
	return selection, err
}

func (s *TechnicalPlanService) ChangeOutlineSelectionDeadline(ctx context.Context, tenantID, projectID, taskID string, enabled bool) (bool, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return false, err
	}
	result, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = CASE WHEN $4::boolean
  THEN jsonb_set(extra, '{outlineGenerationTask,stats,outline_selection,auto_answer_at}',
          to_jsonb(clock_timestamp() + make_interval(secs => $5::double precision)), true)
  ELSE extra #- '{outlineGenerationTask,stats,outline_selection,auto_answer_at}' END
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{outlineGenerationTask,task_id}' = $3
  AND extra #>> '{outlineGenerationTask,status}' = 'running'
  AND extra #>> '{outlineGenerationTask,stats,outline_selection,confirmed}' = 'false'
  AND COALESCE(extra #>> '{outlineGenerationTask,stats,outline_selection,auto_suppressed}', '') <> 'true'
  AND ($4 <> ((extra #> '{outlineGenerationTask,stats,outline_selection}') ? 'auto_answer_at'))
`, tid, pid, taskID, enabled, businessReviewDelaySeconds)
	return err == nil && result.RowsAffected() == 1, err
}

func (s *TechnicalPlanService) SuppressOutlineSelection(ctx context.Context, tenantID, projectID, taskID string) (bool, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return false, err
	}
	if err := s.ensureProject(ctx, tid, pid); err != nil {
		return false, err
	}
	result, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra #- '{outlineGenerationTask,stats,outline_selection,auto_answer_at}',
  '{outlineGenerationTask,stats,outline_selection,auto_suppressed}', 'true'::jsonb)
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{outlineGenerationTask,task_id}' = $3
  AND extra #>> '{outlineGenerationTask,status}' = 'running'
  AND extra #>> '{outlineGenerationTask,stats,outline_selection,confirmed}' = 'false'
  AND COALESCE(extra #>> '{outlineGenerationTask,stats,outline_selection,auto_suppressed}', '') <> 'true'
`, tid, pid, taskID)
	return err == nil && result.RowsAffected() == 1, err
}

func (s *TechnicalPlanService) CommitOutlineSelection(ctx context.Context, tenantID, projectID, taskID string, selection outline.Selection, deadline *time.Time) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(selection)
	if err != nil {
		return err
	}
	result, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta m
SET extra = jsonb_set(extra, '{outlineGenerationTask,stats,outline_selection}', $4::jsonb)
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{outlineGenerationTask,task_id}' = $3
  AND extra #>> '{outlineGenerationTask,status}' = 'running'
  AND extra #>> '{outlineGenerationTask,stats,outline_selection,confirmed}' = 'false'
  AND EXISTS (SELECT 1 FROM projects p WHERE p.tenant_id = m.tenant_id AND p.id = m.project_id AND p.deleted_at IS NULL)
  AND ($5::timestamptz IS NULL OR (
       (extra #>> '{outlineGenerationTask,stats,outline_selection,auto_answer_at}')::timestamptz = $5
       AND $5 <= clock_timestamp()
       AND COALESCE(extra #>> '{outlineGenerationTask,stats,outline_selection,auto_suppressed}', '') <> 'true'
       AND EXISTS (SELECT 1 FROM tenant_settings WHERE tenant_id = $1 AND extra->'agent_auto_answer_enabled' = 'true'::jsonb)
  ))`, tid, pid, taskID, raw, deadline)
	if err == nil && result.RowsAffected() != 1 {
		return ErrOutlineSelectionChanged
	}
	return err
}
