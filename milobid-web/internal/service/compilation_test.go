package service

import (
	"encoding/json"
	"strings"
	"testing"

	"milobid-web/internal/store"
)

func TestCompilationResponsesAndRevisions(t *testing.T) {
	parent := "root"
	st := PlanState{
		ProjectFoundation: ProjectFoundation{Revision: "f1", ConfirmedRevision: "f1", Facts: "工期", AnalysisConfirmed: true, ScopeReady: true, HasMaterials: true,
			Rules: &CompilationRules{Format: "blind", Monochrome: true, Duration: 150, DurationLimit: true, PageLimit: 80, NoHeader: true, BodyFont: "宋体", BodySize: "小四", LinePoints: 25}},
		DocumentFoundation: FoundationReference{Revision: "f1"},
		SchemeReview:       SchemeReview{Duration: 148, Links: map[string][]string{"p": {"root"}}},
		Outline:            []OutlineNode{{NodeID: "root", Title: "进度保障"}, {NodeID: "child", ParentNodeID: &parent, Title: "总计划", Content: "进度安排"}, {NodeID: "other", Title: "其他", Content: "施工安排"}},
		ScoringPoints:      []any{map[string]any{"id": "p", "title": "进度评分", "weight": 6, "requirement": "提供关键线路"}},
		TargetPages:        100, ContentGenerationOptions: map[string]any{}, OutlineWordControlOptions: map[string]any{},
	}
	st.applyCompilation(nil)
	if st.TargetPages != 80 || st.BidFormatMode != "blind" || st.ContentGenerationOptions["layoutCheck"] != true || !strings.Contains(st.CompilationInstructions(), "148日历天") {
		t.Fatal(st.CompilationInstructions())
	}
	sections := st.ChapterResponses(1000)
	if sections["child"].Words != 700 || sections["other"].Words != 300 || len(sections["child"].Points) != 1 {
		t.Fatal(sections)
	}
	var check DeliveryCheck
	check.inspect(&st, []store.EngineeringChart{{ChartType: "schedule_gantt", SectionID: "child", SpecJSON: json.RawMessage(`{"totalDurationDays":180}`)}})
	if len(check.Evidence["p"]) != 1 || len(check.Blockers) != 1 {
		t.Fatal(check)
	}
	revision := st.deliveryBasis(nil, nil)
	st.Outline[1].Content = "已调整"
	if revision == st.deliveryBasis(nil, nil) {
		t.Fatal("old result still usable")
	}
	data := st.CompilationFormat(json.RawMessage(`{"page":{"header_enabled":true,"paper_size":"A4"},"body_text":{"font":"楷体"}}`))
	for _, key := range []string{"宋体", "小四", "exact", "A4", `"header_enabled":false`} {
		if !strings.Contains(string(data), key) {
			t.Fatal(string(data))
		}
	}
}

func TestCompilationScopeAndDeliveryDeclarations(t *testing.T) {
	st := PlanState{BidFormatMode: "open", TargetPages: 100, ProjectFoundation: ProjectFoundation{SectionID: "B", Rules: &CompilationRules{Format: "blind", PageLimit: 40, Risks: []BidRisk{{Scope: "不适用"}, {Scope: "技术标"}}}}}
	st.applyCompilation(map[string]any{"activeDocument": map[string]any{"id": "d", "sectionId": "A", "docType": "technical_plan"}})
	if st.BidFormatMode != "open" || st.TargetPages != 100 || st.ValidateDocumentFoundation() == nil {
		t.Fatal("applied another lot's requirements")
	}
	st.BidFormatMode = "blind"
	st.ScoringPoints = []any{map[string]any{"id": "p", "title": "进度评分"}}
	check := DeliveryCheck{Warnings: []string{"检查图件"}}
	request := DeliveryConfirmation{Reviewer: "reviewer", Verified: []string{"layout", "blind", "risk0", "warning0"}}
	if check.verify(&st, request) == nil {
		t.Fatal("missing score accepted")
	}
	request.Verified = append(request.Verified, "score:p")
	if err := check.verify(&st, request); err != nil || check.ReviewedAt == "" || len(check.Verified) != 5 {
		t.Fatal(check, err)
	}
}
