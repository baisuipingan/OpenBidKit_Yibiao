package outline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOriginalOutlineTechnicalModeNormalizesUnsupportedTemplate(t *testing.T) {
	source := []byte("# 技术正文\n## 施工准备\n# 目录\n# 人工附页\n# 响应表\n# 其他材料")
	output := []byte(`{"headings":[
		{"line":1,"title":"技术正文","content_mode":"template-fill"},
		{"line":2,"title":"施工准备","content_mode":"template-fill"},
		{"line":3,"title":"目录","content_mode":"directory-generate"},
		{"line":4,"title":"人工附页","content_mode":"manual-fill"},
		{"line":5,"title":"响应表","content_mode":"rule-page","rule_basis":"technical"},
		{"line":6,"title":"其他材料","content_mode":"other"}
	]}`)
	for mode, expected := range map[string]string{
		"standalone-technical": "ai-generate",
		"standalone-business":  "template-fill",
		"response-file":        "template-fill",
	} {
		t.Run(mode, func(t *testing.T) {
			workspace := t.TempDir()
			if err := os.WriteFile(filepath.Join(workspace, originalOutlineFile), output, 0600); err != nil {
				t.Fatal(err)
			}
			if err := originalOutlineValidator(source, mode, "合成项目", 3)(t.Context(), workspace); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(workspace, OutlineFile))
			if err != nil {
				t.Fatal(err)
			}
			var result struct {
				Outline []*Node `json:"outline"`
			}
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			var modes []string
			for _, entry := range FlattenNodes(result.Outline) {
				modes = append(modes, entry.Node.ContentMode)
			}
			if !slices.Equal(modes, []string{"", expected, "directory-generate", "manual-fill", "rule-page", "other"}) ||
				result.Outline[3].RuleBasis != "technical" {
				t.Fatalf("unexpected processing modes or rule basis: %v", modes)
			}
		})
	}
}

func TestOriginalOutlineUsesSourceOrderAndHeadingLevels(t *testing.T) {
	t.Parallel()
	source := []byte(strings.Join([]string{
		"# 测试文件封面", "# 第一章 施工部署", "## 总体准备", "### 场地准备",
		"#### 设备布置", "##### 设备清单", "###### 配置说明", "## 同名标题",
		"~~~markdown", "## 围栏里的文本", "~~~", "# 第二章 质量管理", "## 同名标题",
	}, "\n"))
	selection := originalHeadingSelection{
		ExcludedLines: []int{1},
		Headings: []originalHeading{
			{Line: 13, Title: "同名标题", Level: 1},
			{Line: 7, Title: "配置说明", Level: 1},
			{Line: 12, Title: "质量管理", Level: 6},
			{Line: 2, Title: "第九章 施工部署", Level: 6},
			{Line: 8, Title: "同名标题", Level: 1},
			{Line: 6, Title: "设备清单", Level: 1},
			{Line: 5, Title: "设备布置", Level: 1},
			{Line: 4, Title: "场地准备", Level: 1},
			{Line: 3, Title: "总体准备", Level: 1},
		},
	}
	output, err := json.Marshal(selection)
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := buildOriginalOutline(source, output, 6)
	if err != nil {
		t.Fatal(err)
	}
	flat := FlattenNodes(nodes)
	expectedTitles := []string{"施工部署", "总体准备", "场地准备", "设备布置", "设备清单", "配置说明", "同名标题", "质量管理", "同名标题"}
	expectedLevels := []int{1, 2, 3, 4, 5, 6, 2, 1, 2}
	if len(flat) != len(expectedTitles) {
		t.Fatalf("got %d nodes, want %d", len(flat), len(expectedTitles))
	}
	for i, item := range flat {
		if item.Node.Title != expectedTitles[i] || item.Level != expectedLevels[i] {
			t.Errorf("node %d = %q at %d, want %q at %d", i, item.Node.Title, item.Level, expectedTitles[i], expectedLevels[i])
		}
		if len(item.Node.Children) == 0 && item.Node.ContentMode != "ai-generate" {
			t.Errorf("leaf %q has mode %q", item.Node.Title, item.Node.ContentMode)
		}
		if len(item.Node.Children) != 0 && item.Node.ContentMode != "" {
			t.Errorf("parent %q has mode %q", item.Node.Title, item.Node.ContentMode)
		}
	}
}

func TestOriginalOutlineValidatesSourceLocations(t *testing.T) {
	t.Parallel()
	source := []byte("# 第一章 原方案\n（一）原文无样式小节\n### 细目\n")
	for _, tc := range []struct {
		name      string
		output    string
		wantError string
	}{
		{
			name:   "unformatted heading recovered between anchors",
			output: `{"headings":[{"line":1,"title":"原方案"},{"line":2,"title":"原文无样式小节","level":2},{"line":3,"title":"细目"}]}`,
		},
		{
			name:      "unformatted heading cannot sever an explicit branch",
			output:    `{"headings":[{"line":1,"title":"原方案"},{"line":2,"title":"原文无样式小节","level":1},{"line":3,"title":"细目"}]}`,
			wantError: "保留在第 1 行标题的下级",
		},
		{
			name:      "no fabricated or shortened title",
			output:    `{"headings":[{"line":1,"title":"方案"},{"line":3,"title":"细目"}]}`,
			wantError: "未找到完整标题",
		},
		{
			name:      "no silently discarded explicit heading",
			output:    `{"headings":[{"line":1,"title":"原方案"}]}`,
			wantError: "第 3 行的 Markdown 标题未经处理",
		},
		{
			name:      "no duplicate source line",
			output:    `{"headings":[{"line":1,"title":"原方案"},{"line":3,"title":"细目"},{"line":3,"title":"细目"}]}`,
			wantError: "超出范围或重复",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes, err := buildOriginalOutline(source, []byte(tc.output), 6)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("got %v, want an error containing %q", err, tc.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			flat := FlattenNodes(nodes)
			if len(flat) != 3 || flat[2].Level != 3 {
				t.Fatalf("expected original root, recovered child, and explicit grandchild: %+v", flat)
			}
		})
	}
}

func TestOriginalOutlineDistinguishesMarkdownBlocks(t *testing.T) {
	t.Parallel()
	source := []byte("原方案主标题\n======\n\n<table>\n# 表格中的伪标题\n</table>\n<!--\n# 注释里的伪标题\n-->\n<pre>\n# 示例里的伪标题\n</pre>\n\n子标题\n------\n\n## 另一个子标题 ##\n")
	result := []byte(`{"headings":[{"line":1,"title":"原方案主标题"},{"line":14,"title":"子标题"},{"line":17,"title":"另一个子标题"}]}`)
	nodes, err := buildOriginalOutline(source, result, 6)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || len(nodes[0].Children) != 2 {
		t.Fatalf("expected one root with two children, got %+v", FlattenNodes(nodes))
	}
	result = []byte(`{"headings":[{"line":1,"title":"原方案主标题"},{"line":5,"title":"表格中的伪标题","level":2},{"line":14,"title":"子标题"},{"line":17,"title":"另一个子标题"}]}`)
	_, err = buildOriginalOutline(source, result, 6)
	if err == nil || !strings.Contains(err.Error(), "第 5 行未找到完整标题") {
		t.Fatalf("expected selected HTML block content to be rejected, got %v", err)
	}
}
