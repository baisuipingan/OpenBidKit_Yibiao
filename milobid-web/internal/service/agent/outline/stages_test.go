package outline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTargetAILeafCount(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		minimum, maximum, section int
		want                      int
	}{
		{name: "mixed tender fixture", minimum: 300, maximum: 1200, section: 180, want: 5},
		{name: "minimum only", minimum: 350, section: 180, want: 4},
		{name: "maximum only", maximum: 1200, section: 180, want: 4},
		{name: "small maximum", maximum: 200, section: 180, want: 1},
		{name: "desktop section default", minimum: 3000, maximum: 6000, want: 2},
		{name: "no total target", section: 180},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := targetAILeafCount(StartOptions{MinimumWords: tc.minimum, MaximumWords: tc.maximum, SectionWords: tc.section}); got != tc.want {
				t.Fatalf("leaf target = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestMixedOutlineExpansionPromptPreservesTenderAndOriginalStructure(t *testing.T) {
	opts := StartOptions{
		Mode: "response-file", Expansion: "ai-complement", OriginalMarkdownPath: "original.md", MaxLevels: 3,
		MinimumWords: 300, MaximumWords: 1200, SectionWords: 180,
		ReviewSelection: func(_ context.Context, _ string, selection Selection) (Selection, error) {
			return selection, nil
		},
	}
	for _, stage := range generationStages(opts) {
		if stage.ID == wordAdjustmentID {
			continue // Its prompt is produced after validating the expanded tree and receiving the answer.
		}
		if !strings.Contains(stage.Prompt, "最少 300 字，最多 1200 字，每个 AI 小节计划 180 字") {
			t.Errorf("%s is missing saved word limits", stage.ID)
		}
		if stage.ID == "score-analysis" || stage.ID == "initial-outline" {
			if strings.Contains(stage.Prompt, "字数编排目标约为") || strings.Contains(stage.Prompt, "保留这些章节的原标题") {
				t.Errorf("%s received rules for confirmed technical expansion", stage.ID)
			}
			continue
		}
		for _, phrase := range []string{
			"初始阶段的格式提取规则只约束从招标原件取得的目录",
			"招标文件明确限制章内分节或层级时遵守该限制",
			"保留这些章节的原标题及相对次序",
			"实际的 children 节点",
			"目标约为 5 个",
			"保留其标题、顺序及商务叶子的处理方式",
		} {
			if !strings.Contains(stage.Prompt, phrase) {
				t.Errorf("%s prompt omitted %q", stage.ID, phrase)
			}
		}
	}
}

func TestConfirmedOutlineMayKeepTechnicalLeaf(t *testing.T) {
	workspace := t.TempDir()
	confirmed := Selection{
		Items: []*SelectionItem{
			{ID: "technical", Title: "现场巡检方案", ContentMode: "ai-generate"},
			{ID: "business", Title: "商务承诺书", ContentMode: "template-fill"},
		},
		SelectedIDs: []string{"technical", "business"},
	}
	for _, tc := range []struct {
		name      string
		body      string
		wantError bool
	}{
		{name: "unexpanded technical chapter", body: `{"outline":[{"title":"现场巡检方案","content_mode":"ai-generate"},{"title":"商务承诺书","content_mode":"template-fill"}]}`},
		{name: "protected business root", body: `{"outline":[{"title":"现场巡检方案","content_mode":"ai-generate"},{"title":"商务条款","content_mode":"template-fill"}]}`, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(workspace, OutlineFile), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			nodes, err := readStageOutline(workspace, OutlineFile, 3)
			if err != nil {
				t.Fatal(err)
			}
			if err := validateConfirmedNodes(confirmed.SelectedItems(), nodes); (err != nil) != tc.wantError {
				t.Fatalf("validate confirmed outline = %v, want error: %t", err, tc.wantError)
			}
		})
	}
}

func TestScoreAnalysisPrefersConfirmedBidRequirementsWhenAvailable(t *testing.T) {
	withConfirmed := generationStages(StartOptions{
		Mode:            "standalone-technical",
		MaxLevels:       4,
		BidRequirements: "## 技术评分\n1. 施工组织方案（20分）",
	})
	if len(withConfirmed) == 0 || withConfirmed[0].ID != "score-analysis" {
		t.Fatalf("expected score-analysis first stage, got %+v", withConfirmed)
	}
	if !strings.Contains(withConfirmed[0].Prompt, "评分办法与投标要求.md") || !strings.Contains(withConfirmed[0].Prompt, "无需通读整份 tender.md") {
		t.Fatalf("expected confirmed bid requirements shortcut in prompt: %s", withConfirmed[0].Prompt)
	}

	withoutConfirmed := generationStages(StartOptions{
		Mode:      "standalone-technical",
		MaxLevels: 4,
	})
	if strings.Contains(withoutConfirmed[0].Prompt, "无需通读整份 tender.md") {
		t.Fatalf("unexpected shortcut without confirmed bid requirements: %s", withoutConfirmed[0].Prompt)
	}
}
