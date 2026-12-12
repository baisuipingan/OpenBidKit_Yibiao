package variant

import (
	"strings"
	"testing"

	"milobid-web/internal/store"
)

func TestEstimatePagesFromWords(t *testing.T) {
	cases := []struct {
		words int
		want  int32
	}{
		{0, 0},
		{-10, 0},
		{100, 1},
		{650, 1},
		{6500, 10},
		{29250, 45},
	}
	for _, tc := range cases {
		if got := EstimatePagesFromWords(tc.words); got != tc.want {
			t.Errorf("EstimatePagesFromWords(%d) = %d, want %d", tc.words, got, tc.want)
		}
	}
}

func TestNormalizeStrategies(t *testing.T) {
	presets := normalizeStrategies(BatchGenerateRequest{Count: 15})
	if len(presets) != 15 {
		t.Fatalf("expected 15 presets without hard 10-doc cap, got %d", len(presets))
	}
	if presets[0].ModelPresetID != "" || presets[3].TargetPages != 45 {
		t.Fatalf("unexpected preset metadata: %+v", presets[0:4])
	}

	custom := normalizeStrategies(BatchGenerateRequest{
		Strategies: []StrategySpec{
			{Name: "", ModelPresetID: " preset-fast ", FocusPrompt: "  工期优先 ", TargetPages: -5},
			{Name: "自定义方案", ModelPresetID: "", FocusPrompt: "工艺量化", TargetPages: 80},
		},
	})
	if len(custom) != 2 {
		t.Fatalf("expected 2 custom strategies, got %d", len(custom))
	}
	if custom[0].Name != "候选方案 V1" || custom[0].ModelPresetID != "preset-fast" || custom[0].TargetPages != 0 {
		t.Fatalf("unexpected custom[0]: %+v", custom[0])
	}
	if custom[1].ModelPresetID != "" || custom[1].TargetPages != 80 {
		t.Fatalf("unexpected custom[1]: %+v", custom[1])
	}
}

func TestNormalizeVariantSectionBody(t *testing.T) {
	body, err := normalizeVariantSectionBody("```html\n<h3>总体部署</h3><p>投入施工机械12台套，日产混凝土800立方米。</p>\n```")
	if err != nil {
		t.Fatalf("normalize HTML body failed: %v", err)
	}
	if strings.Contains(body.Content, "<h3>") {
		t.Fatalf("expected <h3> to be converted to restricted tag, got %s", body.Content)
	}
	if !strings.Contains(body.Text, "投入施工机械12台套") {
		t.Fatalf("expected plain text content, got %q", body.Text)
	}

	plainBody, err := normalizeVariantSectionBody("# 施工工艺要点\n- 第一步：测量放线复核。\n- 第二步：基坑分段开挖与支护。")
	if err != nil {
		t.Fatalf("normalize markdown fallback failed: %v", err)
	}
	if !strings.Contains(plainBody.Content, "<p>") || plainBody.Words <= 0 {
		t.Fatalf("expected valid restricted HTML fallback with nonzero words, got %+v", plainBody)
	}

	if _, err := normalizeVariantSectionBody("   "); err == nil {
		t.Fatalf("expected error for empty content")
	}
}

func TestComputeSectionWordBudgetAndLeafIndices(t *testing.T) {
	if got := computeSectionWordBudget(50, store.TechnicalPlanGenerationConfig{}, 10); got != 3250 {
		t.Fatalf("expected 3250 words per leaf for 50 pages / 10 leaves, got %d", got)
	}
	if got := computeSectionWordBudget(0, store.TechnicalPlanGenerationConfig{MaximumWords: 20000}, 10); got != 2000 {
		t.Fatalf("expected 2000 words per leaf from MaximumWords, got %d", got)
	}
	if got := computeSectionWordBudget(0, store.TechnicalPlanGenerationConfig{}, 10); got != 1500 {
		t.Fatalf("expected 1500 unified default, got %d", got)
	}

	p1 := "root"
	aiMode := "ai-generate"
	bizMode := "business-auto"
	nodes := []SnapshotNode{
		{NodeID: "root", Title: "第一章"},
		{NodeID: "child-ai", ParentNodeID: &p1, ContentMode: &aiMode, Title: "技术部分"},
		{NodeID: "child-biz", ParentNodeID: &p1, ContentMode: &bizMode, Title: "商务部分"},
	}
	indices := collectAILeafIndices(nodes)
	if len(indices) != 1 || indices[0] != 1 {
		t.Fatalf("expected only child-ai index [1], got %v", indices)
	}
}
