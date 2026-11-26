package service

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/jackc/pgx/v5"

	"github.com/patrick/yibiao-web/internal/service/agent/globalfacts"
	"github.com/patrick/yibiao-web/internal/store"
)

var ErrGlobalFactsAdjustmentStale = errors.New("招标范围、目录或全局事实已变化，请重新发起调整")

func HasGeneratedTechnicalContent(state *PlanState) bool {
	for _, node := range state.Outline {
		if node.Content != "" {
			return true
		}
	}
	for _, raw := range state.ContentGenerationSections {
		if section, ok := raw.(map[string]any); ok {
			if content, _ := section["content"].(string); content != "" || section["status"] == "success" {
				return true
			}
		}
	}
	return len(state.ContentGenerationPlans) > 0
}

// BeginGlobalFactsAdjustment leaves the current results visible while the Agent runs.
func (s *TechnicalPlanService) BeginGlobalFactsAdjustment(ctx context.Context, tenantID, projectID string, current []any, task map[string]any) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	prior, err := json.Marshal(current)
	if err != nil {
		return err
	}
	body, err := json.Marshal(task)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{globalFactsAdjustmentTask}', $4::jsonb, true), updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND extra->'globalFacts' = $3::jsonb`,
		tid, pid, prior, body)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrGlobalFactsAdjustmentStale
	}
	return err
}

// FailGlobalFactsAdjustment records only the status, retaining the saved facts and body.
func (s *TechnicalPlanService) FailGlobalFactsAdjustment(ctx context.Context, tenantID, projectID, taskID string, task map[string]any) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	body, err := json.Marshal(task)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{globalFactsAdjustmentTask}', $4::jsonb, true), updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{globalFactsAdjustmentTask,task_id}' = $3
  AND extra #>> '{globalFactsAdjustmentTask,status}' = 'running'`,
		tid, pid, taskID, body)
	return err
}

// CompleteGlobalFactsAdjustment applies the validated Agent result and clears
// dependent body generation in the same transaction.
func (s *TechnicalPlanService) CompleteGlobalFactsAdjustment(
	ctx context.Context, tenantID, projectID, taskID string, before *PlanState, groups []globalfacts.Group, task map[string]any,
) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	updated := globalfacts.GroupsToAny(groups)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT project_id FROM technical_plan_meta WHERE tenant_id = $1 AND project_id = $2 FOR UPDATE`, tid, pid); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT node_id FROM technical_plan_outline_nodes WHERE tenant_id = $1 AND project_id = $2 ORDER BY node_id FOR UPDATE`, tid, pid); err != nil {
			return err
		}
		q := s.q.WithTx(tx)
		meta, err := q.GetTechnicalPlanMeta(ctx, store.GetTechnicalPlanMetaParams{TenantID: tid, ProjectID: pid})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGlobalFactsAdjustmentStale
		}
		if err != nil {
			return err
		}
		cfg, err := q.GetGenerationConfig(ctx, store.GetGenerationConfigParams{TenantID: tid, ProjectID: pid})
		if err != nil {
			return err
		}
		nodes, err := q.ListOutlineNodes(ctx, store.ListOutlineNodesParams{TenantID: tid, ProjectID: pid})
		if err != nil {
			return err
		}
		current := toPlanState(meta, nodes, nil, cfg)
		if current.GlobalFactsAdjustmentTask["task_id"] != taskID ||
			!reflect.DeepEqual(current.GlobalFacts, before.GlobalFacts) ||
			!reflect.DeepEqual(current.Outline, before.Outline) ||
			current.TenderFile == nil || before.TenderFile == nil ||
			current.TenderFile.ContentHash != before.TenderFile.ContentHash ||
			current.TenderFile.OriginalContentHash != before.TenderFile.OriginalContentHash ||
			current.SelectedSectionID != before.SelectedSectionID ||
			!reflect.DeepEqual(current.ContentGenerationTask, before.ContentGenerationTask) ||
			!reflect.DeepEqual(current.ContentGenerationSections, before.ContentGenerationSections) ||
			!reflect.DeepEqual(current.ContentGenerationPlans, before.ContentGenerationPlans) {
			return ErrGlobalFactsAdjustmentStale
		}

		changed := !reflect.DeepEqual(before.GlobalFacts, updated)
		if changed {
			if _, err := tx.Exec(ctx, `
UPDATE technical_plan_outline_nodes SET content = '', updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND content <> ''`, tid, pid); err != nil {
				return err
			}
			if err := q.DeleteContentSectionsByProject(ctx, store.DeleteContentSectionsByProjectParams{TenantID: tid, ProjectID: pid}); err != nil {
				return err
			}
		}
		factsJSON, err := json.Marshal(updated)
		if err != nil {
			return err
		}
		taskJSON, err := json.Marshal(task)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(jsonb_set(
        CASE WHEN $5 THEN extra - ARRAY['contentGenerationTask','contentGenerationSections','contentGenerationPlans','contentGenerationRuntime'] ELSE extra END,
        '{globalFacts}', $3::jsonb, true), '{globalFactsAdjustmentTask}', $4::jsonb, true),
    content_generation_runtime = CASE WHEN $5 THEN NULL ELSE content_generation_runtime END, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2`,
			tid, pid, factsJSON, taskJSON, changed)
		return err
	})
}
