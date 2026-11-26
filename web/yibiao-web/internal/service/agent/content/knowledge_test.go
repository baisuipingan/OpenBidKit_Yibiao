package content

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContentResumeUsesOriginalKnowledgeHints(t *testing.T) {
	workspace := t.TempDir()
	section := Section{NodeID: "pending", Title: "设备维护", Path: "设备维护"}
	source := KnowledgeRef{ID: "first::K0001", Title: "保养周期", File: "knowledge/first.md"}
	first := section
	first.KnowledgeRefs = []KnowledgeRef{source}
	files := map[string][]byte{
		KnowledgeCatalogFile: []byte(`[{"document_id":"first"}]`),
		source.File:          []byte("保存的原始保养要求"),
	}
	initial, err := prepareKnowledgeSnapshot(StartOptions{Sections: []Section{first}, KnowledgeFiles: files}, nil)
	if err != nil || initial.FileHashes[KnowledgeCatalogFile] == "" {
		t.Fatalf("new task did not snapshot its knowledge: %+v, %v", initial, err)
	}
	path := filepath.Join(workspace, knowledgeSnapshotFile)
	if err := os.MkdirAll(filepath.Join(workspace, "knowledge"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(workspace, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(initial)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	resumed := []Section{section}
	current := StartOptions{Resume: &ResumeState{WorkspaceDir: workspace}, KnowledgeFiles: map[string][]byte{KnowledgeCatalogFile: []byte(`[{"document_id":"other"}]`)}}
	saved, err := prepareKnowledgeSnapshot(current, resumed)
	if err != nil || saved.FileHashes[KnowledgeCatalogFile] == "" || len(resumed[0].KnowledgeRefs) != 1 || resumed[0].KnowledgeRefs[0] != source {
		t.Fatalf("resume lost the original chapter hints: %+v, %v", resumed, err)
	}
	prompt := BuildPrompt(PromptOptions{Sections: resumed, HasKnowledge: true})
	for _, value := range []string{source.File, source.Title, KnowledgeCatalogFile} {
		if !strings.Contains(prompt, value) {
			t.Fatalf("resume instructions lack %q", value)
		}
	}
	if err := os.WriteFile(filepath.Join(workspace, source.File), []byte("已变更的内容"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareKnowledgeSnapshot(current, resumed); err == nil {
		t.Fatal("resume accepted a changed knowledge file")
	}
}
