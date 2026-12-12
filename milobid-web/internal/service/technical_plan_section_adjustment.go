package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/image"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/store"
)

var ErrSectionAdjustmentStale = errors.New("小节正文或项目材料已变化，请重新发起调整")
var ErrSectionAdjustmentUnavailable = errors.New("请选择已有正文的 AI 生成小节")

type SectionAdjustmentInput struct {
	ID, Title, Description, Content string
	plan                            *PlanState
}

func (s *TechnicalPlanService) SectionAdjustmentInput(ctx context.Context, tenantID, projectID, sectionID string, state *PlanState) (SectionAdjustmentInput, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return SectionAdjustmentInput{}, err
	}
	node, err := s.findPreviewNode(ctx, tid, pid, sectionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SectionAdjustmentInput{}, ErrSectionAdjustmentUnavailable
	}
	if err != nil {
		return SectionAdjustmentInput{}, err
	}
	id := node.NodeID.String()
	fromState := sectionAdjustmentInput(state, id)
	if fromState == nil {
		return SectionAdjustmentInput{}, ErrSectionAdjustmentUnavailable
	}
	if strings.TrimSpace(fromState.Content) == "" {
		return SectionAdjustmentInput{}, ErrSectionAdjustmentUnavailable
	}
	return *fromState, nil
}

func sectionAdjustmentInput(state *PlanState, id string) *SectionAdjustmentInput {
	var input *SectionAdjustmentInput
	var externalID string
	for _, node := range state.Outline {
		if node.ParentNodeID != nil && *node.ParentNodeID == id {
			return nil
		}
		if node.NodeID == id {
			if node.ContentMode != nil && *node.ContentMode != "" &&
				*node.ContentMode != "ai-generate" && *node.ContentMode != "technical" {
				return nil
			}
			externalID = node.ExternalID
			input = &SectionAdjustmentInput{ID: id, Title: node.Title, Description: node.Description, Content: node.Content, plan: state}
		}
	}
	if input != nil && strings.TrimSpace(input.Content) == "" {
		input.Content = sectionContentFromSnapshot(state, id)
		if strings.TrimSpace(input.Content) == "" && externalID != "" {
			input.Content = sectionContentFromSnapshot(state, externalID)
		}
	}
	return input
}

func sectionContentFromSnapshot(state *PlanState, id string) string {
	section, _ := state.ContentGenerationSections[id].(map[string]any)
	text, _ := section["content"].(string)
	return text
}

func (s *TechnicalPlanService) SaveSectionAdjustmentTask(ctx context.Context, tenantID, projectID, expectedTask string, task map[string]any) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(task)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{sectionAdjustmentTask}', $4::jsonb, true), updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
AND ($3 = '' OR (extra #>> '{sectionAdjustmentTask,task_id}' = $3
    AND extra #>> '{sectionAdjustmentTask,status}' = 'running'))`, tid, pid, expectedTask, raw)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrSectionAdjustmentStale
	}
	return err
}

type SectionAdjustmentCandidate struct {
	body    content.NormalizedSectionBody
	figures map[string]*image.RenderedFigure
}

// PrepareSectionAdjustment validates the revised body before rendering referenced new figures.
func PrepareSectionAdjustment(ctx context.Context, root *os.Root, current string, renderer *image.Service, scope storage.Scope, taskID string, kinds map[string]bool, limit int, checkHTMLLayout bool) (*SectionAdjustmentCandidate, error) {
	manifest, err := content.ReadSectionAdjustmentFigures(root)
	if err != nil {
		return nil, err
	}
	inputs, err := documentFigureReferences(manifest)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(inputs))
	for ref := range inputs {
		allowed[ref] = true
	}
	body, err := content.ReadSectionAdjustment(root, current, allowed)
	if err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		return &SectionAdjustmentCandidate{body: body}, nil
	}
	used := make(map[string]bool, len(inputs))
	for _, ref := range openxml.RestrictedBodyAssetReferences(body.Content) {
		if allowed[ref] {
			used[ref] = true
		}
	}
	if len(used) != len(inputs) {
		return nil, errors.New("小节配图清单包含正文未引用的新增配图")
	}
	names, figures, err := renderAdjustmentFigures(ctx, renderer, scope, taskID, inputs, kinds, limit, checkHTMLLayout)
	if err != nil {
		return nil, err
	}
	body.Content, err = openxml.RenameRestrictedBodyAssets(body.Content, names)
	if err != nil {
		return nil, err
	}
	return &SectionAdjustmentCandidate{body: body, figures: figures}, nil
}

// ApplySectionAdjustment commits the target section and its new asset records together.
func (s *TechnicalPlanService) ApplySectionAdjustment(ctx context.Context, tenantID, projectID, owner, taskID string, before SectionAdjustmentInput, candidate *SectionAdjustmentCandidate, task map[string]any) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	assets, removeNewObjects := s.artifacts.WithTrackedTx(tx)
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if tx.Rollback(cleanupCtx) == nil {
			removeNewObjects(cleanupCtx)
		}
	}()
	err = func() error {
		if _, err := tx.Exec(ctx, `SELECT project_id FROM technical_plan_meta WHERE tenant_id = $1 AND project_id = $2 FOR UPDATE`, tid, pid); err != nil {
			return err
		}
		nodeID := uuid.MustParse(before.ID)
		if _, err := tx.Exec(ctx, `SELECT node_id FROM technical_plan_outline_nodes WHERE tenant_id = $1 AND project_id = $2 AND node_id = $3 FOR UPDATE`, tid, pid, nodeID); err != nil {
			return err
		}
		q := s.q.WithTx(tx)
		meta, err := q.GetTechnicalPlanMeta(ctx, store.GetTechnicalPlanMetaParams{TenantID: tid, ProjectID: pid})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSectionAdjustmentStale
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
		state := toPlanState(meta, nodes, nil, cfg)
		current := sectionAdjustmentInput(state, before.ID)
		if current == nil || state.SectionAdjustmentTask["task_id"] != taskID ||
			state.SectionAdjustmentTask["status"] != "running" {
			return ErrSectionAdjustmentStale
		}
		if current.Title != before.Title || current.Description != before.Description || current.Content != before.Content ||
			state.TenderFile == nil || before.plan.TenderFile == nil ||
			state.TenderFile.ContentHash != before.plan.TenderFile.ContentHash ||
			state.TenderFile.OriginalContentHash != before.plan.TenderFile.OriginalContentHash ||
			state.SelectedSectionID != before.plan.SelectedSectionID ||
			!reflect.DeepEqual(state.GlobalFacts, before.plan.GlobalFacts) ||
			(len(candidate.figures) > 0 && !reflect.DeepEqual(state.ContentGenerationOptions, before.plan.ContentGenerationOptions)) ||
			!reflect.DeepEqual(state.ContentGenerationTask, before.plan.ContentGenerationTask) {
			return ErrSectionAdjustmentStale
		}
		body := candidate.body
		if err := q.UpdateOutlineNodeContent(ctx, store.UpdateOutlineNodeContentParams{ProjectID: pid, NodeID: nodeID, Content: body.Content}); err != nil {
			return err
		}
		if err := q.UpsertContentSection(ctx, store.UpsertContentSectionParams{TenantID: tid, ProjectID: pid, NodeID: nodeID, Status: "success"}); err != nil {
			return err
		}
		section, _ := json.Marshal(map[string]any{
			"id": before.ID, "title": before.Title, "status": "success",
			"content": content.SectionPreview(body.Content, body.Text), "words": body.Words,
		})
		if task["consistencyFix"] != nil {
			next := append([]OutlineNode(nil), state.Outline...)
			for i := range next {
				if next[i].NodeID == before.ID {
					next[i].Content = body.Content
				}
			}
			records, _ := json.Marshal(reviewFix(state, next, task))
			if _, err := tx.Exec(ctx, `UPDATE technical_plan_meta SET extra=jsonb_set(extra,'{resolvedConsistencyIssues}',$3::jsonb) WHERE tenant_id=$1 AND project_id=$2`, tid, pid, records); err != nil {
				return err
			}
		}
		taskJSON, err := json.Marshal(task)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(jsonb_set(extra, '{sectionAdjustmentTask}', $3::jsonb, true),
  '{contentGenerationSections}', COALESCE(extra->'contentGenerationSections','{}'::jsonb) || jsonb_build_object($4::text,$5::jsonb), true),
  updated_at = now()
WHERE tenant_id = $1 AND project_id = $2`, tid, pid, taskJSON, before.ID, section); err != nil {
			return err
		}
		scope := storage.Scope{TenantID: tenantID, ProjectID: projectID}
		return saveAdjustmentFigures(ctx, assets, scope, owner, taskID, candidate.figures)
	}()
	if err != nil {
		return err
	}
	err = tx.Commit(ctx)
	if errors.Is(err, pgx.ErrTxCommitRollback) {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		removeNewObjects(cleanupCtx)
	}
	return err
}
