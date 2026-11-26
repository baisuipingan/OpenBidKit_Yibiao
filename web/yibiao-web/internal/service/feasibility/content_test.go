package feasibility

import (
	"strings"
	"testing"
)

func TestFormatChapterKnowledgeSelectsExplicitOrRankedFullItems(t *testing.T) {
	items := []KnowledgeContent{
		{ID: "a", Title: "防洪排水", Content: "正文甲"},
		{ID: "b", Title: "防洪", Summary: "排水", Content: "正文乙"},
		{ID: "c", Title: "防洪", Content: "正文丙"},
		{ID: "d", Title: "洪水", Content: "正文丁"},
		{ID: "e", Title: "水", Content: "正文戊"},
		{ID: "f", Title: "采购", Content: "正文己"},
	}
	for _, test := range []struct {
		name    string
		chapter Chapter
		want    string
	}{
		{"explicit references maintain outline order", Chapter{Title: "防洪排水", KnowledgeIDs: []string{"f", "a"}}, "### 采购\n\n正文己\n\n### 防洪排水\n\n正文甲"},
		{"ranked fallback after stale references", Chapter{Title: "防洪排水", KnowledgeIDs: []string{"missing"}}, "### 防洪排水\n\n正文甲\n\n### 防洪\n\n正文乙\n\n### 防洪\n\n正文丙"},
		{"one matching character is insufficient", Chapter{Title: "（水水）"}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := formatChapterKnowledge(test.chapter, items); got != test.want {
				t.Errorf("references = %q, want %q", got, test.want)
			}
		})
	}
}

func TestFormatChapterKnowledgeKeepsWholeBlocksWithinDesktopBudget(t *testing.T) {
	items := []KnowledgeContent{
		{ID: "first", Title: "水", Content: "保留"},
		{ID: "oversized", Title: "超长", Content: strings.Repeat("🎯", 12000)},
		{ID: "last", Title: "后续", Content: "越过预算"},
	}
	chapter := Chapter{KnowledgeIDs: []string{"first", "oversized", "last"}}
	if got := formatChapterKnowledge(chapter, items); got != "### 水\n\n保留" {
		t.Errorf("formatted references did not stop before the oversized item")
	}
}
