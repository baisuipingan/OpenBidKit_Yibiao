package outline

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestOutlineKnowledgeStageBoundaries(t *testing.T) {
	const catalog = "knowledge/index.json"
	for _, tc := range []struct {
		name, mode string
		noScores   bool
		selected   bool
		initial    bool
	}{
		{name: "scored technical", mode: "standalone-technical", selected: true},
		{name: "unscored technical", mode: "standalone-technical", noScores: true, selected: true, initial: true},
		{name: "format roots", mode: "response-file", noScores: true, selected: true},
		{name: "no selection", mode: "standalone-technical", noScores: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := StartOptions{Mode: tc.mode, NoTechnicalScoreMode: tc.noScores, MaxLevels: 6}
			if tc.selected {
				opts.KnowledgeHashes = map[string]string{catalog: "fixture"}
			}
			for _, stage := range generationStages(opts) {
				useKnowledge := tc.selected && stage.ID != "score-analysis" &&
					(stage.ID != "initial-outline" || tc.initial)
				if strings.Contains(stage.Prompt, catalog) != useKnowledge {
					t.Errorf("unexpected knowledge input in %s: %s", stage.ID, stage.Prompt)
				}
				if useKnowledge && stage.ID != "initial-outline" && !strings.Contains(stage.Prompt, "不得改变评分事项、评分层级、已确认章节或商务格式") {
					t.Errorf("missing scope constraint in %s", stage.ID)
				}
			}
		})
	}
}

func TestOutlineKnowledgeSnapshotAtConfirmation(t *testing.T) {
	const catalog = "knowledge/index.json"
	const document = "knowledge/selected.md"
	workspace := t.TempDir()
	opts := StartOptions{
		Mode: "response-file",
		KnowledgeFiles: map[string][]byte{
			catalog:  []byte(`[{"file":"knowledge/selected.md"}]`),
			document: []byte("全文特有事实"),
		},
		KnowledgeHashes: make(map[string]string),
	}
	for name, data := range opts.KnowledgeFiles {
		opts.KnowledgeHashes[name] = storage.HashBytes(data)
	}
	if opts.initialOutlineUsesKnowledge() {
		t.Fatal("format roots must precede knowledge staging")
	}
	if err := opts.prepareKnowledgeForConfirmation(workspace); err != nil {
		t.Fatal(err)
	}
	resume := StartOptions{
		Resume:          &agent.ResumeSpec{WorkspaceDir: workspace},
		KnowledgeHashes: opts.KnowledgeHashes,
	}
	if err := resume.prepareKnowledgeForConfirmation(workspace); err != nil {
		t.Fatalf("persisted files were rejected in the absence of a new selection: %v", err)
	}
	extra := filepath.Join(workspace, "knowledge", "unexpected.md")
	if err := os.WriteFile(extra, []byte("未选资料"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := resume.prepareKnowledgeForConfirmation(workspace); !errors.Is(err, errKnowledgeSnapshot) {
		t.Fatalf("accepted untracked supplemental input: %v", err)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, document), []byte("被更改的资料"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := resume.prepareKnowledgeForConfirmation(workspace); !errors.Is(err, errKnowledgeSnapshot) {
		t.Fatalf("accepted changed supplemental input: %v", err)
	}
	if err := (StartOptions{}).prepareKnowledgeForConfirmation(t.TempDir()); err != nil {
		t.Fatalf("rejected old task with no snapshot: %v", err)
	}
}
