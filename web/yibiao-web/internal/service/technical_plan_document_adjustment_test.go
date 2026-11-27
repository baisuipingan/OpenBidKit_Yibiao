package service

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/agent/outline"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/store"
)

func TestDocumentExportRepairPreservesPendingSections(t *testing.T) {
	completed, pending, business := uuid.New(), uuid.New(), uuid.New()
	technicalMode, businessMode := "ai-generate", "manual-fill"
	originalBody := openxml.RestrictedBodyPrefix + "<p>待修复的技术正文</p>"
	state := &PlanState{
		Outline: []OutlineNode{
			{NodeID: completed.String(), Title: "已有技术章", ContentMode: &technicalMode, Level: 1, Content: originalBody},
			{NodeID: pending.String(), Title: "未生成技术章", ContentMode: &technicalMode, Level: 1, SortOrder: 1},
			{NodeID: business.String(), Title: "商务复核章", ContentMode: &businessMode, Level: 1, SortOrder: 2},
		},
		OutlineData: buildOutlineData([]store.TechnicalPlanOutlineNode{
			{NodeID: completed, Title: "已有技术章", ContentMode: textValue(&technicalMode), Level: 1, Content: originalBody},
			{NodeID: pending, Title: "未生成技术章", ContentMode: textValue(&technicalMode), Level: 1, SortOrder: 1},
			{NodeID: business, Title: "商务复核章", ContentMode: textValue(&businessMode), Level: 1, SortOrder: 2},
		}),
		ContentGenerationTask: map[string]any{"status": "success"},
		ContentGenerationSections: map[string]any{
			pending.String(): map[string]any{"id": pending.String(), "title": "未生成技术章", "status": "idle"},
		},
	}
	if DocumentAdjustmentReady(state) {
		t.Fatal("initial whole-document adjustment must require completed sections")
	}
	original, _, err := DocumentAdjustmentInput(state)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir("adjusted", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("adjusted/repaired.html", []byte("<p>已修复技术正文</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepare := func(manifest content.DocumentAdjustment, repair bool) (*DocumentAdjustmentCandidate, error) {
		t.Helper()
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile(content.DocumentAdjustmentFile, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return PrepareDocumentAdjustment(root, state, original, nil, repair)
	}
	manifest := content.DocumentAdjustment{Sections: map[string]string{completed.String(): "adjusted/repaired.html"}}
	if _, err := prepare(manifest, false); err == nil || !strings.Contains(err.Error(), "为技术章节 未生成技术章 提供完整正文") {
		t.Fatalf("ordinary adjustment should reject missing body: %v", err)
	}
	candidate, err := prepare(manifest, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidate.ChangedIDs) != 1 || candidate.ChangedIDs[0] != completed.String() || !strings.Contains(candidate.Outline[0].Content, "已修复技术正文") ||
		candidate.Outline[1].Content != "" || candidate.Sections[pending.String()].(map[string]any)["status"] != "idle" {
		t.Fatalf("unexpected changes while repairing one section: %+v", candidate)
	}
	manifest.Outline = append(append([]*outline.AdjustmentNode(nil), original...), &outline.AdjustmentNode{Title: "新增技术章", ContentMode: technicalMode, ClientID: "new-section"})
	if _, err := prepare(manifest, true); err == nil || !strings.Contains(err.Error(), "为技术章节 新增技术章 提供完整正文") {
		t.Fatalf("repair should require body for a new leaf: %v", err)
	}
	state.BusinessContentReview = &BusinessContentReview{Status: "fill-error"}
	manifest.Outline = nil
	manifest.BusinessValues = []content.DocumentBusinessValue{{Key: "pending-business-field", Value: "不可覆盖"}}
	if _, err := prepare(manifest, true); err == nil || !strings.Contains(err.Error(), "商务字段尚未确认") {
		t.Fatalf("repair should protect the pending business fields: %v", err)
	}
	manifest.BusinessValues = nil
	if _, err := prepare(manifest, true); err != nil {
		t.Fatalf("pending business review should allow a technical-only repair: %v", err)
	}
}
