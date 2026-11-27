package handler

import (
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/imageplan"
)

func TestApplyContentPlanDefaultsUsesWordSnapshotAndFacts(t *testing.T) {
	req := &generateRequest{}
	state := &service.PlanState{
		OutlineWordControlSnapshot: map[string]any{
			"minimumWords": 2000,
			"maximumWords": 2000,
			"sectionWords": 500,
		},
		GlobalFacts: []any{
			map[string]any{"id": "team", "title": "项目角色", "content": "- 项目经理：按要求配备。"},
		},
	}
	facts := applyContentPlanDefaults(req, state)
	if req.TotalWords != 2000 {
		t.Fatalf("TotalWords=%d", req.TotalWords)
	}
	// 有总量时不把 sectionWords 写成每节目标，留给 collectSections 均分。
	if req.TargetWordsPerSection != 0 {
		t.Fatalf("TargetWordsPerSection=%d want 0", req.TargetWordsPerSection)
	}
	if !strings.Contains(facts, "项目角色") || !strings.Contains(facts, "项目经理") {
		t.Fatalf("facts=%q", facts)
	}
}

func TestApplyContentPlanDefaultsUsesSectionWordsWithoutTotal(t *testing.T) {
	req := &generateRequest{}
	state := &service.PlanState{
		OutlineWordControlSnapshot: map[string]any{
			"sectionWords": 500,
		},
	}
	_ = applyContentPlanDefaults(req, state)
	if req.TotalWords != 0 || req.TargetWordsPerSection != 500 {
		t.Fatalf("%+v", req)
	}
}

func TestApplyContentPlanDefaultsKeepsExplicitRequestValues(t *testing.T) {
	req := &generateRequest{TotalWords: 100, TargetWordsPerSection: 40}
	state := &service.PlanState{
		OutlineWordControlSnapshot: map[string]any{
			"minimumWords": 2000,
			"sectionWords": 500,
		},
	}
	_ = applyContentPlanDefaults(req, state)
	if req.TotalWords != 100 || req.TargetWordsPerSection != 40 {
		t.Fatalf("%+v", req)
	}
}

func TestContentImagePlanPromptUsesSavedHTMLImageTypes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		title string
		kind  string
		types map[string]any
		want  string
	}{
		{name: "custom types", title: "项目组织架构", kind: imageplan.KindHTML, types: map[string]any{"htmlImageTypes": "  工序带宽图、分阶段对比图  "}, want: "工序带宽图、分阶段对比图"},
		{name: "default types for existing projects", title: "项目组织架构", kind: imageplan.KindHTML, want: defaultHTMLImageTypes},
		{name: "empty custom types", title: "项目组织架构", kind: imageplan.KindHTML, types: map[string]any{"htmlImageTypes": " \t "}},
		{name: "Mermaid only", title: "项目组织架构", kind: imageplan.KindMermaid, types: map[string]any{"htmlImageTypes": "工序带宽图"}},
		{name: "no eligible sections", title: "概况", kind: imageplan.KindHTML, types: map[string]any{"htmlImageTypes": "工序带宽图"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := imageplan.Build(imageplan.Options{
				Sections:     []imageplan.Section{{NodeID: "section", Title: tc.title, Level: 1}},
				TotalImages:  1,
				EnabledKinds: []string{tc.kind},
			})
			if err != nil {
				t.Fatal(err)
			}
			prompt := contentImagePlanPrompt(plan, contentHTMLImageTypes(&service.PlanState{ContentGenerationOptions: tc.types}))
			allowed := "HTML 图片允许的类型："
			if tc.want == "" {
				if strings.Contains(prompt, allowed) {
					t.Fatalf("prompt has an unexpected HTML image type restriction: %q", prompt)
				}
			} else if !strings.Contains(prompt, allowed+tc.want+"。") {
				t.Fatalf("prompt does not contain the exact allowed HTML image types %q: %q", tc.want, prompt)
			}
		})
	}
}

func TestContentPlanningKeepsCompletedImageGroupsInWholeDocumentBudget(t *testing.T) {
	const completedBody = "<p>这是一段已经完成并保存的技术正文，后续继续生成其他小节时，原稿的配图仍保留在已完成章节。这里提供足够长的测试文本来模拟现有正文。</p>"
	state := &service.PlanState{
		Outline: []service.OutlineNode{
			{NodeID: "completed", Content: completedBody}, {NodeID: "pending"}, {NodeID: "new"}, {NodeID: "other"},
		},
		ContentGenerationTask: map[string]any{"image_plan": service.ContentImagePlan{Plan: imageplan.Plan{Allocations: []imageplan.Allocation{
			{NodeID: "completed", Groups: []imageplan.Group{{Kind: imageplan.KindHTML, Layout: imageplan.LayoutFourImages, Count: 4}}},
			{NodeID: "pending", Groups: []imageplan.Group{{Kind: imageplan.KindMermaid, Layout: imageplan.LayoutSingle, Count: 1}}},
			{NodeID: "deleted", Groups: []imageplan.Group{{Kind: imageplan.KindMermaid, Layout: imageplan.LayoutSingle, Count: 1}}},
		}}}},
	}
	percent := 50
	request := generateRequest{ImageQuantityPercent: &percent, UseSavedImageLayouts: true, EnabledImageKinds: []string{imageplan.KindMermaid}}
	for _, disabled := range []bool{false, true} {
		request.DisableImages = disabled
		sections, err := contentSections(state, request)
		if err != nil || len(sections) != 3 {
			t.Fatalf("unexpected pending chapters: %v (%v)", sections, err)
		}
		planning, err := contentPlanningOptions(state, request, sections)
		if err != nil {
			t.Fatal(err)
		}
		retained := planning.RetainedImages
		if retained.TotalGroups != 1 || retained.TotalImages != 4 || retained.Allocations[0].NodeID != "completed" {
			t.Fatalf("retained image groups: %+v", retained)
		}
		quota := 1
		if disabled {
			quota = 0
		}
		if planning.ImageOptions.TotalImages != quota {
			t.Fatalf("new quota with images disabled = %v: %d, want %d", disabled, planning.ImageOptions.TotalImages, quota)
		}
	}
}

func TestContentMarkDoneClearsRunning(t *testing.T) {
	h := &Content{tasks: map[string]*contentTaskState{
		"c1": {TaskID: "c1", Status: "running"},
	}}
	h.MarkDone("c1", "error")
	if !h.tasks["c1"].Done || h.tasks["c1"].Status != "error" {
		t.Fatalf("%+v", h.tasks["c1"])
	}
}
