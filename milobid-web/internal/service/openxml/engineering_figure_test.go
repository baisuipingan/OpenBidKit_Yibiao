package openxml

import (
	"strings"
	"testing"
)

func TestBuildEngineeringFigureAndRestrictedBodyValidation(t *testing.T) {
	fig := BuildEngineeringFigure(EngineeringFigureInput{
		ChartID:   "c1-uuid",
		ChartType: "schedule_gantt",
		Title:     "施工总进度计划横道图",
		AssetRef:  "charts/schedule_gantt-c1.png",
		Width:     2480,
		Height:    960,
		Grayscale: true,
	}, 1, "4.2")

	if fig.Size != SizePanorama {
		t.Fatalf("expected panorama size for 2480x960, got %s", fig.Size)
	}
	if fig.Caption != "图4.2-1 施工总进度计划横道图" {
		t.Fatalf("unexpected caption %q", fig.Caption)
	}

	block := RenderEngineeringFigureBlock(fig)
	stored, err := AppendEngineeringFiguresToRestrictedBody(RestrictedBodyPrefix+"<p>本节进度安排如下：</p>", []Figure{fig})
	if err != nil {
		t.Fatalf("AppendEngineeringFiguresToRestrictedBody failed: %v\nblock=%s", err, block)
	}

	decoded, marked, err := DecodeRestrictedBody(stored)
	if err != nil || !marked {
		t.Fatalf("DecodeRestrictedBody failed: marked=%v err=%v", marked, err)
	}
	if decoded.Figures != 1 || len(decoded.AssetRefs) != 1 || decoded.AssetRefs[0] != "charts/schedule_gantt-c1.png" {
		t.Fatalf("unexpected decoded body: %+v", decoded)
	}
	if !strings.Contains(decoded.HTML, `data-yb-fit="contain"`) || !strings.Contains(decoded.HTML, "图4.2-1 施工总进度计划横道图") {
		t.Fatalf("missing fit or caption in HTML: %s", decoded.HTML)
	}
}
