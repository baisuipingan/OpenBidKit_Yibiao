package feasibility

import (
	"slices"
	"strings"
	"testing"
)

func TestSplitImageGuidance(t *testing.T) {
	const title = "> 📸 **【插图指引】：总平面 <布置> 图**"
	const description = "> *说明：请插入实测图 & 标明入口。*"
	for _, test := range []struct {
		name, markdown string
		want           bool
	}{
		{"standalone", "前文\n\n" + title + "\n" + description + "\n\n后文", true},
		{"CRLF", "前文\r\n\r\n" + title + "\r\n" + description + "\r\n\r\n后文", true},
		{"ordinary quote", "> 编制依据\n> 普通说明", false},
		{"missing description", title, false},
		{"empty description", title + "\n> *说明： *", false},
		{"quote with additional context", "> 例子\n" + title + "\n" + description, false},
		{"backtick code", "```markdown\n" + title + "\n" + description + "\n```", false},
		{"tilde code", "~~~~ markdown\n~~~\n" + title + "\n" + description + "\n~~~~", false},
		{"indented code", "    " + title + "\n    " + description, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			parts, guides := SplitImageGuidance(test.markdown)
			if !test.want {
				if len(guides) != 0 || !slices.Equal(parts, []string{test.markdown}) {
					t.Fatalf("non-guidance Markdown was changed: %v, %v", parts, guides)
				}
				return
			}
			want := []ImageGuidance{{Title: "总平面 <布置> 图", Description: "请插入实测图 & 标明入口。"}}
			if !slices.Equal(guides, want) || len(parts) != 2 || strings.TrimSpace(parts[0]) != "前文" || strings.TrimSpace(parts[1]) != "后文" {
				t.Fatalf("unexpected guidance order or content: %v, %v", parts, guides)
			}
		})
	}
}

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
