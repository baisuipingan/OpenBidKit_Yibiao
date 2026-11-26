package service

import (
	"context"
	"time"

	"github.com/google/uuid"
)

const businessReviewDelaySeconds = 8

type BusinessAutoConfirmation struct {
	TenantID  string
	ProjectID string
	BusinessContentReview
}

const businessReviewEligible = `
m.extra #>> '{contentGenerationTask,task_id}' = m.extra #>> '{businessContentReview,task_id}'
AND m.extra #>> '{contentGenerationTask,status}' IN ('running', 'success')
AND m.extra #>> '{businessContentReview,status}' = 'reviewing'
AND m.extra #>> '{businessContentReview,base_id}' = m.extra #>> '{businessTemplate,baseId}'
AND COALESCE(m.extra #>> '{businessContentReview,auto_suppressed}', '') <> 'true'
AND m.extra #>> '{businessContentReview,owner_id}' <> ''
AND EXISTS (SELECT 1 FROM tenant_settings s WHERE s.tenant_id = m.tenant_id AND s.extra->'agent_auto_answer_enabled' = 'true'::jsonb)
AND EXISTS (SELECT 1 FROM projects p WHERE p.id = m.project_id AND p.tenant_id = m.tenant_id AND p.deleted_at IS NULL)
AND EXISTS (SELECT 1 FROM users u WHERE u.id::text = m.extra #>> '{businessContentReview,owner_id}'
  AND u.tenant_id = m.tenant_id AND u.status = 'active')`

// RefreshBusinessAutoConfirmations adjusts deadlines when a review or its settings change.
func (s *TechnicalPlanService) RefreshBusinessAutoConfirmations(ctx context.Context) ([]BusinessAutoConfirmation, error) {
	rows, err := s.pool.Query(ctx, `
WITH candidates AS (
  SELECT m.tenant_id, m.project_id, m.extra->'businessContentReview' AS review,
         (`+businessReviewEligible+`) IS TRUE AS eligible
  FROM technical_plan_meta m
  WHERE m.extra->'businessContentReview'->>'status' = 'reviewing'
     OR m.extra->'businessContentReview' ? 'auto_answer_at'
)
UPDATE technical_plan_meta m
SET extra = CASE WHEN c.eligible THEN jsonb_set(m.extra, '{businessContentReview,auto_answer_at}',
                    to_jsonb(clock_timestamp() + make_interval(secs => $1::double precision)))
               ELSE m.extra #- '{businessContentReview,auto_answer_at}' END
FROM candidates c
WHERE m.tenant_id = c.tenant_id AND m.project_id = c.project_id
  AND m.extra->'businessContentReview' = c.review
  AND c.eligible <> (c.review ? 'auto_answer_at')
RETURNING m.tenant_id::text, m.project_id::text,
          m.extra #>> '{businessContentReview,task_id}', m.extra #>> '{businessContentReview,base_id}',
          coalesce(m.extra #>> '{businessContentReview,owner_id}', '')`, businessReviewDelaySeconds)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var changed []BusinessAutoConfirmation
	for rows.Next() {
		var entry BusinessAutoConfirmation
		if err := rows.Scan(&entry.TenantID, &entry.ProjectID, &entry.TaskID, &entry.BaseID, &entry.OwnerID); err != nil {
			return nil, err
		}
		changed = append(changed, entry)
	}
	return changed, rows.Err()
}

func (s *TechnicalPlanService) DueBusinessAutoConfirmations(ctx context.Context) ([]BusinessAutoConfirmation, error) {
	rows, err := s.pool.Query(ctx, `
SELECT m.tenant_id::text, m.project_id::text,
       m.extra #>> '{businessContentReview,task_id}', m.extra #>> '{businessContentReview,base_id}',
       m.extra #>> '{businessContentReview,owner_id}', (m.extra #>> '{businessContentReview,auto_answer_at}')::timestamptz
FROM technical_plan_meta m
WHERE m.extra->'businessContentReview' ? 'auto_answer_at'
  AND (m.extra #>> '{businessContentReview,auto_answer_at}')::timestamptz <= clock_timestamp()
  AND `+businessReviewEligible+`
ORDER BY (m.extra #>> '{businessContentReview,auto_answer_at}')::timestamptz
LIMIT 16`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var due []BusinessAutoConfirmation
	for rows.Next() {
		var entry BusinessAutoConfirmation
		var deadline time.Time
		if err := rows.Scan(&entry.TenantID, &entry.ProjectID, &entry.TaskID, &entry.BaseID, &entry.OwnerID, &deadline); err != nil {
			return nil, err
		}
		entry.AutoAnswerAt = &deadline
		due = append(due, entry)
	}
	return due, rows.Err()
}

func (s *TechnicalPlanService) SuppressBusinessReviewAutoConfirmation(ctx context.Context, tenantID, projectID, taskID string) (bool, error) {
	return s.suppressBusinessReviewAutoConfirmation(ctx, tenantID, projectID, taskID, nil)
}

func (s *TechnicalPlanService) ExpireBusinessAutoConfirmation(ctx context.Context, entry BusinessAutoConfirmation) (bool, error) {
	return s.suppressBusinessReviewAutoConfirmation(ctx, entry.TenantID, entry.ProjectID, entry.TaskID, entry.AutoAnswerAt)
}

func (s *TechnicalPlanService) suppressBusinessReviewAutoConfirmation(ctx context.Context, tenantID, projectID, taskID string, deadline *time.Time) (bool, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return false, err
	}
	if err = uuid.Validate(taskID); err != nil {
		return false, err
	}
	result, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta m
SET extra = jsonb_set(extra #- '{businessContentReview,auto_answer_at}', '{businessContentReview,auto_suppressed}', 'true')
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{businessContentReview,task_id}' = $3
  AND extra #>> '{businessContentReview,status}' = 'reviewing'
  AND extra #>> '{contentGenerationTask,task_id}' = $3
  AND COALESCE(extra #>> '{businessContentReview,auto_suppressed}', '') <> 'true'
  AND ($4::timestamptz IS NULL OR (extra #>> '{businessContentReview,auto_answer_at}')::timestamptz = $4)
  AND EXISTS (SELECT 1 FROM projects p WHERE p.id = m.project_id AND p.tenant_id = m.tenant_id AND p.deleted_at IS NULL)
`, tid, pid, taskID, deadline)
	return err == nil && result.RowsAffected() == 1, err
}
