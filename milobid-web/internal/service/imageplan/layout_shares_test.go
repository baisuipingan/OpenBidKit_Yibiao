package imageplan

import "testing"

func TestResolveLayoutSharesMatchesDesktopRatioThresholds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		percent int
		enabled map[string]bool
		want    [4]int
	}{
		{name: "zero", percent: 0, want: [4]int{0, 0, 0, 0}},
		{name: "below twenty", percent: 19, want: [4]int{100, 0, 0, 0}},
		{name: "twenty", percent: 20, want: [4]int{80, 20, 0, 0}},
		{name: "below forty", percent: 39, want: [4]int{80, 20, 0, 0}},
		{name: "forty", percent: 40, want: [4]int{50, 30, 20, 0}},
		{name: "below sixty", percent: 59, want: [4]int{50, 30, 20, 0}},
		{name: "sixty", percent: 60, want: [4]int{40, 30, 20, 10}},
		{name: "disabled share splits with remainder", percent: 60, enabled: map[string]bool{LayoutFourImages: false}, want: [4]int{44, 33, 23, 0}},
		{name: "explicitly enabled layout below threshold", percent: 20, enabled: map[string]bool{LayoutThreeImages: true}, want: [4]int{80, 20, 0, 0}},
		{name: "all eligible layouts disabled", percent: 20, enabled: map[string]bool{LayoutSingle: false, LayoutImageText: false}, want: [4]int{0, 0, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shares := ResolveLayoutShares(tc.percent, tc.enabled)
			got := [4]int{shares[LayoutSingle], shares[LayoutImageText], shares[LayoutThreeImages], shares[LayoutFourImages]}
			if got != tc.want {
				t.Fatalf("shares = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBuildWithLayoutSharesSelectsHighestScoringSectionsStably(t *testing.T) {
	sections := []Section{
		{NodeID: "overview", Title: "概况", Level: 1, TargetWords: 100},
		{NodeID: "first-flow", Title: "作业流程", Level: 2, TargetWords: 800},
		{NodeID: "second-flow", Title: "审核流程", Level: 2, TargetWords: 800},
		{NodeID: "topology", Title: "系统架构与部署拓扑", Level: 2, TargetWords: 800},
	}
	plan, err := Build(Options{
		Sections:     sections,
		TotalImages:  2,
		EnabledKinds: []string{KindHTML},
		LayoutShares: ResolveLayoutShares(19, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Allocations) != 2 || plan.Allocations[0].NodeID != "first-flow" || plan.Allocations[1].NodeID != "topology" {
		t.Fatalf("allocations = %+v, want the first tied section and the highest-scoring section in outline order", plan.Allocations)
	}
}

func TestBuildUsesAcceptedSuitabilityWithStableTiesAndZeroExcluded(t *testing.T) {
	sections := []Section{
		{NodeID: "setup", Title: "部署架构与流程", Level: 2, TargetWords: 900},
		{NodeID: "acceptance", Title: "成果验收"},
		{NodeID: "support", Title: "售后保障"},
		{NodeID: "handover", Title: "工作移交"},
	}
	options := Options{
		Sections: sections, TotalImages: 2, EnabledKinds: []string{KindHTML},
		LayoutShares:      map[string]int{LayoutSingle: 50, LayoutThreeImages: 50},
		SuitabilityScores: map[string]int{"setup": 0, "acceptance": 9, "support": 9, "handover": 9},
	}
	plan, err := Build(options)
	if err != nil {
		t.Fatal(err)
	}
	if plan.TotalGroups != 2 || plan.TotalImages != 4 || plan.Allocations[0].NodeID != "acceptance" || plan.Allocations[1].NodeID != "support" ||
		plan.Allocations[0].Score != 9 || plan.Allocations[0].Groups[0].Layout != LayoutSingle || plan.Allocations[1].Groups[0].Layout != LayoutThreeImages {
		t.Fatalf("accepted suitability did not control the saved layout groups: %+v", plan)
	}
	options.SuitabilityScores = map[string]int{"support": 1}
	limited, err := Build(options)
	if err != nil || limited.TotalGroups != 1 || limited.Allocations[0].NodeID != "support" {
		t.Fatalf("eligible low score or unscored chapters handled incorrectly: %+v, %v", limited, err)
	}
	options.LayoutShares = nil
	legacy, err := Build(options)
	if err != nil || legacy.TotalGroups != 1 || legacy.Allocations[0].NodeID != "support" {
		t.Fatalf("requests without layout shares did not use the positive model score: %+v, %v", legacy, err)
	}
}

func TestBuildHonorsEachEnabledLayoutAndPreservesLegacyCalls(t *testing.T) {
	sections := []Section{
		{NodeID: "flow", Title: "现场作业流程", Level: 2, TargetWords: 800},
		{NodeID: "matrix", Title: "质量指标矩阵", Level: 2, TargetWords: 800},
		{NodeID: "schedule", Title: "项目实施计划", Level: 2, TargetWords: 800},
		{NodeID: "overview", Title: "项目组织架构", Level: 2, TargetWords: 800},
	}
	for _, layout := range []string{LayoutSingle, LayoutImageText, LayoutThreeImages, LayoutFourImages} {
		t.Run(layout, func(t *testing.T) {
			plan, err := Build(Options{Sections: sections, TotalImages: len(sections), EnabledKinds: []string{KindHTML}, LayoutShares: map[string]int{layout: 100}})
			if err != nil {
				t.Fatal(err)
			}
			if plan.LayoutCounts[layout] != len(sections) {
				t.Fatalf("layout counts = %#v", plan.LayoutCounts)
			}
			wantImages := len(sections) * layoutImages[layout]
			if plan.TotalGroups != len(sections) || plan.TotalImages != wantImages {
				t.Fatalf("groups=%d images=%d, want %d and %d", plan.TotalGroups, plan.TotalImages, len(sections), wantImages)
			}
			for _, allocation := range plan.Allocations {
				if len(allocation.Groups) != 1 || allocation.Groups[0].Layout != layout || allocation.Groups[0].Kind != KindHTML {
					t.Fatalf("allocation does not follow saved layout and kind: %+v", allocation)
				}
			}
		})
	}

	legacy, err := Build(Options{Sections: sections, TotalImages: 3, EnabledKinds: []string{KindHTML}})
	if err != nil {
		t.Fatal(err)
	}
	if legacy.TotalGroups == 0 {
		t.Fatal("legacy request unexpectedly produced no image groups")
	}
}

func TestAllocateLayoutGroupsDistributesRemaindersOnlyToEnabledLayouts(t *testing.T) {
	got := allocateLayoutGroups(3, map[string]int{
		LayoutSingle: 50, LayoutThreeImages: 50, LayoutFourImages: 0,
	})
	if got[LayoutSingle] != 2 || got[LayoutThreeImages] != 1 || got[LayoutImageText] != 0 || got[LayoutFourImages] != 0 {
		t.Fatalf("layout quota = %#v", got)
	}
	if images := got[LayoutSingle]*layoutImages[LayoutSingle] + got[LayoutThreeImages]*layoutImages[LayoutThreeImages]; images != 5 {
		t.Fatalf("image total=%d want 5", images)
	}
}

func TestBuildWithNoImageQuotaDoesNotAllocateGroups(t *testing.T) {
	sections := []Section{{NodeID: "flow", Title: "现场作业流程", Level: 2, TargetWords: 800}}
	for _, tc := range []struct {
		name   string
		groups int
		shares map[string]int
	}{
		{name: "zero quantity", groups: 0, shares: ResolveLayoutShares(0, nil)},
		{name: "rounded quantity", groups: 0, shares: ResolveLayoutShares(19, nil)},
		{name: "all disabled", groups: 1, shares: ResolveLayoutShares(20, map[string]bool{LayoutSingle: false, LayoutImageText: false})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := Build(Options{Sections: sections, TotalImages: tc.groups, LayoutShares: tc.shares})
			if err != nil {
				t.Fatal(err)
			}
			if plan.TotalGroups != 0 || plan.TotalImages != 0 || len(plan.Allocations) != 0 {
				t.Fatalf("unexpected plan: %+v", plan)
			}
		})
	}
}
