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
	FillError       string     `json:"fill_error,omitempty"`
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
	if review.Status == "completed" {
		return
	}
	phase, status, message := "reviewing", "running", "等待确认商务模版字段值"
	switch review.Status {
	case "filling":
		phase, message = "filling", "正在根据招标文件和资信库填写商务字段"
	case "fill-paused":
		phase, status, message = "filling", "paused", "商务模版填写已暂停"
	case "fill-error":
		phase, status, message = "filling", "error", review.FillError
	case "paused":
		status, message = "paused", "商务模版填写已暂停"
	}
	if review.TechnicalStatus == "paused" && status == "running" {
		status, message = "paused", "商务模版填写已暂停"
	}
	state.ContentGenerationRuntime["business_fill"] = map[string]any{
		"phase": phase, "status": status, "field_count": fieldCount,
		"filled_count": filledCount, "manual_count": fieldCount, "unresolved": []any{},
		"error": review.FillError,
	}
	if phase == "reviewing" && status == "running" && review.AutoAnswerAt != nil {
		state.ContentGenerationRuntime["business_fill"].(map[string]any)["auto_answer_at"] = review.AutoAnswerAt
	}
	if review.TechnicalStatus == "success" {
		state.ContentGenerationTask["status"] = status
		state.ContentGenerationTask["progress"] = 95
		delete(state.ContentGenerationTask, "completed_at")
		state.ContentGenerationTask["message"] = message
		state.ContentGenerationTask["logs"] = []string{message}
		if status == "error" {
			state.ContentGenerationTask["error"] = message
		}
	}
}

func (s *TechnicalPlanService) SetBusinessContentReviewStatus(ctx context.Context, tenantID, projectID, taskID, previous, next string) error {
	return s.setBusinessContentReviewStatus(ctx, tenantID, projectID, taskID, previous, next, "")
}

func (s *TechnicalPlanService) FailBusinessAutoFill(ctx context.Context, tenantID, projectID, taskID, message string) error {
	return s.setBusinessContentReviewStatus(ctx, tenantID, projectID, taskID, "filling", "fill-error", message)
}

func (s *TechnicalPlanService) setBusinessContentReviewStatus(ctx context.Context, tenantID, projectID, taskID, previous, next, message string) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	result, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{businessContentReview}',
    ((extra->'businessContentReview') - ARRAY['auto_answer_at', 'fill_error']::text[]) ||
    jsonb_strip_nulls(jsonb_build_object('status', $5::text, 'fill_error', NULLIF($6::text, '')))), updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{contentGenerationTask,task_id}' = $3
  AND (extra #>> '{contentGenerationTask,status}' IN ('running', 'success')
       OR ($4 = 'filling' AND $5 = 'fill-paused'))
  AND extra #>> '{businessContentReview,task_id}' = $3
  AND extra #>> '{businessContentReview,base_id}' = extra #>> '{businessTemplate,baseId}'
  AND extra #>> '{businessContentReview,status}' = $4`, tid, pid, taskID, previous, next, message)
	if err == nil && result.RowsAffected() != 1 {
		return ErrBusinessReviewChanged
	}
	return err
}

func (s *TechnicalPlanService) RecoverBusinessAutoFill(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{businessContentReview,status}', '"fill-paused"'::jsonb)
WHERE extra #>> '{businessContentReview,status}' = 'filling'`)
	return err
}
