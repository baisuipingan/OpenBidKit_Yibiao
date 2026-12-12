package bidanalysis

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestScanWorkspaceProgressDetectsWrittenItemsAndCleansJSON(t *testing.T) {
	dir := t.TempDir()
	itemsDir := filepath.Join(dir, "items")
	if err := os.MkdirAll(itemsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	jsonContent := "```json\n{\"project_name\":\"示范工程\",\"project_number\":\"ZB-001\"}\n```"
	if err := os.WriteFile(filepath.Join(itemsDir, "projectInfo.json"), []byte(jsonContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(itemsDir, "projectBackground.md"), []byte("# 项目背景\n用于测试实时进度"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 空文件不应算作完成
	if err := os.WriteFile(filepath.Join(itemsDir, "partAInfo.json"), []byte("   \n"), 0o644); err != nil {
		t.Fatal(err)
	}

	items := []Item{
		{ID: "projectInfo", Label: "项目信息", Output: "json"},
		{ID: "partAInfo", Label: "甲方信息", Output: "json"},
		{ID: "projectBackground", Label: "项目背景", Output: "markdown"},
	}

	completed, done := ScanWorkspaceProgress(dir, items)
	if done != 2 {
		t.Fatalf("done = %d, want 2", done)
	}
	if len(completed) != 2 {
		t.Fatalf("len(completed) = %d, want 2", len(completed))
	}
	if !json.Valid([]byte(completed["projectInfo"].Content)) {
		t.Fatalf("expected cleaned valid JSON, got %q", completed["projectInfo"].Content)
	}
	if completed["projectBackground"].Status != "success" {
		t.Fatalf("projectBackground status = %q", completed["projectBackground"].Status)
	}
}

func TestExtractToolActivityRecognizesItemWritesAndReads(t *testing.T) {
	items := []Item{
		{ID: "projectInfo", Label: "项目信息", Output: "json"},
		{ID: "technicalRequirements", Label: "技术需求", Output: "markdown"},
	}

	writeEv := json.RawMessage(`{"toolName":"write","args":{"path":"items/technicalRequirements.md","content":"..."}}`)
	id, label, hint, isWrite := extractToolActivity(writeEv, items)
	if !isWrite || id != "technicalRequirements" || label != "技术需求" || hint != "" {
		t.Fatalf("unexpected write activity: id=%q label=%q hint=%q isWrite=%v", id, label, hint, isWrite)
	}

	readEv := json.RawMessage(`{"toolName":"read","args":{"path":"tender.md"}}`)
	id, label, hint, isWrite = extractToolActivity(readEv, items)
	if isWrite || id != "" || label != "" || hint == "" {
		t.Fatalf("unexpected read activity: id=%q label=%q hint=%q isWrite=%v", id, label, hint, isWrite)
	}
}

func TestComputeRunningProgressBounds(t *testing.T) {
	if got := computeRunningProgress(0, 18, false); got != 0 {
		t.Fatalf("idle = %d, want 0", got)
	}
	if got := computeRunningProgress(0, 18, true); got != 5 {
		t.Fatalf("active 0/18 = %d, want 5", got)
	}
	if got := computeRunningProgress(9, 18, true); got != 50 {
		t.Fatalf("9/18 = %d, want 50", got)
	}
	if got := computeRunningProgress(18, 18, true); got != 95 {
		t.Fatalf("18/18 while running = %d, want 95", got)
	}
}
