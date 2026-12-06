package content

import (
	"context"
	"encoding/json"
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
