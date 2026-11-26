package service

import (
	"context"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/store"
)

type BusinessTemplateExport struct {
	Document           []byte
	AssetID            string
	Chapters           []businesstemplate.Chapter
	RulePageReferences map[string]bool
	SignatureFieldIDs  []string
	IdleListFieldIDs   []string
}

// BusinessTemplateForExport returns the current document and the chapter ranges
// that still match this outline and its tender source.
func (s *TechnicalPlanService) BusinessTemplateForExport(ctx context.Context, tenantID, projectID string, state *PlanState) (*BusinessTemplateExport, error) {
	if !state.BidTemplateExists {
		return nil, nil
	}
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	extra, err := s.q.GetTechnicalPlanExtra(ctx, store.GetTechnicalPlanExtraParams{TenantID: tid, ProjectID: pid})
	if err != nil {
		return nil, err
	}
	snapshot := decodeBusinessTemplate(extra, state)
	if snapshot == nil {
		return nil, ErrBusinessTemplateChanged
	}
	return businessTemplateForDocument(snapshot, nil), nil
}

func businessTemplateForDocument(snapshot *businessTemplateSnapshot, data []byte) *BusinessTemplateExport {
	references := businesstemplate.ReferencedRuleNodes(snapshot.RuleTables)
	for id := range businesstemplate.ReferencedBusinessValueNodes(snapshot.Values) {
		references[id] = true
	}
	for id := range snapshot.AppendixReferences {
		references[id] = true
	}
	var signatureFieldIDs []string
	for _, field := range snapshot.Fields.Fields {
		if field.Signature {
			signatureFieldIDs = append(signatureFieldIDs, field.ID)
		}
	}
	return &BusinessTemplateExport{
		Document: data, AssetID: snapshot.CurrentID, Chapters: snapshot.Fields.Chapters, RulePageReferences: references,
		SignatureFieldIDs: signatureFieldIDs, IdleListFieldIDs: snapshot.idleListFieldIDs(),
	}
}

func (snapshot *businessTemplateSnapshot) idleListFieldIDs() []string {
	return businesstemplate.IdleListFields(snapshot.Fields.Fields, snapshot.Values, snapshot.Selections, snapshot.Attachments)
}
