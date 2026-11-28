package content

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWritingBatchesCheckFilesAndResume(t *testing.T) {
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, SectionsDir), 0o700); err != nil {
		t.Fatal(err)
	}
	var sections []Section
	manifest := Manifest{BodyFormat: BodyFormatHTML}
	for i := range 9 {
		id := fmt.Sprintf("chapter-%d", i+1)
		sections = append(sections, Section{NodeID: id, Title: id})
		manifest.Generated = append(manifest.Generated, SectionState{NodeID: id, Title: id, File: id + ".html", Status: "pending"})
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, ManifestFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	write := func(index int) {
		t.Helper()
		file := filepath.Join(directory, SectionsDir, manifest.Generated[index].File)
		if err := os.WriteFile(file, []byte("<p>已编写的验收正文。</p>"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	batches := writingBatches(sections)
	if len(batches) != 3 || len(batches[0]) != 4 || len(batches[1]) != 4 || len(batches[2]) != 1 {
		t.Fatalf("unexpected batch sizes: %v", batches)
	}
	write(0)
	if err := validateWritingBatch(directory, batches[0], BodyFormatHTML, nil); err == nil ||
		!strings.Contains(err.Error(), "1/4") || strings.Contains(err.Error(), "chapter-1") || strings.Contains(err.Error(), "chapter-5") {
		t.Fatalf("early end should require only missing sections in this batch: %v", err)
	}
	for i := 1; i < 4; i++ {
		write(i)
	}
	if err := validateWritingBatch(directory, batches[0], BodyFormatHTML, nil); err != nil {
		t.Fatal(err)
	}
	scan, err := new(Runner).ScanResumeState(directory)
	if err != nil || len(scan.Completed) != 4 || scan.Pending != 5 {
		t.Fatalf("resume scan = %+v, err = %v", scan, err)
	}
}
