package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/agent/consistency"
)

func TestConsistencyAuditResumesCompletedBatches(t *testing.T) {
	directory := t.TempDir()
	sectionsDir := filepath.Join(directory, SectionsDir)
	if err := os.Mkdir(sectionsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const body = "<p>验收检查正文。</p>"
	manifest := Manifest{BodyFormat: BodyFormatHTML}
	options := ConsistencyAuditOptions{Completed: make(map[string]string)}
	for _, id := range []string{"a", "b", "c"} {
		file := id + ".html"
		if err := os.WriteFile(filepath.Join(sectionsDir, file), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest.Generated = append(manifest.Generated, SectionState{NodeID: id, File: file, Status: "done"})
		options.Sections = append(options.Sections, Section{NodeID: id, Title: id})
		options.Completed[id] = mustTableCleanupBody(t, body)
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, ManifestFile), data, 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var calls []string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Stream   bool
			Messages []agent.TextMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 {
			http.Error(w, "missing prompt", http.StatusBadRequest)
			return
		}
		_, match, found := strings.Cut(request.Messages[0].Content, "### 小节 [")
		if !found {
			http.Error(w, "missing section", http.StatusBadRequest)
			return
		}
		id, _, _ := strings.Cut(match, "]")
		mu.Lock()
		firstFailure := len(calls) < 3 && id == "b"
		calls = append(calls, fmt.Sprintf("%s:%t", id, request.Stream))
		mu.Unlock()
		if request.Stream && (firstFailure || id == "c") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"error\":{\"type\":\"upstream_error\",\"code\":\"upstream_http2_stream_error\",\"message\":\"Upstream HTTP/2 stream failed\"}}\n\n")
			return
		}
		if firstFailure {
			http.Error(w, "fixture unavailable", http.StatusServiceUnavailable)
			return
		}
		// Two batches disagree so the aggregate must still retain cross-batch facts.
		value := "90 天"
		if id == "b" {
			value = "60 天"
		}
		reply := fmt.Sprintf(`{"facts":[{"category":"工期","subject":"建设工期","value":%q,"sectionId":%q}],"issues":[]}`, value, id)
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, reply)
	}))
	defer model.Close()
	runner := consistency.NewRunner(new(agent.Service), slog.New(slog.NewTextHandler(io.Discard, nil)))
	options.Check = func(ctx context.Context, source []consistency.Section, onBatch func(int, int) error, checkpoint consistency.BatchCheckpoint) (*consistency.Report, error) {
		return runner.Check(ctx, consistency.Options{
			Sections: source, OnBatch: onBatch, CheckpointBatch: checkpoint, MaxWordsPerBatch: 1, RequireComplete: true,
			Provider: agent.Provider{BaseURL: model.URL, Model: "fixture", APIKey: "fixture-key"},
			Model:    agent.ModelConfig{RequestMode: "stream"},
		})
	}
	var progress ConsistencyAuditProgress
	options.Progress = func(next ConsistencyAuditProgress) error {
		progress = next
		return nil
	}
	if err := RunConsistencyAudit(t.Context(), directory, options); err == nil || !strings.Contains(err.Error(), "第 2/3 批失败") {
		t.Fatalf("expected batch 2 failure, got %v", err)
	}
	if progress.Completed != 1 || progress.Total != 3 {
		t.Fatalf("first-run progress = %+v", progress)
	}
	if err := RunConsistencyAudit(t.Context(), directory, options); err != nil {
		t.Fatal(err)
	}
	if progress.Status != "completed" || len(progress.Remaining) == 0 {
		t.Fatalf("expected completed cross-batch audit, got %+v", progress)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"a:true", "b:true", "b:false", "b:true", "c:true", "c:false"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("model calls = %v, want %v", calls, want)
	}
}

func TestConsistencyAuditPersistsFinalIssueDetailsAcrossResume(t *testing.T) {
	directory := t.TempDir()
	sectionDir := filepath.Join(directory, SectionsDir)
	if err := os.Mkdir(sectionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sectionFile := filepath.Join(sectionDir, "a.html")
	original := "<p>施工工期为 60 天。人员仍待核对。</p>"
	if err := os.WriteFile(sectionFile, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(Manifest{BodyFormat: BodyFormatHTML, Generated: []SectionState{
		{NodeID: "a", Title: "施工安排", File: "a.html", Status: "done"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, ManifestFile), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	initial := consistency.Issue{
		Description: "施工工期有矛盾", Severity: consistency.SeverityHigh, Suggestion: "统一为 90 天",
		Evidence: []consistency.Evidence{{SectionID: "a", SectionTitle: "施工安排", Quote: "施工工期为 60 天。"}},
	}
	final := consistency.Issue{
		Type: consistency.TypeInternalContradiction, Description: "人员数量需人工核对", Severity: consistency.SeverityMedium,
		Subject: "人员数量", Suggestion: "核对人员表",
		Evidence: []consistency.Evidence{{SectionID: "a", SectionTitle: "施工安排", Quote: "人员仍待核对。"}},
	}
	publishError := errors.New("progress subscriber unavailable")
	options := ConsistencyAuditOptions{
		Sections:  []Section{{NodeID: "a", Title: "施工安排"}},
		Completed: map[string]string{"a": mustTableCleanupBody(t, original)},
		Check: func(_ context.Context, sections []consistency.Section, onBatch func(int, int) error, _ consistency.BatchCheckpoint) (*consistency.Report, error) {
			if onBatch != nil {
				return &consistency.Report{Issues: []consistency.Issue{initial}}, nil
			}
			if !strings.Contains(sections[0].Content, "施工工期为 90 天。") {
				t.Fatalf("recheck did not use repaired content: %q", sections[0].Content)
			}
			return &consistency.Report{Issues: []consistency.Issue{final}}, nil
		},
		Repair: func(context.Context, string) (string, error) {
			return `{"edits":[{"issue":1,"before":"施工工期为 60 天。","after":"施工工期为 90 天。"}]}`, nil
		},
		Progress: func(progress ConsistencyAuditProgress) error {
			if progress.Status == "completed" {
				return publishError
			}
			return nil
		},
	}
	if err := RunConsistencyAudit(t.Context(), directory, options); !errors.Is(err, publishError) {
		t.Fatalf("expected completion publish failure, got %v", err)
	}
	savedSection, err := os.ReadFile(sectionFile)
	if err != nil {
		t.Fatal(err)
	}
	options.Completed["a"] = mustTableCleanupBody(t, string(savedSection))
	options.Check = func(context.Context, []consistency.Section, func(int, int) error, consistency.BatchCheckpoint) (*consistency.Report, error) {
		t.Fatal("completed checkpoint unexpectedly ran the audit again")
		return nil, nil
	}
	options.Repair = func(context.Context, string) (string, error) {
		t.Fatal("completed checkpoint unexpectedly ran the repair again")
		return "", nil
	}
	var progress ConsistencyAuditProgress
	options.Progress = func(current ConsistencyAuditProgress) error {
		progress = current
		return nil
	}
	if err := RunConsistencyAudit(t.Context(), directory, options); err != nil {
		t.Fatal(err)
	}
	if progress.Status != "completed" || !reflect.DeepEqual(progress.Remaining, []string{final.Description}) ||
		!reflect.DeepEqual(progress.IssueDetails, []consistency.Issue{final}) {
		t.Fatalf("unexpected completed audit progress: %+v", progress)
	}
}
