package agent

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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patrick/yibiao-web/internal/service/workspace"
)

func TestMonitorStreamsExecutionMetadataWithoutRawContents(t *testing.T) {
	events := []string{
		`{"type":"stage_start","stageId":"draft","prompt":"fixture-private"}`,
		`{"type":"turn_start"}`,
		`{"type":"assistant_delta","delta":"fixture-private"}`,
		`{"type":"tool_start","toolName":"write","args":{"path":"/fixture-private"},"toolCallId":"fixture-private"}`,
		`{"type":"tool_end","toolName":"write","result":{"text":"fixture-private"},"isError":true}`,
		`{"type":"execution_retry","stageId":"fixture-private","attempt":2,"error":"fixture-private"}`,
		`{"type":"tool_end","toolName":"fixture-private","result":"fixture-private"}`,
		`{"type":"task_end","status":"success","error":"fixture-private"}`,
	}
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/events") {
			w.Header().Set("Content-Type", "text/event-stream")
			for _, event := range events {
				fmt.Fprintf(w, "data: %s\n\n", event)
			}
			w.(http.Flusher).Flush()
			<-request.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true,"data":{"sessionId":"fixture"}}`)
	}))
	defer sidecar.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	work, err := workspace.NewManager(t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(NewClient(sidecar.URL, ""), work, log)
	publisher := new(timelineFixturePublisher)
	service.SetEventPublisher(publisher)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	handle, err := service.StartTask(ctx, TaskSpec{
		TenantID: "tenant", OwnerID: "owner", ProjectID: "project",
		Type: "fixture", Provider: Provider{BaseURL: sidecar.URL, APIKey: "fixture-private"},
		ActiveTools: []string{"write"},
		Stages:      []Stage{{ID: "draft"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-handle.Done:
	}

	want := []string{"stage_start", "turn_start", "tool_start", "tool_end", "execution_retry", "tool_end", "task_end"}
	var received []string
	var liveEvents []MonitorTimelineEvent
	for _, item := range publisher.items {
		if item.scope != (EventScope{"tenant", "owner", "project"}) || item.topic != MonitorTopic {
			t.Fatalf("unscoped event %+v", item)
		}
		if strings.Contains(string(item.payload), "fixture-private") {
			t.Fatalf("raw execution content escaped projection: %s", item.payload)
		}
		var event MonitorTimelineEvent
		if err := json.Unmarshal(item.payload, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "" {
			continue // task-list refresh
		}
		received = append(received, event.Type)
		liveEvents = append(liveEvents, event)
		if event.ID == "" || event.TaskID != handle.TaskID || event.StageID != "draft" || event.At.IsZero() {
			t.Fatalf("bad timeline metadata %+v", event)
		}
		if event.Type == "execution_retry" && event.Attempt != 2 {
			t.Fatalf("retry did not retain its attempt number: %+v", event)
		}
		if event.Type == "tool_end" && event.Tool == "write" && event.Status != "error" {
			t.Fatalf("tool error was not retained: %+v", event)
		}
	}
	if !reflect.DeepEqual(received, want) {
		t.Fatalf("got %v, want %v", received, want)
	}
	slices.Reverse(liveEvents)
	replay := service.MonitorTimeline(EventScope{"tenant", "owner", "project"})
	if !slices.Equal(replay, liveEvents) {
		t.Fatalf("replay differed from live events: got %+v, want %+v", replay, liveEvents)
	}
}

func TestTaskRunCompletionWaitsForBusinessCommit(t *testing.T) {
	running := make(chan struct{})
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch {
		case strings.HasSuffix(request.URL.Path, "/events"):
			w.Header().Set("Content-Type", "text/event-stream")
			<-running
			fmt.Fprint(w, "data: {\"type\":\"task_end\",\"status\":\"success\"}\n\n")
			w.(http.Flusher).Flush()
			<-request.Context().Done()
		default:
			w.Header().Set("Content-Type", "application/json")
			if strings.HasSuffix(request.URL.Path, "/run") {
				close(running)
			}
			io.WriteString(w, `{"ok":true,"data":{"sessionId":"fixture"}}`)
		}
	}))
	defer sidecar.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	work, err := workspace.NewManager(t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	runner := NewService(NewClient(sidecar.URL, ""), work, log)
	recorder := fixtureTerminalRecorder{completion: make(chan string, 1)}
	runner.SetTaskRunRecorder(recorder)
	started, allowReturn := make(chan struct{}), make(chan struct{})
	handle, err := runner.StartTask(t.Context(), TaskSpec{
		TenantID: "tenant", OwnerID: "owner", ProjectID: "project",
		Type: "fixture", Provider: Provider{BaseURL: sidecar.URL, APIKey: "fixture"},
		ActiveTools: []string{"write"}, Stages: []Stage{{ID: "draft"}},
		FinishAfterCommit: true,
		OnComplete: func(_ context.Context, _, _ string, modelSucceeded bool) error {
			if !modelSucceeded {
				t.Error("fixture model should have completed successfully")
			}
			close(started)
			<-allowReturn
			return fmt.Errorf("%w: fixture commit failed", ErrCommitDeferred)
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("business completion did not start")
	}
	select {
	case message := <-recorder.completion:
		t.Errorf("task already recorded completion: %s", message)
	default:
	}
	close(allowReturn)
	select {
	case <-handle.Done:
	case <-time.After(3 * time.Second):
		t.Fatal("task did not finish")
	}
	select {
	case message := <-recorder.completion:
		if message != "false: task commit deferred: fixture commit failed" {
			t.Fatalf("wrong terminal result: %s", message)
		}
	default:
		t.Fatal("missing terminal result")
	}
	if _, err := os.Stat(filepath.Join(work.Path(handle.TaskID), ".release")); !os.IsNotExist(err) {
		t.Fatalf("deferred workspace was marked for cleanup: %v", err)
	}
}

type fixtureTerminalRecorder struct {
	completion chan string
}

func (r fixtureTerminalRecorder) Create(context.Context, TaskRunCreate) error            { return nil }
func (r fixtureTerminalRecorder) UpdateProgress(context.Context, string, map[string]any) {}
func (r fixtureTerminalRecorder) Finish(_ context.Context, _ string, success bool, message string) {
	r.completion <- fmt.Sprintf("%t: %s", success, message)
}

func TestMonitorTimelineBoundsReplayByTenantUserAndProject(t *testing.T) {
	service := new(Service)
	scope := EventScope{"tenant", "owner", "project"}
	otherScopes := []EventScope{
		{"other-tenant", scope.UserID, scope.ProjectID},
		{scope.TenantID, "other-owner", scope.ProjectID},
		{scope.TenantID, scope.UserID, "other-project"},
	}
	var expected []MonitorTimelineEvent
	for index := range monitorHistoryCapacity + 5 {
		event, err := service.monitorHistory.record(scope, MonitorTimelineEvent{TaskID: fmt.Sprint(index)})
		if err != nil {
			t.Fatal(err)
		}
		expected = append(expected, event)
	}
	for index, other := range otherScopes {
		if _, err := service.monitorHistory.record(other, MonitorTimelineEvent{TaskID: fmt.Sprintf("other-%d", index)}); err != nil {
			t.Fatal(err)
		}
	}
	if len(service.monitorHistory.items) != monitorHistoryCapacity {
		t.Fatalf("history exceeded its bound: %d", len(service.monitorHistory.items))
	}
	expected = expected[len(expected)-monitorTimelineLimit:]
	slices.Reverse(expected)
	if got := service.MonitorTimeline(scope); !slices.Equal(got, expected) {
		t.Fatalf("expected %d recent scoped events in newest-first order, got %d", len(expected), len(got))
	}
	for index, other := range otherScopes {
		if got := service.MonitorTimeline(other); len(got) != 1 || got[0].TaskID != fmt.Sprintf("other-%d", index) {
			t.Fatalf("unexpected replay for scope %+v: %+v", other, got)
		}
	}
	selected := expected[len(expected)-1]
	if got := service.MonitorTaskTimeline(scope, selected.TaskID); !slices.Equal(got, []MonitorTimelineEvent{selected}) {
		t.Fatalf("unexpected task timeline for %s: %+v", selected.TaskID, got)
	}
	for _, other := range otherScopes {
		if got := service.MonitorTaskTimeline(other, selected.TaskID); len(got) != 0 {
			t.Fatalf("unexpected task timeline for scope %+v: %+v", other, got)
		}
	}
}

type timelineFixtureEvent struct {
	topic   string
	scope   EventScope
	payload []byte
}

type timelineFixturePublisher struct {
	mu    sync.Mutex
	items []timelineFixtureEvent
}

func (p *timelineFixturePublisher) Publish(topic string, scope EventScope, payload any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	data, _ := json.Marshal(payload)
	p.items = append(p.items, timelineFixtureEvent{topic, scope, data})
}
