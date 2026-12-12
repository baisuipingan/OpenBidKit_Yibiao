package service

import (
	"testing"

	"milobid-web/internal/store"
)

func TestGenerationConfigViewIncludesWordAndImageFields(t *testing.T) {
	view := GenerationConfigView(store.TechnicalPlanGenerationConfig{
		OutlineMode:          "standalone-technical",
		OutlineExpansionMode: "ai-complement",
		MinimumWords:         2000,
		MaximumWords:         2000,
		SectionWords:         500,
		GlobalFactsMode:      "fabricate",
		ImageQuantity:        0,
		UseAiImages:          true,
	})
	if view["outlineMode"] != "standalone-technical" {
		t.Fatalf("outlineMode = %v", view["outlineMode"])
	}
	ow := view["outlineWordControlOptions"].(map[string]any)
	if ow["maximumWords"] != int32(2000) {
		t.Fatalf("maximumWords = %v", ow["maximumWords"])
	}
	opts := view["contentGenerationOptions"].(map[string]any)
	if opts["imageQuantity"] != int32(0) {
		t.Fatalf("imageQuantity = %v", opts["imageQuantity"])
	}
	if view["globalFactsMode"] != "fabricate" {
		t.Fatalf("globalFactsMode = %v", view["globalFactsMode"])
	}
	// 旧项目零值默认回落兼容
	if view["bidFormatMode"] != "open" {
		t.Fatalf("default bidFormatMode = %v, want open", view["bidFormatMode"])
	}
	if view["modelPresetId"] != "" {
		t.Fatalf("default modelPresetId = %v, want empty", view["modelPresetId"])
	}
	if view["targetPages"] != int32(0) {
		t.Fatalf("default targetPages = %v, want 0", view["targetPages"])
	}
}

func TestGenerationConfigViewIncludesV2ConfigFields(t *testing.T) {
	view := GenerationConfigView(store.TechnicalPlanGenerationConfig{
		BidFormatMode: "blind",
		ServiceTier:   "preset-fast",
		TargetPages:   120,
	})
	if view["bidFormatMode"] != "blind" {
		t.Fatalf("bidFormatMode = %v, want blind", view["bidFormatMode"])
	}
	if view["modelPresetId"] != "preset-fast" {
		t.Fatalf("modelPresetId = %v, want preset-fast", view["modelPresetId"])
	}
	if view["targetPages"] != int32(120) {
		t.Fatalf("targetPages = %v, want 120", view["targetPages"])
	}
}
