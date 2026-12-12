package export

import (
	"strings"
	"testing"

	"milobid-web/internal/service/openxml"
)

func TestBuildSectionHTMLInjectsEngineeringFiguresIntoRestrictedAndMarkdownSections(t *testing.T) {
	svc := &Service{}
	ganttFig := openxml.BuildEngineeringFigure(openxml.EngineeringFigureInput{
		ChartID:   "gantt-1",
		ChartType: "schedule_gantt",
		Title:     "施工总进度计划横道图",
		AssetRef:  "charts/schedule_gantt-gantt-1.png",
		Width:     2480,
		Height:    960,
		Grayscale: true,
	}, 1, "3.1")
	siteFig := openxml.BuildEngineeringFigure(openxml.EngineeringFigureInput{
		ChartID:   "site-1",
		ChartType: "site_layout",
		Title:     "施工现场总平面布置图",
		AssetRef:  "charts/site_layout-site-1.png",
		Width:     1200,
		Height:    760,
		Grayscale: false,
	}, 1, "3.2")

	sections := []Section{
		{
			NodeID:  "sec-1",
			Number:  "3.1",
			Title:   "施工进度计划",
			Level:   2,
			Content: openxml.RestrictedBodyPrefix + "<p>本工程总工期 180 天。</p>",
			Figures: []openxml.Figure{ganttFig},
		},
		{
			NodeID:  "sec-2",
			Number:  "3.2",
			Title:   "施工总平面布置",
			Level:   2,
			Content: "现场按标准化封闭管理布置。",
			Figures: []openxml.Figure{siteFig},
		},
	}

	markup, stats, err := svc.buildSectionHTML(sections, nil, false)
	if err != nil {
		t.Fatalf("buildSectionHTML failed: %v", err)
	}
	if stats.Figures != 2 {
		t.Fatalf("expected 2 figures, got %d", stats.Figures)
	}
	if len(stats.AssetRefs) != 2 {
		t.Fatalf("expected 2 asset refs, got %v", stats.AssetRefs)
	}
	for _, want := range []string{
		`data-yb-asset-ref="charts/schedule_gantt-gantt-1.png"`,
		`data-yb-size="panorama"`,
		`data-yb-fit="contain"`,
		`图3.1-1 施工总进度计划横道图`,
		`data-yb-asset-ref="charts/site_layout-site-1.png"`,
		`data-yb-size="wide"`,
		`图3.2-1 施工现场总平面布置图`,
	} {
		if !strings.Contains(markup, want) {
			t.Fatalf("expected %q in rendered HTML:\n%s", want, markup)
		}
	}
}
