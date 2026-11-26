package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var ErrBusinessReviewChanged = errors.New("商务模版确认任务已变更")

// BusinessContentReview records the confirmation branch alongside the technical run.
type BusinessContentReview struct {
	TaskID          string     `json:"task_id"`
	BaseID          string     `json:"base_id"`
	Status          string     `json:"status"`
	OwnerID         string     `json:"owner_id,omitempty"`
	AutoAnswerAt    *time.Time `json:"auto_answer_at,omitempty"`
	Only            bool       `json:"only,omitempty"`
	TechnicalStatus string     `json:"-"`
}

func applyBusinessContentReview(state *PlanState, extra []byte, fieldCount, filledCount int) {
	var saved struct {
		Review *BusinessContentReview `json:"businessContentReview"`
	}
	if json.Unmarshal(extra, &saved) != nil || saved.Review == nil || saved.Review.TaskID != state.ContentGenerationTask["task_id"] || saved.Review.BaseID != state.BusinessTemplateBaseID {
		return
	}

	review := saved.Review
	review.TechnicalStatus, _ = state.ContentGenerationTask["status"].(string)
	state.BusinessContentReview = review
	if review.Status == "completed" || review.TechnicalStatus == "error" || review.TechnicalStatus == "interrupted" {
		return
	}
	status := "running"
	if review.Status == "paused" || review.TechnicalStatus == "paused" {
		status = "paused"
	}
	state.ContentGenerationTask["status"] = status
	if review.TechnicalStatus == "success" {
		state.ContentGenerationTask["progress"] = 95
		delete(state.ContentGenerationTask, "completed_at")
		message := "等待确认商务模版字段值"
		if status == "paused" {
			message = "商务模版填写已暂停"
		}
		state.ContentGenerationTask["message"] = message
		state.ContentGenerationTask["logs"] = []string{message}
	}
	state.ContentGenerationRuntime["business_fill"] = map[string]any{
		"phase": "reviewing", "status": status, "field_count": fieldCount,
		"filled_count": filledCount, "manual_count": fieldCount, "unresolved": []any{},
	}
	if status == "running" && review.AutoAnswerAt != nil {
		state.ContentGenerationRuntime["business_fill"].(map[string]any)["auto_answer_at"] = review.AutoAnswerAt
	}
}

func (s *TechnicalPlanService) SetBusinessContentReviewStatus(ctx context.Context, tenantID, projectID, taskID, previous, next string) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	result, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra #- '{businessContentReview,auto_answer_at}', '{businessContentReview,status}', to_jsonb($5::text)), updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{contentGenerationTask,task_id}' = $3
  AND extra #>> '{contentGenerationTask,status}' IN ('running', 'success')
  AND extra #>> '{businessContentReview,task_id}' = $3
  AND extra #>> '{businessContentReview,base_id}' = extra #>> '{businessTemplate,baseId}'
  AND extra #>> '{businessContentReview,status}' = $4`, tid, pid, taskID, previous, next)
	if err == nil && result.RowsAffected() != 1 {
		return ErrBusinessReviewChanged
	}
	return err
}
