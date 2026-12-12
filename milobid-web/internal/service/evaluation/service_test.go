package evaluation

import (
	"testing"

	"milobid-web/internal/service"
)

func TestExtractScoringCriteriaFromStatePoints(t *testing.T) {
	state := &service.PlanState{
		ScoringPoints: []any{
			map[string]any{"title": "施工组织与重难点", "weight": 25.0, "requirement": "结合跨河与高压线给出措施"},
			map[string]any{"title": "工程质量保障体系", "weight": 15.0, "requirement": "包含质检流程和旁站制度"},
		},
	}
	criteria, totalWeight, err := ExtractScoringCriteria(state)
	if err != nil {
		t.Fatalf("ExtractScoringCriteria error: %v", err)
	}
	if len(criteria) != 2 || totalWeight != 40 {
		t.Fatalf("got %d criteria, totalWeight=%.2f", len(criteria), totalWeight)
	}
}

func TestExtractScoringCriteriaDeterministicTable(t *testing.T) {
	state := &service.PlanState{
		TechnicalScoring: service.DeriveTechnicalScoring(map[string]any{
			"scoringCriteria": map[string]any{
				"content": `## 技术评分（75 分）
| 序号 | 评分因素 | 分值 | 评分标准 |
| --- | --- | --- | --- |
| 1 | 总体施工部署 | 20分 | 结合现场工况部署合理 |
| 2 | 专项施工技术方案 | 30分 | 跨河桥梁与基坑参数完整 |
| 3 | 进度计划与工期保障 | 25分 | 关键线路明确，资源充足 |`,
			},
		}),
	}
	criteria, totalWeight, err := ExtractScoringCriteria(state)
	if err != nil {
		t.Fatalf("ExtractScoringCriteria error: %v", err)
	}
	if len(criteria) != 3 || totalWeight != 75 {
		t.Fatalf("got %+v, totalWeight=%.2f", criteria, totalWeight)
	}
}

func TestResolveMatchedSectionsPreventsHallucinations(t *testing.T) {
	all := []indexedSection{
		{SectionID: "11111111-1111-1111-1111-111111111111", Title: "跨河桥梁施工专项方案", Description: "钻孔灌注桩与钢栈桥"},
		{SectionID: "22222222-2222-2222-2222-222222222222", Title: "质量管理与保证体系", Description: "质量检查制度"},
	}
	valid := map[string]MatchedSection{
		all[0].SectionID: {SectionID: all[0].SectionID, SectionTitle: all[0].Title},
		all[1].SectionID: {SectionID: all[1].SectionID, SectionTitle: all[1].Title},
	}
	byExt := map[string]MatchedSection{}
	byTitle := map[string]MatchedSection{
		all[0].Title: valid[all[0].SectionID],
		all[1].Title: valid[all[1].SectionID],
	}

	resolved := resolveMatchedSections(
		[]MatchedSection{{SectionID: "fake-id-999", SectionTitle: "不存在的章节"}},
		ScoringCriterion{Title: "跨河桥梁施工技术", Detail: "钻孔灌注桩"},
		all, valid, byExt, byTitle,
	)
	if len(resolved) != 1 || resolved[0].SectionID != all[0].SectionID {
		t.Fatalf("expected fallback to real matching section, got %+v", resolved)
	}
}
