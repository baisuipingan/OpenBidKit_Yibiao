package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecoverCompleteBidAnalysisWorkspaceWithoutSession(t *testing.T) {
	dir := t.TempDir()
	items := filepath.Join(dir, "items")
	if err := os.Mkdir(items, 0700); err != nil {
		t.Fatal(err)
	}
	selected := []string{"projectOverview", "projectInfo"}
	overview := filepath.Join(items, "projectBackground.md")
	if err := os.WriteFile(overview, []byte("测试工程项目概述以及招标范围。"), 0600); err != nil {
		t.Fatal(err)
	}
	if completed := completedBidAnalysisWorkspaceAt(dir, selected); !completed.IsZero() {
		t.Fatal("incomplete workspace was treated as successful")
	}
	projectInfo := filepath.Join(items, "projectInfo.json")
	if err := os.WriteFile(projectInfo, []byte(`{"project_name":"测试"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if completed := completedBidAnalysisWorkspaceAt(dir, selected); !completed.IsZero() {
		t.Fatal("invalid JSON fields were treated as successful")
	}
	if err := os.WriteFile(projectInfo, []byte(`{"project_name":"测试","project_number":"1","project_type":"工程","project_budget":"未提及","project_address":"未提及"}`), 0600); err != nil {
		t.Fatal(err)
	}
	lastWrite := time.Now().Add(time.Minute).Truncate(time.Second)
	if err := os.Chtimes(projectInfo, lastWrite, lastWrite); err != nil {
		t.Fatal(err)
	}
	if completed := completedBidAnalysisWorkspaceAt(dir, selected); !completed.Equal(lastWrite) {
		t.Fatalf("completed at %v, want latest result write %v", completed, lastWrite)
	}
}
