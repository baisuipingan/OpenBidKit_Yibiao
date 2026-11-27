package content

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestWordRepairPreservesProtectedBlocksAndResumes(t *testing.T) {
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, SectionsDir), 0o700); err != nil {
		t.Fatal(err)
	}
	const figure = `<figure data-yb-size="wide"><img data-yb-asset-ref="original-images/reused.png" alt="原图"><figcaption>图注</figcaption></figure>`
	const table = `<table data-yb-preset="plain"><tbody><tr><td>指标</td></tr></tbody></table>`
	sections := []Section{{NodeID: "a", Title: "实施"}, {NodeID: "b", Title: "验收"}}
	completed := make(map[string]string)
	manifest := Manifest{BodyFormat: BodyFormatHTML}
	for _, section := range append(append([]Section{}, sections...), Section{NodeID: "outside", Title: "已完成的另一章"}) {
		name := section.NodeID + ".html"
		raw := "<p>" + strings.Repeat("甲", 300) + "</p>"
		if section.NodeID == "a" {
			raw += figure + table
		}
		body, err := NormalizeSectionBody(BodyFormatHTML, raw)
		if err != nil {
			t.Fatal(err)
		}
		completed[section.NodeID] = body.Content
		manifest.Generated = append(manifest.Generated, SectionState{NodeID: section.NodeID, File: name, Status: "done"})
		if err := os.WriteFile(filepath.Join(directory, SectionsDir, name), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, ManifestFile), data, 0o600); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(directory, SectionsDir)
	var calls []string
	pause := errors.New("pause after first chapter")
	var progress WordRepairProgress
	opts := WordRepairOptions{
		MinimumWords: 910, Sections: sections, Completed: completed,
		Rewrite: func(_ context.Context, req WordRepairRequest) (string, error) {
			calls = append(calls, req.SectionID)
			if req.SectionID == "a" {
				prompt := req.Messages[0].Content
				if strings.Contains(prompt, "reused.png") || strings.Contains(prompt, "指标") ||
					!strings.Contains(prompt, "<!-- yibiao:keep-1 -->") || !strings.Contains(prompt, "<!-- yibiao:keep-2 -->") {
					t.Fatalf("model did not receive masked blocks: %s", prompt)
				}
				return "<p>" + strings.Repeat("乙", 480) + "</p><!-- yibiao:keep-1 --><!-- yibiao:keep-2 -->", nil
			}
			return "<p>" + strings.Repeat("乙", 444) + "</p>", nil
		},
		OnProgress: func(value WordRepairProgress) error {
			progress = value
			if value.Rewritten == 1 {
				return pause
			}
			return nil
		},
	}
	if err := RunWordRepair(t.Context(), directory, opts); !errors.Is(err, pause) {
		t.Fatalf("pause = %v", err)
	}
	afterA, err := os.ReadFile(filepath.Join(path, "a.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterA), "original-images/reused.png") ||
		!strings.Contains(string(afterA), table) || strings.Index(string(afterA), "<figure") > strings.Index(string(afterA), "<table") {
		t.Fatalf("protected blocks changed: %s", afterA)
	}
	completed["a"] = openxml.RestrictedBodyPrefix + string(afterA)
	// Simulate the process exiting after file replacement and before recording it.
	checkpointFile := filepath.Join(directory, wordRepairCheckpointFile)
	checkpointData, err := os.ReadFile(checkpointFile)
	if err != nil {
		t.Fatal(err)
	}
	var checkpoint wordRepairCheckpoint
	if err := json.Unmarshal(checkpointData, &checkpoint); err != nil {
		t.Fatal(err)
	}
	checkpoint.Results["a"] = wordRepairResult{Pending: completed["a"]}
	delete(checkpoint.Rewritten, "a")
	checkpointData, err = json.Marshal(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checkpointFile, checkpointData, 0o600); err != nil {
		t.Fatal(err)
	}
	opts.OnProgress = func(value WordRepairProgress) error {
		progress = value
		return nil
	}
	if err := RunWordRepair(t.Context(), directory, opts); err != nil {
		t.Fatal(err)
	}
	if progress.Status != "completed" || !progress.InRange || progress.InitialWords != 604 ||
		progress.CurrentWords != 928 || progress.Rewritten != 2 || !reflect.DeepEqual(calls, []string{"a", "b"}) {
		t.Fatalf("progress = %+v, model calls = %v", progress, calls)
	}
	outside, err := os.ReadFile(filepath.Join(path, "outside.html"))
	if err != nil || string(outside) != "<p>"+strings.Repeat("甲", 300)+"</p>" {
		t.Fatalf("non-target chapter changed: %v", err)
	}
}

func TestWordRepairRejectsMovedPlaceholderOrInvalidHTML(t *testing.T) {
	protected := []string{"<table><tr><td>甲</td></tr></table>", `<figure data-yb-size="wide"><img data-yb-asset-ref="a.png" alt="图"></figure>`}
	for _, reply := range []string{
		"<p>甲<!-- yibiao:keep-1 --></p><!-- yibiao:keep-2 -->",
		"<p>甲</p><!-- yibiao:keep-2 --><!-- yibiao:keep-1 -->",
		"<p>甲</p><!-- yibiao:keep-1 --><!-- yibiao:keep-1 -->",
		"<p>甲</p><!-- yibiao:keep-1 --><!-- yibiao:keep-2 --><figure>",
		"<p>甲</p><!-- yibiao:keep-1 --><!-- yibiao:keep-2 --><p>乙",
	} {
		if _, err := restoreWordRepairMarkup(reply, protected); err == nil {
			t.Errorf("accepted invalid replacement %q", reply)
		}
	}
	body, err := restoreWordRepairMarkup("<p>容量 &lt; 5 &amp; 级别</p>", nil)
	if err != nil || body.Text != "容量 < 5 & 级别" {
		t.Fatalf("escaped text was not preserved: %+v, %v", body, err)
	}
}
