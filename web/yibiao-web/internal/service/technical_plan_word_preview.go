package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patrick/yibiao-web/internal/store"
)

// ReadSectionPreviewContent reads the persisted body of a single outline node.
func (s *TechnicalPlanService) ReadSectionPreviewContent(ctx context.Context, tenantID, projectID, sectionID string) (string, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return "", err
	}

	node, err := s.findPreviewNode(ctx, tid, pid, sectionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(node.Content) != "" {
		return node.Content, nil
	}

	// Older runs recorded body content in the project metadata.
	raw, err := s.q.GetTechnicalPlanExtra(ctx, store.GetTechnicalPlanExtraParams{TenantID: tid, ProjectID: pid})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var extra struct {
		Sections map[string]json.RawMessage `json:"contentGenerationSections"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &extra) == nil {
		for _, id := range []string{node.ExternalID, node.NodeID.String()} {
			var section struct {
				Content string `json:"content"`
			}
			if id != "" && json.Unmarshal(extra.Sections[id], &section) == nil && strings.TrimSpace(section.Content) != "" {
				return section.Content, nil
			}
		}
	}
	return "", nil
}

// SelectedPreviewTemplate returns the project's current Word template without loading its document.
func (s *TechnicalPlanService) SelectedPreviewTemplate(ctx context.Context, tenantID, projectID string) (string, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return "", err
	}
	config, err := s.q.GetGenerationConfig(ctx, store.GetGenerationConfigParams{TenantID: tid, ProjectID: pid})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return config.ExportTemplateID, err
}

func (s *TechnicalPlanService) findPreviewNode(ctx context.Context, tenantID, projectID uuid.UUID, sectionID string) (store.TechnicalPlanOutlineNode, error) {
	params := store.GetOutlineNodeParams{TenantID: tenantID, ProjectID: projectID}
	if id, err := uuid.Parse(sectionID); err == nil {
		params.NodeID = id
		node, err := s.q.GetOutlineNode(ctx, params)
		if !errors.Is(err, pgx.ErrNoRows) {
			return node, err
		}
	}
	id, err := s.q.FindOutlineNodeByExternalID(ctx, store.FindOutlineNodeByExternalIDParams{
		TenantID: tenantID, ProjectID: projectID, ExternalID: sectionID,
	})
	if err != nil {
		return store.TechnicalPlanOutlineNode{}, err
	}
	params.NodeID = id
	return s.q.GetOutlineNode(ctx, params)
}
