package document

import (
	"testing"

	"milobid-web/internal/service"
)

func TestNormalizeDocTypeAllSixSupported(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"technical_plan", DocTypeTechnicalPlan},
		{"business_response", DocTypeBusinessResponse},
		{"special_scheme", DocTypeSpecialScheme},
		{"feasibility_report", DocTypeFeasibilityReport},
		{"clarification", DocTypeClarification},
		{"custom_text", DocTypeCustomText},
		{"  FEASIBILITY_REPORT ", DocTypeFeasibilityReport},
		{"unknown", DocTypeTechnicalPlan},
		{"", DocTypeTechnicalPlan},
	}
	for _, tc := range cases {
		if got := NormalizeDocType(tc.in); got != tc.want {
			t.Errorf("NormalizeDocType(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if len(ValidDocTypes) != 6 {
		t.Fatalf("expected 6 doc types, got %d", len(ValidDocTypes))
	}
}

func TestComputeSnapshotCountsAndClearTree(t *testing.T) {
	parent := "p1"
	aiMode := "ai-generate"
	bizMode := "business"
	nodes := []SnapshotNode{
		{NodeID: "p1", Title: "第一章", Level: 1},
		{NodeID: "c1", ParentNodeID: &parent, Title: "1.1 施工方案", Level: 2, ContentMode: &aiMode, Content: "这里是一段施工组织设计正文内容"},
		{NodeID: "c2", ParentNodeID: &parent, Title: "1.2 质量措施", Level: 2, ContentMode: &aiMode, Content: ""},
		{NodeID: "c3", ParentNodeID: &parent, Title: "1.3 营业执照", Level: 2, ContentMode: &bizMode, Content: "ignored"},
	}

	totalNodes, aiSections, completed, totalWords := computeSnapshotCounts(nodes)
	if totalNodes != 4 || aiSections != 2 || completed != 1 || totalWords <= 0 {
		t.Fatalf("unexpected counts: total=%d ai=%d completed=%d words=%d", totalNodes, aiSections, completed, totalWords)
	}

	tree := []service.OutlineItem{
		{
			ID:      "p1",
			Content: "root",
			Children: []service.OutlineItem{
				{ID: "c1", Content: "child content"},
			},
		},
	}
	clearOutlineTreeContent(tree)
	if tree[0].Content != "" || tree[0].Children[0].Content != "" {
		t.Fatalf("expected cleared outline tree content, got %+v", tree)
	}
}
