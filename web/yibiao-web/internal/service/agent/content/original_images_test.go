package content

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestOriginalImageRestorationPreservesEachOccurrence(t *testing.T) {
	first := originalImagePrefix + strings.Repeat("a", 64) + ".png"
	second := originalImagePrefix + strings.Repeat("b", 64) + ".jpg"
	source := []byte(fmt.Sprintf("# 维护\n![原图](%s)\n| 内容 | 原图 |\n| --- | --- |\n| 证书 | ![重复](%s) ![其他](%s) |\n", first, first, second))
	targets := []Section{{NodeID: "n1", Title: "维护"}}
	valid := `{"assignments":[{"node_id":"n1","source_ranges":[{"start_line":1,"end_line":5}],"heading_lines":[1]}],"unassigned":[]}`
	restored, err := validateOriginalRestoration(source, []byte(valid), targets)
	want := []string{first, first, second}
	if err != nil || !slices.Equal(restored.originalImagesForNode("n1"), want) {
		t.Fatalf("original occurrences were lost: %+v, %v", restored, err)
	}
	if restored.Stats.TotalImages == nil || *restored.Stats.TotalImages != 3 ||
		restored.Stats.RestoredImages == nil || *restored.Stats.RestoredImages != 3 {
		t.Fatalf("wrong occurrence counts: %+v", restored.Stats)
	}

	invalid := `{"assignments":[{"node_id":"n1","source_ranges":[{"start_line":1,"end_line":1},{"start_line":3,"end_line":5}],"heading_lines":[]}],"unassigned":[{"start_line":2,"end_line":2,"reason":"无关"}]}`
	if _, err := validateOriginalRestoration(source, []byte(invalid), targets); err == nil || !strings.Contains(err.Error(), "图片不能") {
		t.Fatalf("expected unassigned image rejection, got %v", err)
	}

	figure := func(ref string) string {
		return `<figure data-yb-size="wide" data-yb-fit="contain"><img data-yb-asset-ref="` + ref + `" alt=""></figure>`
	}
	body, err := openxml.EncodeRestrictedBody(figure(first) + figure("figures/new.png") + figure(first) + figure(second))
	if err != nil || verifyOriginalImagesInSection("n1", body, restored) != nil {
		t.Fatalf("valid image order was rejected: %v", err)
	}
	badBody, err := openxml.EncodeRestrictedBody(figure(first) + figure(second) + figure(first))
	if err != nil {
		t.Fatal(err)
	}
	items := []SectionProgress{{NodeID: "n1", Status: "success", Content: badBody}}
	done, err := protectOriginalImageProgress(items, restored)
	if err == nil || done != 0 || items[0].Status != "pending" || items[0].Content != "" {
		t.Fatalf("invalid image order reached progress: %+v, %d, %v", items, done, err)
	}
}

func TestOriginalImageRestorationKeepsNestedHTMLTableImages(t *testing.T) {
	first := originalImagePrefix + strings.Repeat("a", 64) + ".png"
	second := originalImagePrefix + strings.Repeat("b", 64) + ".png"
	third := originalImagePrefix + strings.Repeat("c", 64) + ".png"
	source := []byte(fmt.Sprintf(`# 维护
![段落原图](%s)
<table><tbody><tr><td><p>内表之前<img src="%s"></p><table><tr><td><img src="%s"></td></tr></table><p>内表之后<img src="%s"></p></td></tr></tbody></table>
`, first, first, second, third))
	targets := []Section{{NodeID: "n1", Title: "维护"}}
	valid := `{"assignments":[{"node_id":"n1","source_ranges":[{"start_line":1,"end_line":3}],"heading_lines":[1]}],"unassigned":[]}`
	restored, err := validateOriginalRestoration(source, []byte(valid), targets)
	if err != nil || !slices.Equal(restored.originalImagesForNode("n1"), []string{first, first, second, third}) {
		t.Fatalf("mixed Markdown and nested HTML images lost order or references: %+v, %v", restored, err)
	}
	if restored.Stats.TotalImages == nil || *restored.Stats.TotalImages != 4 ||
		restored.Stats.RestoredImages == nil || *restored.Stats.RestoredImages != 4 {
		t.Fatalf("wrong original image counts: %+v", restored.Stats)
	}

	invalid := `{"assignments":[{"node_id":"n1","source_ranges":[{"start_line":1,"end_line":2}],"heading_lines":[1]}],"unassigned":[{"start_line":3,"end_line":3,"reason":"无关"}]}`
	if _, err := validateOriginalRestoration(source, []byte(invalid), targets); err == nil || !strings.Contains(err.Error(), "图片不能") {
		t.Fatalf("unassigned nested table images should be rejected, got %v", err)
	}
}
