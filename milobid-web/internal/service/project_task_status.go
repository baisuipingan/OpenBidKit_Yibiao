package service

import "context"

// ProjectTaskStatus is the progress shown in the application header.
type ProjectTaskStatus struct {
	Message       string `json:"message,omitempty"`
	StartedAt     string `json:"startedAt,omitempty"`
	Fix           string `json:"fix,omitempty"`
	ID            string `json:"taskId"`
	Type          string `json:"type"`
	Status        string `json:"status"`
	Progress      *int   `json:"progress,omitempty"`
	Phase         string `json:"phase,omitempty"`
	PhaseProgress *int   `json:"phaseProgress,omitempty"`
}

func (s *TechnicalPlanService) ProjectTaskStatuses(ctx context.Context, tenantID, projectID string, history bool) ([]ProjectTaskStatus, error) {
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
  UNION ALL
  SELECT extraction_task,updated_at FROM blind_checks WHERE tenant_id=$1 AND project_id=$2
  UNION ALL
  SELECT jsonb_build_object('task_id',r.id,'type','blind-check','status',CASE WHEN r.review->>'status' IN ('running','error') THEN r.review->>'status' ELSE r.status END,
     'started_at',r.created_at,'message',CASE WHEN r.review->>'status'='running' THEN '正在 AI 复核' ELSE COALESCE(r.review->>'error',r.error,r.progress_message) END,
     'progress',CASE WHEN r.review->>'status'='running' THEN NULL ELSE r.progress END),r.created_at
    FROM blind_checks b CROSS JOIN LATERAL (SELECT * FROM blind_check_results WHERE check_id=b.id ORDER BY created_at DESC LIMIT 1) r
    WHERE b.tenant_id=$1 AND b.project_id=$2
  UNION ALL
  SELECT jsonb_build_object('task_id',r.id,'type','blind-fix','status',r.status,'progress',r.progress,'message',COALESCE(r.error,r.progress_message),'started_at',r.created_at),r.updated_at
    FROM blind_checks b CROSS JOIN LATERAL (SELECT * FROM blind_fixes WHERE check_id=b.id ORDER BY created_at DESC LIMIT 1) r
    WHERE b.tenant_id=$1 AND b.project_id=$2
  UNION ALL
  SELECT jsonb_build_object('task_id',id,'type','rejection-extract','status',extraction_status,'progress',extraction_progress,'message',COALESCE(extraction_error,extraction_message)),updated_at
    FROM rejection_checks WHERE tenant_id=$1 AND project_id=$2 AND extraction_status!='pending'
  UNION ALL
  SELECT jsonb_build_object('task_id',r.id,'type',CASE WHEN r.kind='rejection' THEN 'rejection-check' ELSE 'rejection-'||r.kind END,'status',r.status,'progress',r.progress,'message',COALESCE(r.error,r.message),'started_at',r.started_at),r.updated_at
    FROM rejection_checks b JOIN rejection_runs r ON r.check_id=b.id WHERE b.tenant_id=$1 AND b.project_id=$2 AND r.status!='pending'
  UNION ALL
  SELECT jsonb_build_object('task_id',r.id,'type','duplicate-check','status',r.status,'progress',r.progress,'message',COALESCE(r.error,r.message),'started_at',r.started_at),r.updated_at
    FROM duplicate_checks b JOIN duplicate_analyses r ON r.check_id=b.id WHERE b.tenant_id=$1 AND b.project_id=$2 AND r.status!='pending'
  UNION ALL
  SELECT jsonb_build_object('task_id',id,'type','ai-evaluation','status',status,'message',error_message,'started_at',created_at),created_at
    FROM bid_evaluations WHERE tenant_id=$1 AND project_id=$2 AND (status IN ('pending','running') OR $3)
)
SELECT task->>'task_id', task->>'type', task->>'status',
       CASE WHEN jsonb_typeof(task->'progress') = 'number'
            THEN greatest(0, least(100, (task->>'progress')::numeric))::int END,
       COALESCE(task #>> '{stats,adjustment,phase}',task #>> '{progress_detail,phase}', task #>> '{stats,content,phase}', ''),
       CASE WHEN jsonb_typeof(task #> '{progress_detail,phase_progress}') = 'number'
              AND task #> '{progress_detail,indeterminate}' IS DISTINCT FROM 'true'::jsonb
            THEN greatest(0, least(100, (task #>> '{progress_detail,phase_progress}')::numeric))::int END,
       left(COALESCE(NULLIF(task->>'error',''),task->>'message',task->'logs'->>-1,''),180),
       COALESCE(task->>'started_at',''),
       CASE WHEN task#>>'{consistencyFix,batch}'='true' THEN 'batch' WHEN task?'consistencyFix' THEN 'single' ELSE '' END
FROM workflow_tasks
WHERE COALESCE(task->>'task_id', '') <> '' AND COALESCE(task->>'type', '') <> ''
  AND ((NOT $3 AND task->>'status' IN ('running', 'pausing', 'paused', 'waiting', 'pending')) OR ($3 AND task->>'status' IN ('success','error','interrupted','canceled')))
ORDER BY CASE task->>'status' WHEN 'paused' THEN 1 ELSE 0 END, updated_at DESC, task->>'task_id' LIMIT 50`, tenant, project, history)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ProjectTaskStatus, 0)
	for rows.Next() {
		var item ProjectTaskStatus
		if err := rows.Scan(&item.ID, &item.Type, &item.Status, &item.Progress, &item.Phase, &item.PhaseProgress, &item.Message, &item.StartedAt, &item.Fix); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
