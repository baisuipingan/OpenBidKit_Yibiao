package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/patrick/yibiao-web/internal/service/agent/outline"
)

type OutlineRecoveryPlan struct {
	SessionFile        string                            `json:"session_file"`
	ProviderEndpoint   string                            `json:"provider_endpoint"`
	Mode               string                            `json:"mode"`
	ProjectName        string                            `json:"project_name,omitempty"`
	MaxLevels          int                               `json:"max_levels"`
	MinimumWords       int                               `json:"minimum_words"`
	MaximumWords       int                               `json:"maximum_words"`
	SectionWords       int                               `json:"section_words"`
	NoTechnicalScores  bool                              `json:"no_technical_scores"`
	HasOriginal        bool                              `json:"has_original"`
	HasWordSources     bool                              `json:"has_word_sources,omitempty"`
	HasMarkdownSources bool                              `json:"has_markdown_sources,omitempty"`
	KnowledgeHashes    map[string]string                 `json:"knowledge_hashes,omitempty"`
	WordAdjustment     *outline.WordAdjustmentCheckpoint `json:"word_adjustment,omitempty"`
}

type OutlineRestartTask struct {
	TenantID, ProjectID, TaskID string
	SessionID, WorkspaceDir     string
	OwnerID                     string
	Plan                        *OutlineRecoveryPlan
}

func (s *TechnicalPlanService) ListOutlineRestartTasks(ctx context.Context) ([]OutlineRestartTask, error) {
	rows, err := s.pool.Query(ctx, `
SELECT m.tenant_id::text, m.project_id::text, m.extra #>> '{outlineGenerationTask,task_id}',
       COALESCE(r.session_id, ''), COALESCE(r.workspace_dir, ''), COALESCE(u.id::text, ''),
       CASE WHEN (m.extra #>> '{outlineGenerationTask,stats,outline_selection,confirmed}' = 'false'
          OR m.extra #> '{outlineRecovery,word_adjustment}' IS NOT NULL)
          AND jsonb_typeof(m.extra #> '{outlineGenerationTask,stats,outline_selection,items}') = 'array'
          AND (m.extra #> '{outlineGenerationTask,stats,outline_selection,items}') <> '[]'::jsonb
          AND (r.status IN ('running', 'interrupted') OR
               (r.status IN ('success', 'error') AND COALESCE(m.extra #>> '{outlineRecovery,word_adjustment,finalHash}', '') <> ''))
          THEN m.extra->'outlineRecovery' END
FROM technical_plan_meta m
JOIN projects p ON p.id = m.project_id AND p.tenant_id = m.tenant_id AND p.deleted_at IS NULL
LEFT JOIN task_runs r ON r.task_id::text = m.extra #>> '{outlineGenerationTask,task_id}'
  AND r.tenant_id = m.tenant_id AND r.project_id = m.project_id AND r.kind = 'outline-generation'
LEFT JOIN users u ON u.id = r.owner_id AND u.tenant_id = r.tenant_id AND u.status = 'active'
WHERE m.extra #>> '{outlineGenerationTask,status}' = 'running'
  AND COALESCE(m.extra #>> '{outlineGenerationTask,task_id}', '') <> ''
ORDER BY m.project_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tasks []OutlineRestartTask
	for rows.Next() {
		var task OutlineRestartTask
		var raw []byte
		if err := rows.Scan(&task.TenantID, &task.ProjectID, &task.TaskID, &task.SessionID, &task.WorkspaceDir, &task.OwnerID, &raw); err != nil {
			return nil, err
		}
		if len(raw) > 0 {
			var plan OutlineRecoveryPlan
			if json.Unmarshal(raw, &plan) == nil && plan.SessionFile != "" {
				task.Plan = &plan
			}
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func (s *TechnicalPlanService) InterruptOutlineAfterRestart(ctx context.Context, task OutlineRestartTask) error {
	tid, pid, err := s.resolve(task.TenantID, task.ProjectID)
	if err != nil {
		return err
	}
	const message = "上次目录生成未完成，请重新生成目录。"
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		changed, err := tx.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra - 'outlineRecovery', '{outlineGenerationTask}',
     (extra->'outlineGenerationTask' #- '{stats,outline_selection}')
     || jsonb_build_object('status', 'error', 'message', $4::text, 'error', $4::text,
       'logs', coalesce(extra #> '{outlineGenerationTask,logs}', '[]'::jsonb) || jsonb_build_array($4::text),
       'completed_at', now()))
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{outlineGenerationTask,task_id}' = $3
  AND extra #>> '{outlineGenerationTask,status}' = 'running'
  AND (NOT EXISTS (SELECT 1 FROM task_runs WHERE task_id::text = $3) OR EXISTS (
    SELECT 1 FROM task_runs r WHERE r.tenant_id = $1 AND r.project_id = $2 AND r.task_id::text = $3 AND r.session_id = $5
  ))`, tid, pid, task.TaskID, message, task.SessionID)
		if err != nil || changed.RowsAffected() == 0 {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE task_runs
SET status = 'interrupted', error = $5, finished_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND task_id::text = $3 AND session_id = $4
  AND kind = 'outline-generation' AND status = 'running'`, tid, pid, task.TaskID, task.SessionID, message)
		return err
	})
}

// PrepareOutlineRestart fences the old execution after its Pi session stopped.
func (s *TechnicalPlanService) PrepareOutlineRestart(ctx context.Context, task OutlineRestartTask) error {
	tid, pid, err := s.resolve(task.TenantID, task.ProjectID)
	if err != nil {
		return err
	}
	err = s.pool.QueryRow(ctx, `
UPDATE task_runs r
SET status = 'interrupted', finished_at = now()
WHERE r.tenant_id = $1 AND r.project_id = $2 AND r.task_id::text = $3 AND r.session_id = $4
  AND r.kind = 'outline-generation' AND r.status IN ('running', 'interrupted', 'success', 'error')
  AND EXISTS (
    SELECT 1 FROM technical_plan_meta m
    WHERE m.tenant_id = r.tenant_id AND m.project_id = r.project_id
      AND m.extra #>> '{outlineGenerationTask,task_id}' = r.task_id::text
      AND m.extra #>> '{outlineGenerationTask,status}' = 'running'
      AND (m.extra #>> '{outlineGenerationTask,stats,outline_selection,confirmed}' = 'false'
        OR m.extra #> '{outlineRecovery,word_adjustment}' IS NOT NULL)
      AND (r.status IN ('running', 'interrupted') OR
           COALESCE(m.extra #>> '{outlineRecovery,word_adjustment,finalHash}', '') <> '')
  )
RETURNING task_id::text`, tid, pid, task.TaskID, task.SessionID).Scan(&task.TaskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrOutlineSelectionChanged
	}
	if err != nil {
		return fmt.Errorf("准备目录运行记录失败：%w", err)
	}
	return nil
}

func (s *TechnicalPlanService) SaveOutlineWordAdjustmentCheckpoint(ctx context.Context, tenantID, projectID, taskID, sessionID string, state *outline.WordAdjustmentCheckpoint) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	result, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{outlineRecovery,word_adjustment}', $4::jsonb)
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{outlineGenerationTask,task_id}' = $3
  AND extra #>> '{outlineGenerationTask,status}' = 'running'
  AND extra #>> '{outlineGenerationTask,stats,outline_selection,confirmed}' = 'true'
  AND jsonb_typeof(extra->'outlineRecovery') = 'object'
  AND EXISTS (
    SELECT 1 FROM task_runs r WHERE r.tenant_id = $1 AND r.project_id = $2
      AND r.task_id::text = $3 AND r.session_id = $5 AND r.kind = 'outline-generation' AND r.status = 'running'
  )
`, tid, pid, taskID, raw, sessionID)
	if err == nil && result.RowsAffected() != 1 {
		return ErrOutlineSelectionChanged
	}
	return err
}
