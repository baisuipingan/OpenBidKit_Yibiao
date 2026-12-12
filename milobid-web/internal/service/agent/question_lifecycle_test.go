package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"milobid-web/internal/service/workspace"
)

type capturedQuestionEvent struct {
	topic   string
	scope   EventScope
	payload any
}

type questionEventRecorder struct {
	mu     sync.Mutex
	events []capturedQuestionEvent
}

func (r *questionEventRecorder) Publish(topic string, scope EventScope, payload any) {
	if topic != "agent.question" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, capturedQuestionEvent{topic: topic, scope: scope, payload: payload})
}

func (r *questionEventRecorder) snapshot() []capturedQuestionEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]capturedQuestionEvent, len(r.events))
	copy(out, r.events)
	return out
}

func TestStartTaskClearsPendingQuestionWhenTaskEndsWithoutToolEnd(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/sessions":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"data": map[string]any{
					"sessionId":   "sess-q-1",
					"sessionFile": "",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/sessions/sess-q-1/events":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			_, _ = io.WriteString(w, "data: {\"type\":\"user_question\",\"questionId\":\"q-abort\",\"sessionId\":\"sess-q-1\",\"question\":\"是否调整目录？\",\"options\":[\"接受当前结果\"]}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			// Simulate abrupt task failure without emitting tool_end for ask_user.
			_, _ = io.WriteString(w, "data: {\"type\":\"task_end\",\"status\":\"error\",\"error\":\"任务已取消\"}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		case r.Method == http.MethodPost && r.URL.Path == "/sessions/sess-q-1/run":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"started": true}})
		case r.Method == http.MethodDelete && r.URL.Path == "/sessions/sess-q-1":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"deleted": true}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	wsMgr, err := workspace.NewManager(t.TempDir(), logger)
	if err != nil {
		t.Fatalf("new workspace manager: %v", err)
	}
	svc := NewService(NewClient(server.URL, ""), wsMgr, logger)
	rec := &questionEventRecorder{}
	svc.SetEventPublisher(rec)
	svc.SetAutoAnswerPreference(func(context.Context, string) (bool, error) { return true, nil })

	handle, err := svc.StartTask(context.Background(), TaskSpec{
		TenantID:  "tenant-1",
		ProjectID: "proj-1",
		OwnerID:   "user-1",
		Type:      "outline",
		Provider:  Provider{BaseURL: "https://example.com/v1", APIKey: "sk-test", Model: "test-model"},
		Stages:    []Stage{{ID: "s1", Prompt: "hello"}},
	}, nil)
	if err != nil {
		t.Fatalf("StartTask failed: %v", err)
	}

	select {
	case <-handle.Done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for task completion")
	}

	events := rec.snapshot()
	if len(events) != 2 {
		t.Fatalf("expected 2 agent.question events (ask + clear), got %d: %#v", len(events), events)
	}
	firstPayload, ok := events[0].payload.(map[string]any)
	if !ok {
		t.Fatalf("expected first payload to be map, got %T", events[0].payload)
	}
	if firstPayload["project_id"] != "proj-1" {
		t.Fatalf("expected project_id=proj-1 in question event, got %#v", firstPayload["project_id"])
	}
	if events[1].payload != nil {
		t.Fatalf("expected second event payload to be nil to clear dialog, got %#v", events[1].payload)
	}
	if !svc.QuestionAutoAnswerAt("q-abort").IsZero() {
		t.Fatal("expected auto-answer timer to be suppressed after task exit")
	}
}
