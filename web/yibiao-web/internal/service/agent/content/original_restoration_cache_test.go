package content

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestIncrementalOriginalCheckpointUsesFullOutline(t *testing.T) {
	first := originalImagePrefix + strings.Repeat("a", 64) + ".png"
	second := originalImagePrefix + strings.Repeat("b", 64) + ".png"
	source := []byte(fmt.Sprintf("# 甲章\n甲章资料 ![原图](%s)\n# 乙章\n乙章资料 ![原图](%s)\n", first, second))
	sections := []Section{
		{NodeID: "a", Title: "甲章", Path: "技术目录 > 甲章", Level: 2},
		{NodeID: "b", Title: "乙章", Path: "技术目录 > 乙章", Level: 2},
	}
	response := `{"assignments":[{"node_id":"a","source_ranges":[{"start_line":1,"end_line":2}],"heading_lines":[1]},{"node_id":"b","source_ranges":[{"start_line":3,"end_line":4}],"heading_lines":[3]}],"unassigned":[]}`
	hash := OriginalRestorationOutlineHash(sections)
	manifest, err := json.Marshal(Manifest{
		TaskID: "test-run", OriginalPlanHash: storage.HashBytes(source), BodyFormat: BodyFormatHTML,
		Generated: []SectionState{{NodeID: "b", Title: "乙章", File: "b.html", Status: "done"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, data := range map[string][]byte{
		ManifestFile: manifest, originalPlanFile: source, originalRestorationResult: []byte(response),
		originalTargetsFile: originalRestorationTargets(sections), originalOutlineHashFile: []byte(hash),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := saveOriginalRestoration(dir, source, sections, hash)
	if err != nil {
		t.Fatal(err)
	}
	if saved.OutlineHash != hash || *saved.Stats.TotalImages != 2 ||
		len(saved.originalImagesForNode("a")) != 1 || len(saved.originalImagesForNode("b")) != 1 {
		t.Fatalf("wrong full-outline restoration: %+v", saved)
	}
	if err := os.Mkdir(filepath.Join(dir, SectionsDir), 0700); err != nil {
		t.Fatal(err)
	}
	body := func(ref string) []byte {
		return []byte(`<figure data-yb-size="wide"><img data-yb-asset-ref="` + ref + `" alt="原图"></figure>`)
	}
	bodyPath := filepath.Join(dir, SectionsDir, "b.html")
	if err := os.WriteFile(bodyPath, body(second), 0600); err != nil {
		t.Fatal(err)
	}
	scan, err := (&Runner{}).ScanResumeState(dir)
	if err != nil || scan.RestorationOutlineHash != hash || scan.Restoration == nil ||
		*scan.Restoration.RestoredImages != 2 || len(scan.Completed) != 1 || !scan.Completed["b"] {
		t.Fatalf("single-section checkpoint did not retain full restoration: %+v, %v", scan, err)
	}
	if err := os.WriteFile(bodyPath, body(first), 0600); err != nil {
		t.Fatal(err)
	}
	scan, err = (&Runner{}).ScanResumeState(dir)
	if err != nil {
		t.Fatal(err)
	}
	items, done := scan.WorkspaceProgress(sections[1:])
	if scan.Completed["b"] || done != 0 || items[0].Status != "pending" {
		t.Fatalf("incorrect image was shown as complete: %+v, %+v", scan.Completed, items)
	}
	sections[0].Title = "甲章已改名"
	if OriginalRestorationOutlineHash(sections) == hash {
		t.Fatal("renaming an off-target section must invalidate the outline fingerprint")
	}
}
