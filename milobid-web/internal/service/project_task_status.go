package service

import "context"

// ProjectTaskStatus is the progress shown in the application header.
type ProjectTaskStatus struct {
	ID            string `json:"taskId"`
	Type          string `json:"type"`
	Status        string `json:"status"`
	Progress      *int   `json:"progress,omitempty"`
	Phase         string `json:"phase,omitempty"`
	PhaseProgress *int   `json:"phaseProgress,omitempty"`
}

func (s *TechnicalPlanService) ProjectTaskStatuses(ctx context.Context, tenantID, projectID string) ([]ProjectTaskStatus, error) {
	tenant, project, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureProject(ctx, tenant, project); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
WITH workflow_tasks AS (
  SELECT entry.value AS task, m.updated_at AS updated_at
  FROM technical_plan_meta m
  CROSS JOIN LATERAL jsonb_each(m.extra) entry
  WHERE m.tenant_id = $1 AND m.project_id = $2 AND entry.key IN (
    'bidSectionExtractionTask', 'bidAnalysisTask', 'outlineGenerationTask', 'outlineAdjustmentTask',
    'bidTemplateExtractionTask', 'rulePageCompileTask', 'globalFactsTask', 'globalFactsAdjustmentTask',
    'contentGenerationTask', 'sectionAdjustmentTask', 'bidDocumentAdjustmentTask'
  )
  UNION ALL
  SELECT entry.value AS task, r.updated_at AS updated_at
  FROM feasibility_reports r
  CROSS JOIN LATERAL jsonb_each(r.tasks) entry
  WHERE r.tenant_id = $1 AND r.project_id = $2 AND entry.key IN (
    'analysisTask', 'outlineTask', 'outlineAdjustmentTask', 'parametersTask', 'contentTask', 'humanWritingTask'
  )
)
SELECT task->>'task_id', task->>'type', task->>'status',
       CASE WHEN jsonb_typeof(task->'progress') = 'number'
            THEN greatest(0, least(100, (task->>'progress')::numeric))::int END,
       COALESCE(task #>> '{progress_detail,phase}', task #>> '{stats,content,phase}', ''),
       CASE WHEN jsonb_typeof(task #> '{progress_detail,phase_progress}') = 'number'
              AND task #> '{progress_detail,indeterminate}' IS DISTINCT FROM 'true'::jsonb
            THEN greatest(0, least(100, (task #>> '{progress_detail,phase_progress}')::numeric))::int END
FROM workflow_tasks
WHERE COALESCE(task->>'task_id', '') <> '' AND COALESCE(task->>'type', '') <> ''
  AND task->>'status' IN ('running', 'pausing', 'paused', 'waiting', 'pending')
ORDER BY CASE task->>'status' WHEN 'paused' THEN 1 ELSE 0 END, updated_at DESC, task->>'task_id'`, tenant, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ProjectTaskStatus, 0)
	for rows.Next() {
		var item ProjectTaskStatus
		if err := rows.Scan(&item.ID, &item.Type, &item.Status, &item.Progress, &item.Phase, &item.PhaseProgress); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
