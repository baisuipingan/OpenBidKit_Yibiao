package content

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestContentPlanningReusesCompatiblePlans(t *testing.T) {
	outline := []Section{{NodeID: "retained", Title: "既有编排", TargetWords: 350}, {NodeID: "fresh", Title: "新增章节", TargetWords: 150}}
	oldTime := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	old := SectionPlanState{
		Version: SectionPlanVersion, TableRequirement: "moderate", UpdatedAt: oldTime,
		Plan: SectionPlan{WritingFocus: "保留已核对的写作安排", TargetWords: 350, ImageScore: 8},
	}
	old.Plan.Knowledge.IDs = []string{"removed", "active"}
	catalog := []byte(`[{"document_id":"selected","name":"核对资料","items":[{"id":"active","title":"验收流程"}]}]`)
	opts := StartOptions{
		Sections: outline, TableRequirement: "moderate", KnowledgeFiles: map[string][]byte{KnowledgeCatalogFile: catalog},
		Planning: &PlanningOptions{Outline: outline, ReuseExisting: true, TotalWords: 500,
			Existing: map[string]SectionPlanState{"retained": old}},
	}
	raw, err := planningInputFromStart(opts)
	if err != nil {
		t.Fatal(err)
	}
	var input planningInputData
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	reused := input.Reused["retained"]
	if len(input.Targets) != 1 || input.Targets[0].NodeID != "fresh" || !reused.UpdatedAt.Equal(oldTime) ||
		len(reused.Plan.Knowledge.IDs) != 1 || reused.Plan.Knowledge.IDs[0] != "active" {
		t.Fatalf("unexpected input: %+v", input)
	}
	fresh := []byte(`{"plans":[{"id":"fresh","content_plan":{"writing_focus":"核对交付","target_words":100,"image_suitability_score":4,"knowledge":{"item_ids":[]},"table":{"needed":false,"purpose":""}}}]}`)
	plans, err := validatePlanning(input, fresh)
	if err != nil || len(plans) != 1 {
		t.Fatalf("validated plans: %+v, %v", plans, err)
	}
	if opts.Planning.Existing["retained"].Plan.Knowledge.IDs[0] != "removed" {
		t.Fatal("filter modified original stored plan")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := acceptPlanning(root, input, "input", plans); err != nil {
		t.Fatal(err)
	}
	accepted, err := loadAcceptedPlanning(root, "input")
	if err != nil {
		t.Fatal(err)
	}
	if len(accepted.Plans) != 2 || accepted.Plans["retained"].Plan.TargetWords != 350 ||
		!accepted.Plans["retained"].UpdatedAt.Equal(oldTime) {
		t.Fatalf("accepted plans: %+v", accepted)
	}

	opts.TableRequirement = "none"
	raw, err = planningInputFromStart(opts)
	if err != nil {
		t.Fatal(err)
	}
	input = planningInputData{}
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	if len(input.Targets) != 2 || len(input.Reused) != 0 {
		t.Fatal("reused plans despite changed table policy")
	}
}
