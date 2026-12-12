package charts

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestComputeCPMAndCriticalPath(t *testing.T) {
	tasks := []ScheduleTask{
		{ID: "T1", Code: "A", Name: "施工准备", Duration: 15, Predecessors: nil},
		{ID: "T2", Code: "B", Name: "主线土方", Duration: 65, Predecessors: []string{"T1"}},
		{ID: "T3", Code: "C", Name: "桥涵及管网", Duration: 75, Predecessors: []string{"T1"}},
		{ID: "T4", Code: "D", Name: "路面铺装", Duration: 50, Predecessors: []string{"T2", "T3"}},
		{ID: "T5", Code: "E", Name: "竣工验收", Duration: 20, Predecessors: []string{"T4"}},
	}
	res := ComputeCPM(tasks)
	if res.HasCycle {
		t.Fatal("expected acyclic graph")
	}
	if res.TotalDurationDays != 160 {
		t.Fatalf("expected 160 days, got %d", res.TotalDurationDays)
	}
	gotCrit := strings.Join(res.CriticalPathCodes, "->")
	if gotCrit != "A->C->D->E" {
		t.Fatalf("expected critical path A->C->D->E, got %s", gotCrit)
	}
	if res.Tasks[1].TF != 10 {
		t.Fatalf("expected task B TF=10, got %d", res.Tasks[1].TF)
	}
}

func TestNormalizeDurationToTarget(t *testing.T) {
	tasks := []ScheduleTask{
		{ID: "T1", Code: "A", Name: "准备", Duration: 15, Predecessors: nil},
		{ID: "T2", Code: "B", Name: "土方", Duration: 65, Predecessors: []string{"T1"}},
		{ID: "T3", Code: "C", Name: "桥涵", Duration: 75, Predecessors: []string{"T1"}},
		{ID: "T4", Code: "D", Name: "路面", Duration: 50, Predecessors: []string{"T2", "T3"}},
		{ID: "T5", Code: "E", Name: "验收", Duration: 20, Predecessors: []string{"T4"}},
	}
	for _, target := range []int{180, 120, 240, 90} {
		norm := NormalizeDurationToTarget(tasks, target)
		cpm := ComputeCPM(norm)
		if cpm.TotalDurationDays != target {
			t.Fatalf("target=%d: got total=%d", target, cpm.TotalDurationDays)
		}
	}
}

func TestBuildAOAGraphMaintainsTopologicalOrderAndDummyEdges(t *testing.T) {
	tasks := []ScheduleTask{
		{ID: "T1", Code: "A", Name: "准备", Duration: 15, Predecessors: nil},
		{ID: "T2", Code: "B", Name: "土方", Duration: 65, Predecessors: []string{"T1"}},
		{ID: "T3", Code: "C", Name: "桥涵", Duration: 75, Predecessors: []string{"T1"}},
		{ID: "T4", Code: "D", Name: "路面", Duration: 50, Predecessors: []string{"T2", "T3"}},
		{ID: "T5", Code: "E", Name: "验收", Duration: 20, Predecessors: []string{"T4"}},
	}
	cpm := ComputeCPM(tasks)
	graph := BuildAOAGraph(cpm)
	if len(graph.Nodes) < 5 {
		t.Fatalf("expected >=5 AOA nodes, got %d", len(graph.Nodes))
	}
	dummyCount := 0
	for _, e := range graph.Edges {
		if e.From >= e.To {
			t.Fatalf("edge %d->%d violates topological i<j numbering", e.From, e.To)
		}
		if e.IsDummy {
			dummyCount++
		}
	}
	if dummyCount == 0 {
		t.Fatal("expected at least one dummy arrow for multi-predecessor merge T2+T3->T4")
	}
}

func TestRenderHTMLSupportsColorAndGrayscale(t *testing.T) {
	spec := ScheduleSpec{
		TotalDurationDays: 160,
		StartDate:         "2026-03-01",
		Tasks: []ScheduleTask{
			{ID: "T1", Code: "A", Name: "施工准备", Duration: 15},
			{ID: "T2", Code: "B", Name: "主体结构", Duration: 95, Predecessors: []string{"T1"}},
			{ID: "T3", Code: "C", Name: "竣工验收", Duration: 50, Predecessors: []string{"T2"}},
		},
	}
	ganttGray := RenderScheduleGanttHTML("测试甘特图", spec, true)
	if !strings.Contains(ganttGray, "暗标高对比黑白版") || strings.Contains(ganttGray, "#dc2626") {
		t.Fatalf("expected blind grayscale gantt without red color")
	}
	netColor := RenderScheduleNetworkHTML("测试网络图", spec, false)
	if !strings.Contains(netColor, "#dc2626") || !strings.Contains(netColor, "双代号网络计划") {
		t.Fatalf("expected colored network SVG")
	}

	siteHTML := RenderSiteLayoutHTML("总平图", SiteLayoutSpec{
		Elements: []SiteLayoutElement{
			{ID: "1", Kind: "tower_crane", Category: "machinery", Label: "1#塔吊", X: 300, Y: 300, Radius: 120},
		},
	}, "", true)
	if !strings.Contains(siteHTML, "图 例") || !strings.Contains(siteHTML, "1#塔吊") {
		t.Fatalf("expected site layout SVG with legend and crane")
	}
}

func TestEnsureGrayscaleHighContrastPNG(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 12, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 12; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 220, G: 30, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	grayBytes, w, h, err := EnsureGrayscaleHighContrastPNG(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if w != 12 || h != 12 {
		t.Fatalf("unexpected dimensions %dx%d", w, h)
	}
	decoded, err := png.Decode(bytes.NewReader(grayBytes))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := decoded.At(5, 5).RGBA()
	if r != g || g != b {
		t.Fatalf("expected pure grayscale pixel, got R=%d G=%d B=%d", r, g, b)
	}
}
