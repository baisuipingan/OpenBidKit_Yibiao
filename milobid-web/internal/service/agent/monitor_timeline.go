package agent

import (
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
)

// MonitorTimelineEvent contains execution metadata suitable for the browser.
type MonitorTimelineEvent struct {
	ID      string    `json:"id"`
	TaskID  string    `json:"taskId"`
	Kind    string    `json:"kind"`
	Type    string    `json:"type"`
	At      time.Time `json:"at"`
	StageID string    `json:"stageId,omitempty"`
	Tool    string    `json:"tool,omitempty"`
	Attempt int       `json:"attempt,omitempty"`
	Status  string    `json:"status,omitempty"`
}

const (
	monitorHistoryCapacity = 1024
	monitorTimelineLimit   = 120
)

type scopedMonitorEvent struct {
	scope EventScope
	event MonitorTimelineEvent
}

type monitorHistory struct {
	mu    sync.Mutex
	items []scopedMonitorEvent
	next  int
}

func (h *monitorHistory) record(scope EventScope, event MonitorTimelineEvent) (MonitorTimelineEvent, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	id, err := uuid.NewV7()
	if err != nil {
		return MonitorTimelineEvent{}, err
	}
	event.ID = id.String()
	entry := scopedMonitorEvent{scope, event}
	if len(h.items) < monitorHistoryCapacity {
		h.items = append(h.items, entry)
	} else {
		h.items[h.next] = entry
	}
	h.next = (h.next + 1) % monitorHistoryCapacity
	return event, nil
}

// MonitorTimeline returns the most recent process-local events for this project and owner.
func (s *Service) MonitorTimeline(scope EventScope) []MonitorTimelineEvent {
	return s.monitorHistory.recent(scope, "")
}

// MonitorTaskTimeline returns the recent events belonging to one task in this scope.
func (s *Service) MonitorTaskTimeline(scope EventScope, taskID string) []MonitorTimelineEvent {
	return s.monitorHistory.recent(scope, taskID)
}

func (h *monitorHistory) recent(scope EventScope, taskID string) []MonitorTimelineEvent {
	h.mu.Lock()
	defer h.mu.Unlock()

	items := make([]MonitorTimelineEvent, 0)
	for offset := 1; offset <= len(h.items) && len(items) < monitorTimelineLimit; offset++ {
		entry := h.items[(h.next+monitorHistoryCapacity-offset)%monitorHistoryCapacity]
		if entry.scope == scope && (taskID == "" || entry.event.TaskID == taskID) {
			items = append(items, entry.event)
		}
	}
	return items
}

type monitorTimeline struct {
	taskID string
	spec   TaskSpec
	stage  string
	tools  map[string]bool
}

func newMonitorTimeline(taskID string, spec TaskSpec) *monitorTimeline {
	monitor := &monitorTimeline{taskID: taskID, spec: spec, tools: map[string]bool{
		"read": true, "write": true, "edit": true, "bash": true, "grep": true, "find": true, "ls": true, "ask_user": true,
	}}
	for _, name := range spec.ActiveTools {
		monitor.tools[name] = true
	}
	for _, stage := range spec.Stages {
		for _, name := range stage.Tools {
			monitor.tools[name] = true
		}
	}
	for _, decl := range spec.CustomTools {
		raw, err := json.Marshal(decl)
		var tool struct{ Name string }
		if err == nil && json.Unmarshal(raw, &tool) == nil && tool.Name != "" {
			monitor.tools[tool.Name] = true
		}
	}
	return monitor
}

func (m *monitorTimeline) event(kind string, raw json.RawMessage) (MonitorTimelineEvent, bool) {
	switch kind {
	case "stage_start", "stage_end", "stage_failed", "stage_blocked",
		"turn_start", "turn_end", "model_retry_start", "model_retry_end",
		"execution_retry", "submission_retry", "tool_start", "tool_end",
		"compaction_start", "compaction_end", "idle_timeout", "stream_error", "task_end":
	default:
		return MonitorTimelineEvent{}, false
	}

	var input struct {
		StageID  string `json:"stageId"`
		ToolName string `json:"toolName"`
		Attempt  int    `json:"attempt"`
		Success  bool   `json:"success"`
		IsError  bool   `json:"isError"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return MonitorTimelineEvent{}, false
	}
	if input.StageID != "" && slices.ContainsFunc(m.spec.Stages, func(stage Stage) bool { return stage.ID == input.StageID }) {
		m.stage = input.StageID
	}
	ev := MonitorTimelineEvent{
		TaskID: m.taskID, Kind: m.spec.Type, Type: kind, At: time.Now().UTC(), StageID: m.stage,
	}
	if kind == "tool_start" || kind == "tool_end" {
		if m.tools[input.ToolName] {
			ev.Tool = input.ToolName
		}
	}
	switch kind {
	case "tool_end":
		ev.Status = monitorOutcome(!input.IsError)
	case "model_retry_end":
		ev.Status = monitorOutcome(input.Success)
		ev.Attempt = max(0, input.Attempt)
	case "model_retry_start", "execution_retry", "submission_retry":
		ev.Attempt = max(0, input.Attempt)
	case "task_end":
		switch input.Status {
		case "success", "error", "canceled":
			ev.Status = input.Status
		}
	}
	return ev, true
}

func monitorOutcome(success bool) string {
	if success {
		return "success"
	}
	return "error"
}
