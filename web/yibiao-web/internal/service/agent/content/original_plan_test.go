package content

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestOriginalPlanRangesDisambiguateParentAndPreserveTableBounds(t *testing.T) {
	source := []byte(strings.Join([]string{
		"# 第一章 实施与交付",
		"## 1.1 现场核验",
		"**原文材料**",
		"| 字段 | 原有数据 |",
		"| --- | --- |",
		"| 规格 | 长焦核验-781 |",
		"## 1.2 施工方案",
		"本节无关。",
		"# 第二章 运行支持",
		"## 2.1 现场核验",
		"运营内容。",
	}, "\r\n"))
	got := formatOriginalPlanRanges(source, []Section{
		{NodeID: "delivery", Title: "现场核验", Path: "实施与交付 > 现场核验"},
		{NodeID: "operations", Title: "现场核验", Path: "运行支持 > 现场核验"},
		{NodeID: "ambiguous", Title: "现场核验", Path: "现场核验"},
	})
	for _, want := range []string{`"delivery"：读取原方案第 3–6 行`, `"operations"：读取原方案第 11–11 行`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "ambiguous") {
		t.Errorf("ambiguous heading should not be assigned: %q", got)
	}
}

func TestResumePinsWorkspaceOriginalPlan(t *testing.T) {
	dir := t.TempDir()
	source := []byte("# 原始标题\n可信内容\n")
	hash := storage.HashBytes(source)
	manifest := `{"taskId":"task","originalPlanHash":"` + hash + `","generated":[]}`
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, originalPlanFile)
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	runner := &Runner{}
	got, err := runner.ScanResumeState(dir)
	if err != nil || got.OriginalPlanHash != hash {
		t.Fatalf("scan = %+v, err = %v", got, err)
	}
	if err := os.WriteFile(path, []byte("已变更"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.ScanResumeState(dir); err == nil {
		t.Fatal("expected changed workspace original plan to reject resume")
	}
}
