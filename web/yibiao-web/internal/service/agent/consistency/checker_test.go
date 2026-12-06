package consistency

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/agent"
)

func TestAuditSplitsExhaustedModelBatchAndResumesItsChildren(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	allowSecond := false
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Stream   bool
			Messages []agent.TextMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) != 1 {
			t.Error("unexpected audit request")
			http.Error(w, "missing prompt", http.StatusBadRequest)
			return
		}
		prompt := request.Messages[0].Content
		hasFirst := strings.Contains(prompt, "### 小节 [a]")
		hasSecond := strings.Contains(prompt, "### 小节 [b]")
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case hasFirst && hasSecond:
			requests = append(requests, fmt.Sprintf("parent:%t", request.Stream))
			if request.Stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"error\":{\"type\":\"upstream_error\",\"code\":\"upstream_http2_stream_error\",\"message\":\"fixture stream disconnected\"}}\n\n")
			} else {
				// A successful HTTP request with no model answer is still incomplete.
				fmt.Fprint(w, `{"choices":[{"message":{"content":""}}]}`)
			}
		case hasFirst || hasSecond:
			id, value := "a", "90 天"
			if hasSecond {
				id, value = "b", "60 天"
			}
			requests = append(requests, fmt.Sprintf("%s:%t", id, request.Stream))
			if hasSecond && !allowSecond {
				http.Error(w, "fixture key denied", http.StatusUnauthorized)
				return
			}
			answer := fmt.Sprintf(`{"facts":[{"category":"工期","subject":"建设工期","value":%q,"sectionId":%q}],"issues":[]}`, value, id)
			fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, answer)
		default:
			t.Error("audit request contained no original section")
			http.Error(w, "missing section", http.StatusBadRequest)
		}
	}))
	defer model.Close()

	type batchProgress struct{ done, total int }
	var updates []batchProgress
	saved := make(map[string][]byte)
	runner := NewRunner(new(agent.Service), slog.New(slog.NewTextHandler(io.Discard, nil)))
	opts := Options{
		Sections: []Section{
			{NodeID: "a", Title: "第一节", Content: strings.Repeat("工期是 90 天。", 900)},
			{NodeID: "b", Title: "第二节", Content: strings.Repeat("工期是 60 天。", 900)},
		},
		Provider: agent.Provider{BaseURL: model.URL, APIKey: "fixture-key", Model: "fixture"},
		Model:    agent.ModelConfig{RequestMode: "stream"}, RequireComplete: true,
		OnBatch: func(done, total int) error {
			updates = append(updates, batchProgress{done, total})
			return nil
		},
		CheckpointBatch: func(key string, check func() (*Report, error)) (*Report, error) {
			if raw, exists := saved[key]; exists {
				var report Report
				if err := json.Unmarshal(raw, &report); err != nil {
					return nil, err
				}
				return &report, nil
			}
			report, err := check()
			if err != nil {
				return nil, err
			}
			saved[key], err = json.Marshal(report)
			return report, err
		},
	}
	if report, err := runner.Check(t.Context(), opts); report != nil || err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("expected the second child authorization failure, got %+v %v", report, err)
	}
	if len(saved) != 2 || !slices.Equal(updates, []batchProgress{{0, 2}, {1, 2}}) {
		t.Fatalf("first run saved %d checkpoints and progress %+v", len(saved), updates)
	}
	mu.Lock()
	allowSecond = true
	mu.Unlock()
	updates = nil
	report, err := runner.Check(t.Context(), opts)
	if err != nil || report.CheckedSections != 2 || len(report.Issues) != 1 || len(report.Facts) != 2 {
		t.Fatalf("expected a cross-child contradiction, got %+v %v", report, err)
	}
	wantCalls := []string{"parent:true", "parent:false", "a:true", "b:true", "b:true"}
	mu.Lock()
	calls := slices.Clone(requests)
	mu.Unlock()
	if !slices.Equal(calls, wantCalls) {
		t.Fatalf("resume repeated an already checkpointed parent or child: %v", calls)
	}
	if !slices.Equal(updates, []batchProgress{{0, 2}, {1, 2}, {2, 2}}) {
		t.Fatalf("resumed progress = %+v", updates)
	}
}
