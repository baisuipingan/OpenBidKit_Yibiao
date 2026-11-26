package service

import (
	"context"
	"errors"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/store"
)

func (s *TechnicalPlanService) businessReviewDraft(ctx context.Context, scope storage.Scope, state *PlanState) (*businessAutoFillDraft, error) {
	if state.BusinessContentReview == nil {
		return nil, nil
	}
	tenant, project, err := s.resolve(scope.TenantID, scope.ProjectID)
	if err != nil {
		return nil, err
	}
	extra, err := s.q.GetTechnicalPlanExtra(ctx, store.GetTechnicalPlanExtraParams{TenantID: tenant, ProjectID: project})
	if err != nil {
		return nil, err
	}
	return decodeBusinessAutoFillDraft(extra, state), nil
}

func businessReviewNumbers(outline []businesstemplate.RuleOutlineNode) map[string]string {
	numbers := make(map[string]string, len(outline))
	for _, node := range outline {
		numbers[node.ID] = node.Number
	}
	return numbers
}

func expandBusinessReviewValues(values []BusinessReviewValue, units []businessFillUnit, outline []businesstemplate.RuleOutlineNode) ([]BusinessReviewValue, error) {
	byKey := make(map[string]businessFillUnit, len(units))
	for _, unit := range units {
		byKey[unit.Field.ID] = unit
	}
	specified := make(map[string]bool, len(values))
	for _, value := range values {
		if specified[value.Key] {
			return nil, errors.New("商务模版包含重复填写项")
		}
		specified[value.Key] = true
	}
	expanded := make([]BusinessReviewValue, 0, len(values))
	for _, input := range values {
		var err error
		input.Value, _, err = businesstemplate.BusinessValuePageReferences(input.Value, outline)
		if err != nil {
			return nil, err
		}
		expanded = append(expanded, input)
		if unit, exists := byKey[input.Key]; exists {
			for _, id := range unit.IDs[1:] {
				if !specified[id] {
					value := input
					value.Key = id
					expanded = append(expanded, value)
				}
			}
		}
	}
	return expanded, nil
}

type businessUnresolvedItem struct {
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

type businessFillSummary struct {
	fields, manual, filled int
	unresolved             []businessUnresolvedItem
}

func (summary businessFillSummary) apply(runtime map[string]any) {
	runtime["field_count"] = summary.fields
	runtime["filled_count"] = summary.filled
	runtime["manual_count"] = summary.manual
	runtime["unresolved"] = summary.unresolved
}

func businessFillCounts(snapshot *businessTemplateSnapshot, draft *businessAutoFillDraft, units []businessFillUnit) businessFillSummary {
	counts := businessFillSummary{unresolved: []businessUnresolvedItem{}}
	for _, unit := range units {
		field := unit.Field
		if field.Signature {
			continue
		}
		if field.FillBy == "manual" {
			counts.manual++
		} else {
			counts.fields++
		}
		value := confirmedBusinessValue(snapshot, unit.IDs)
		reason := snapshot.Unresolved[field.ID]
		if draft != nil {
			if suggested, ok := draft.Values[field.ID]; ok && !businessReviewValueFilled(value) {
				value = suggested
			}
			if unfilled, ok := draft.Unresolved[field.ID]; ok {
				reason = unfilled
			}
		}
		if businessReviewValueFilled(value) {
			counts.filled++
		} else if reason != "" {
			counts.unresolved = append(counts.unresolved, businessUnresolvedItem{Label: field.Name, Reason: reason})
		}
	}
	return counts
}
