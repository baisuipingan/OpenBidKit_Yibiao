package service

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/patrick/yibiao-web/internal/service/agent/outline"
	"github.com/patrick/yibiao-web/internal/store"
)

var ErrOutlineAdjustmentStale = errors.New("招标范围或目录已变化，请重新发起目录调整")

// OutlineAdjustmentInput is the current hierarchy, without generated body.
func OutlineAdjustmentInput(state *PlanState) []*outline.AdjustmentNode {
	nodes := make(map[string]OutlineNode, len(state.Outline))
	for _, node := range state.Outline {
		nodes[node.NodeID] = node
	}
	var collect func([]OutlineItem) []*outline.AdjustmentNode
	collect = func(items []OutlineItem) []*outline.AdjustmentNode {
		var output []*outline.AdjustmentNode
		for _, item := range items {
			node := &outline.AdjustmentNode{ID: item.ID, Title: item.Title, Description: item.Description}
			row := nodes[item.ID]
			if len(item.Children) > 0 {
				node.Children = collect(item.Children)
			} else {
				node.ContentMode = item.ContentMode
				switch node.ContentMode {
				case "", "technical":
					node.ContentMode = "ai-generate"
				case "business":
					node.ContentMode = "template-fill"
				}
				if row.RuleBasis != nil {
					node.RuleBasis = *row.RuleBasis
				}
			}
			output = append(output, node)
		}
		return output
	}
	return collect(state.OutlineData.Outline)
}

func (s *TechnicalPlanService) BeginOutlineAdjustment(ctx context.Context, tenantID, projectID string, task map[string]any) error {
	return s.setOutlineAdjustmentTask(ctx, tenantID, projectID, "", task)
}

func (s *TechnicalPlanService) FailOutlineAdjustment(ctx context.Context, tenantID, projectID, taskID string, task map[string]any) error {
	return s.setOutlineAdjustmentTask(ctx, tenantID, projectID, taskID, task)
}

func (s *TechnicalPlanService) setOutlineAdjustmentTask(ctx context.Context, tenantID, projectID, taskID string, task map[string]any) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	body, err := json.Marshal(task)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{outlineAdjustmentTask}', $4::jsonb, true), updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
    AND ($3 = '' OR (extra #>> '{outlineAdjustmentTask,task_id}' = $3
                     AND extra #>> '{outlineAdjustmentTask,status}' = 'running'))`,
		tid, pid, taskID, body)
	if err == nil && taskID == "" && tag.RowsAffected() != 1 {
		return ErrOutlineAdjustmentStale
	}
	return err
}

// CompleteOutlineAdjustment applies a validated outline and invalidates its
// dependent body and business template in one transaction.
func (s *TechnicalPlanService) CompleteOutlineAdjustment(
	ctx context.Context, tenantID, projectID, taskID string, before *PlanState, nodes []*outline.AdjustmentNode, task map[string]any,
) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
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
			return ErrOutlineAdjustmentStale
		}
		if err != nil {
			return err
		}
		cfg, err := q.GetGenerationConfig(ctx, store.GetGenerationConfigParams{TenantID: tid, ProjectID: pid})
		if err != nil {
			return err
		}
		oldRows, err := q.ListOutlineNodes(ctx, store.ListOutlineNodesParams{TenantID: tid, ProjectID: pid})
		if err != nil {
			return err
		}
		var extra struct {
			Task map[string]any `json:"outlineAdjustmentTask"`
		}
		_ = json.Unmarshal(meta.Extra, &extra)
		current := toPlanState(meta, oldRows, nil, cfg)
		if extra.Task["task_id"] != taskID || !reflect.DeepEqual(current.Outline, before.Outline) ||
			current.TenderFile == nil || before.TenderFile == nil ||
			current.TenderFile.ContentHash != before.TenderFile.ContentHash ||
			current.TenderFile.OriginalContentHash != before.TenderFile.OriginalContentHash ||
			current.SelectedSectionID != before.SelectedSectionID ||
			!reflect.DeepEqual(current.ContentGenerationTask, before.ContentGenerationTask) ||
			current.BidTemplateExists != before.BidTemplateExists {
			return ErrOutlineAdjustmentStale
		}
		changed := !reflect.DeepEqual(OutlineAdjustmentInput(before), nodes)
		if changed {
			if err := applyOutlineAdjustmentNodes(ctx, tx, q, tid, pid, oldRows, nodes); err != nil {
				return err
			}
		}
		taskJSON, err := json.Marshal(task)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(
        CASE WHEN $4 THEN extra - ARRAY['contentGenerationTask','contentGenerationSections','contentGenerationPlans','contentGenerationRuntime','businessTemplate']
             ELSE extra END,
        '{outlineAdjustmentTask}', $3::jsonb, true),
    content_generation_runtime = CASE WHEN $4 THEN NULL ELSE content_generation_runtime END, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2`, tid, pid, taskJSON, changed)
		return err
	})
}

func applyOutlineAdjustmentNodes(ctx context.Context, tx pgx.Tx, q *store.Queries, tenant, project uuid.UUID, oldRows []store.TechnicalPlanOutlineNode, next []*outline.AdjustmentNode) error {
	rows := make(map[uuid.UUID]store.TechnicalPlanOutlineNode, len(oldRows))
	for _, row := range oldRows {
		rows[row.NodeID] = row
	}
	var keep []uuid.UUID
	var apply func([]*outline.AdjustmentNode, *uuid.UUID, int32) error
	apply = func(nodes []*outline.AdjustmentNode, parent *uuid.UUID, level int32) error {
		for index, node := range nodes {
			id, err := uuid.Parse(node.ID)
			if err != nil {
				return err
			}
			mode := pgtype.Text{String: node.ContentMode, Valid: node.ContentMode != ""}
			basis := pgtype.Text{String: node.RuleBasis, Valid: node.RuleBasis != ""}
			note := pgtype.Text{String: node.ModeNote, Valid: node.ModeNote != ""}
			if before, ok := rows[id]; ok {
				if !note.Valid && node.ContentMode == before.ContentMode.String {
					note = before.ContentModeNote
				}
				if _, err := tx.Exec(ctx, `
UPDATE technical_plan_outline_nodes SET parent_node_id = $4, sort_order = $5, level = $6,
    title = $7, description = $8, content_mode = $9, rule_basis = $10, content_mode_note = $11,
    content = '', updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND node_id = $3`,
					tenant, project, id, parent, index, level, node.Title, node.Description, mode, basis, note); err != nil {
					return err
				}
			} else {
				if err := q.InsertOutlineNode(ctx, store.InsertOutlineNodeParams{
					NodeID: id, ProjectID: project, TenantID: tenant, ParentNodeID: parent, SortOrder: int32(index),
					Level: level, Title: node.Title, Description: node.Description, ContentMode: mode, RuleBasis: basis, ExternalID: id.String(),
				}); err != nil {
					return err
				}
				if note.Valid {
					if _, err := tx.Exec(ctx, `UPDATE technical_plan_outline_nodes SET content_mode_note = $4 WHERE tenant_id = $1 AND project_id = $2 AND node_id = $3`, tenant, project, id, note); err != nil {
						return err
					}
				}
			}
			keep = append(keep, id)
			if err := apply(node.Children, &id, level+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := apply(next, nil, 1); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM technical_plan_outline_nodes WHERE tenant_id = $1 AND project_id = $2 AND NOT (node_id = ANY($3::uuid[]))`, tenant, project, keep); err != nil {
		return err
	}
	return q.DeleteContentSectionsByProject(ctx, store.DeleteContentSectionsByProjectParams{TenantID: tenant, ProjectID: project})
}
