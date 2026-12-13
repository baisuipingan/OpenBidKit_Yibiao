package handler

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"milobid-web/internal/service/agent"
)

func TestOutlineWordLimitsUseDatabaseIntegers(t *testing.T) {
	options := map[string]any{
		"minimumWords": int32(300),
		"maximumWords": int32(1200),
		"sectionWords": int32(180),
	}
	if got := [3]int{
		pickInt(options, "minimumWords"), pickInt(options, "maximumWords"), pickInt(options, "sectionWords"),
	}; got != [3]int{300, 1200, 180} {
		t.Fatalf("outline word limits = %v, want [300 1200 180]", got)
	}
}

func TestOutlineMarkDoneClearsFindRunning(t *testing.T) {
	h := &Task{tasks: make(map[string]*taskRecord)}
	taskID := "a177e8ee-77ca-425a-b754-c12987839c5f"
	h.tasks[taskID] = &taskRecord{
		TaskID:    taskID,
		Type:      "outline-generation",
		Status:    "running",
		StartedAt: time.Now(),
	}
	if got := h.findRunning("outline-generation"); got != taskID {
		t.Fatalf("findRunning=%q", got)
	}
	h.MarkDone(taskID, "success")
	if got := h.findRunning("outline-generation"); got != "" {
		t.Fatalf("still running after MarkDone: %q", got)
	}
}

func TestOutlineStartPayloadShape(t *testing.T) {
	runningTask := map[string]any{
		"task_id":  "task-1",
		"type":     "outline-generation",
		"status":   "running",
		"progress": 5,
		"logs":     []string{"目录生成任务已启动"},
	}
	payload := map[string]any{
		"task": runningTask,
		"technicalPlanPatch": map[string]any{
			"outlineGenerationTask": runningTask,
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	patch := decoded["technicalPlanPatch"].(map[string]any)
	task := patch["outlineGenerationTask"].(map[string]any)
	if task["status"] != "running" || task["progress"].(float64) != 5 {
		t.Fatalf("%#v", task)
	}
}

func TestContentMarkDoneClearsFindRunning(t *testing.T) {
	h := &Task{tasks: make(map[string]*taskRecord)}
	h.tasks["c1"] = &taskRecord{TaskID: "c1", Type: "content-generation", Status: "running"}
	h.MarkDone("c1", "error")
	if h.findRunning("content-generation") != "" {
		t.Fatal("content lock not cleared")
	}
}

func TestOutlineProgressTrackerAdvancesWithinStageAndAcrossStages(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	tracker := newOutlineProgressTracker()
	tracker.now = func() time.Time { return now }

	// Stage 0 start should immediately move off 5% to 10%.
	p, msg, ok := tracker.consume(agent.TaskEvent{
		Type: "stage_start",
		Data: json.RawMessage(`{"stageId":"score-analysis","stageIndex":0,"stageCount":5}`),
	})
	if !ok || p != 10 || msg != "分析技术评分要求" {
		t.Fatalf("stage 0 start = (%d, %q, %t), want (10, 分析技术评分要求, true)", p, msg, ok)
	}

	// Tool call within throttling window is skipped unless urgent.
	now = now.Add(500 * time.Millisecond)
	if _, _, ok := tracker.consume(agent.TaskEvent{
		Type: "tool_start",
		Data: json.RawMessage(`{"toolName":"read","args":{"path":"评分办法与投标要求.md"}}`),
	}); ok {
		t.Fatal("expected non-urgent tool_start inside throttle window to be skipped")
	}

	// After throttle window, tool_start advances progress and reports activity.
	now = now.Add(2 * time.Second)
	p, msg, ok = tracker.consume(agent.TaskEvent{
		Type: "tool_start",
		Data: json.RawMessage(`{"toolName":"read","args":{"path":"评分办法与投标要求.md"}}`),
	})
	if !ok || p != 11 || !strings.Contains(msg, "评分办法与投标要求") {
		t.Fatalf("tool_start read = (%d, %q, %t)", p, msg, ok)
	}

	// Writing stage artifact is urgent and advances even without waiting.
	p, msg, ok = tracker.consume(agent.TaskEvent{
		Type: "tool_start",
		Data: json.RawMessage(`{"toolName":"write","args":{"path":"score-analysis.md"}}`),
	})
	if !ok || p != 12 || !strings.Contains(msg, "写入技术评分分析") {
		t.Fatalf("tool_start write = (%d, %q, %t)", p, msg, ok)
	}

	// Retries are urgent and never exceed stage ceiling (24 for stage 0 of 5).
	for range 20 {
		now = now.Add(2 * time.Second)
		p, msg, ok = tracker.consume(agent.TaskEvent{
			Type: "model_retry_start",
			Data: json.RawMessage(`{}`),
		})
		if !ok || p > 24 || !strings.Contains(msg, "模型服务繁忙") {
			t.Fatalf("retry event = (%d, %q, %t)", p, msg, ok)
		}
	}

	// Stage 1 start jumps to 26%.
	p, msg, ok = tracker.consume(agent.TaskEvent{
		Type: "stage_start",
		Data: json.RawMessage(`{"stageId":"initial-outline","stageIndex":1,"stageCount":5}`),
	})
	if !ok || p != 26 || msg != "编制一级目录" {
		t.Fatalf("stage 1 start = (%d, %q, %t), want (26, 编制一级目录, true)", p, msg, ok)
	}
}
