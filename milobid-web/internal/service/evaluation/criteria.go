package evaluation

import (
	"context"
	"fmt"
	"math"

	"milobid-web/internal/service"
)

type jsonCaller func(ctx context.Context, systemPrompt, userPrompt string, dst any) error

// ExtractScoringCriteria uses the same technical scoring points as the project review.
func ExtractScoringCriteria(state *service.PlanState) ([]ScoringCriterion, float64, error) {
	if err := state.ValidateTechnicalScoring(); err != nil {
		return nil, 0, err
	}
	points := state.ReviewedTechnicalScoringPoints()
	if len(points) == 0 {
		return nil, 0, fmt.Errorf("未核对到有效的技术评分项，请先在工程项目中核对评分表")
	}
	criteria := make([]ScoringCriterion, 0, len(points))
	for _, point := range points {
		if point.Weight == nil {
			return nil, 0, fmt.Errorf("技术评分项「%s」未单列分值，请核对评标办法后再发起模拟评标", point.Title)
		}
		criteria = append(criteria, ScoringCriterion{Title: point.Title, Detail: point.Requirement, MaxScore: *point.Weight})
	}
	return criteria, sumMaxScores(criteria), nil
}

func sumMaxScores(criteria []ScoringCriterion) float64 {
	var total float64
	for _, c := range criteria {
		total += c.MaxScore
	}
	return round2(total)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
