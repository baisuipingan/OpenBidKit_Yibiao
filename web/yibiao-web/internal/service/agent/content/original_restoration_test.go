package content

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/textutil"
)

func TestSemanticOriginalRestorationSavesSourceRanges(t *testing.T) {
	source := []byte("# 现场服务\n原有服务内容。\n| 工作项 | 参数 |\n| --- | --- |\n| 保养 | 維護-781 |\n\n# 旧封面\n旧单位名称。\n")
	result := `{
		"assignments": [{"node_id":"n-1","source_ranges":[{"start_line":1,"end_line":5}],"heading_lines":[1]}],
		"unassigned": [{"start_line":7,"end_line":8,"reason":"旧项目封面"}]
	}`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, originalRestorationResult), []byte(result), 0600); err != nil {
		t.Fatal(err)
	}
	saved, err := saveOriginalRestoration(dir, source, []Section{{NodeID: "n-1", Title: "现场服务"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	expected := "原有服务内容。\n| 工作项 | 参数 |\n| --- | --- |\n| 保养 | 維護-781 |"
	body, err := os.ReadFile(filepath.Join(dir, "restored-original", "n-1.md"))
	if err != nil || string(body) != expected {
		t.Fatalf("unexpected restored body: %q, %v", body, err)
	}
	if saved.Stats.SourceHash != storage.HashBytes(source) ||
		saved.Stats.RestoredWords != textutil.CountReadableWords(expected) ||
		saved.Stats.TotalWords != textutil.CountReadableWords(string(source)) ||
		saved.Stats.Rate == nil || *saved.Stats.Rate <= 0 || *saved.Stats.Rate >= 100 {
		t.Fatalf("invalid stats: %+v", saved.Stats)
	}
	manifest, err := json.Marshal(Manifest{
		TaskID: "test-run", OriginalPlanHash: saved.Stats.SourceHash,
		Generated: []SectionState{{NodeID: "n-1", Title: "现场服务", Status: "pending"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{ManifestFile: manifest, originalPlanFile: source} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	scan, err := (&Runner{}).ScanResumeState(dir)
	if err != nil || scan.Restoration == nil || scan.Restoration.RestoredWords != saved.Stats.RestoredWords {
		t.Fatalf("restoration was not recovered from the canonical checkpoint: %+v, %v", scan, err)
	}
	if err := os.WriteFile(filepath.Join(dir, restoredOriginalIndex), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	scan, err = (&Runner{}).ScanResumeState(dir)
	if err != nil || scan.Restoration != nil {
		t.Fatalf("recovered stats from a changed checkpoint: %+v, %v", scan, err)
	}
}

func TestSemanticOriginalRestorationRejectsBrokenCoverage(t *testing.T) {
	source := []byte("# 原章节\n| 工作项 | 参数 |\n| --- | --- |\n| 保养 | 維護-781 |\n\n假设项目。\n")
	sections := []Section{{NodeID: "n-1", Title: "原章节"}}
	cases := []struct {
		name, response, expected string
	}{
		{"split table", `{"assignments":[{"node_id":"n-1","source_ranges":[{"start_line":1,"end_line":3},{"start_line":4,"end_line":4}],"heading_lines":[]}],"unassigned":[{"start_line":6,"end_line":6,"reason":"旧项目"}]}`, "表格被拆分"},
		{"overlap", `{"assignments":[{"node_id":"n-1","source_ranges":[{"start_line":1,"end_line":4}],"heading_lines":[]}],"unassigned":[{"start_line":4,"end_line":6,"reason":"旧项目"}]}`, "多次分配"},
		{"missing material", `{"assignments":[{"node_id":"n-1","source_ranges":[{"start_line":1,"end_line":4}],"heading_lines":[]}],"unassigned":[]}`, "缺少去向"},
		{"removed body", `{"assignments":[{"node_id":"n-1","source_ranges":[{"start_line":1,"end_line":4}],"heading_lines":[2]}],"unassigned":[{"start_line":6,"end_line":6,"reason":"旧项目"}]}`, "标题行"},
		{"unknown node", `{"assignments":[{"node_id":"错","source_ranges":[{"start_line":1,"end_line":4}],"heading_lines":[]}],"unassigned":[{"start_line":6,"end_line":6,"reason":"旧项目"}]}`, "ID 无效"},
		{"missing source ranges field", `{"assignments":[{"node_id":"n-1","heading_lines":[]}],"unassigned":[{"start_line":1,"end_line":6,"reason":"未采用"}]}`, "source_ranges"},
		{"heading outside empty source ranges", `{"assignments":[{"node_id":"n-1","source_ranges":[],"heading_lines":[1]}],"unassigned":[]}`, "source_ranges"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := validateOriginalRestoration(source, []byte(tc.response), sections); err == nil || !strings.Contains(err.Error(), tc.expected) {
				t.Fatalf("expected %q, received %v", tc.expected, err)
			}
		})
	}
}

func TestSemanticOriginalRestorationSkipsEmptyAssignmentsWithoutLosingCoverage(t *testing.T) {
	source := []byte("# 工程说明\n现场巡检。\n")
	sections := []Section{{NodeID: "n-1", Title: "工程说明"}, {NodeID: "n-2", Title: "培训计划"}}
	const assignment = `{"node_id":"n-1","source_ranges":[{"start_line":1,"end_line":2}]}`
	const empty = `{"node_id":"n-2","source_ranges":[],"heading_lines":[]} `
	response := []byte(`{"assignments":[` + assignment + "," + empty + `],"unassigned":[]}`)
	saved, err := validateOriginalRestoration(source, response, sections)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Sections) != 1 || saved.Sections[0].Body != strings.TrimSpace(string(source)) || saved.Sections[0].HeadingLines == nil {
		t.Fatalf("unexpected restored sections: %+v", saved.Sections)
	}
	response = []byte(`{"assignments":[` + empty + `],"unassigned":[]}`)
	if _, err := validateOriginalRestoration(source, response, sections); err == nil || !strings.Contains(err.Error(), "缺少去向") {
		t.Fatalf("empty source assignment cannot cover original text: %v", err)
	}
}

func TestOriginalRestorationLineViewsKeepPhysicalLineNumbers(t *testing.T) {
	line := strings.Repeat("施工🙂", 6000)
	files := make(map[string][]byte)
	prepareOriginalRestorationViews(files, []byte(line+"\r\n下一行"))
	var rebuilt strings.Builder
	var nextLine bool
	for _, name := range []string{"original-plan-numbered-part-001.md", "original-plan-numbered-part-002.md"} {
		raw := files[name]
		if !utf8.Valid(raw) || len(raw) > 40*1024 || !strings.Contains(string(files[originalRestorationIndex]), name) {
			t.Fatalf("invalid numbered shard %s", name)
		}
		for _, row := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
			label, fragment, found := strings.Cut(row, " | ")
			switch {
			case found && strings.HasPrefix(label, "L000001["):
				rebuilt.WriteString(fragment)
			case label == "L000002" && fragment == "下一行":
				nextLine = true
			default:
				t.Fatalf("unexpected original line label %q", label)
			}
		}
	}
	if rebuilt.String() != line || !nextLine {
		t.Fatal("the view changed source text or line numbers")
	}
}

func TestSemanticOriginalRestorationCountsTextOutsideFencedCode(t *testing.T) {
	source := []byte("仅保留正文\n```\n英文代码 account 123\n```\n<!-- 另一段注释 -->\n")
	sections := []Section{{NodeID: "n-1", Title: "原章节"}}
	split := `{"assignments":[{"node_id":"n-1","source_ranges":[{"start_line":3,"end_line":3}],"heading_lines":[]}],"unassigned":[{"start_line":1,"end_line":2,"reason":"未采用"},{"start_line":4,"end_line":5,"reason":"未采用"}]}`
	if _, err := validateOriginalRestoration(source, []byte(split), sections); err == nil || !strings.Contains(err.Error(), "代码块或注释被拆分") {
		t.Fatalf("expected protected code block rejection, got %v", err)
	}
	full := `{"assignments":[{"node_id":"n-1","source_ranges":[{"start_line":1,"end_line":4}],"heading_lines":[]}],"unassigned":[{"start_line":5,"end_line":5,"reason":"注释"}]}`
	saved, err := validateOriginalRestoration(source, []byte(full), sections)
	if err != nil {
		t.Fatal(err)
	}
	words := textutil.CountReadableWords("仅保留正文")
	if saved.Stats.TotalWords != words || saved.Stats.RestoredWords != words || saved.Stats.Rate == nil || *saved.Stats.Rate != 100 {
		t.Fatalf("unexpected source coverage: %+v", saved.Stats)
	}
}
