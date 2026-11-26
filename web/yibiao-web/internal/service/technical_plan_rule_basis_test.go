package service

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestRuleBasisKeepsOnlyApplicableScoring(t *testing.T) {
	combined := "# 评分标准\n总则\n## 一、技术评分（45分）\n- 技术标记\n### 软件平台\n细分技术项\n## 二、商务评分细则\n- 商务标记\n## 三、价格评分\n- 价格标记\n## 其他要求\n文档要求"
	analysis := map[string]any{
		"scoringCriteria":  &AnalysisItemResult{Status: "success", Content: combined},
		"businessScoring":  &AnalysisItemResult{Status: "success", Content: combined},
		"techRequirements": &AnalysisItemResult{Status: "success", Content: "详细技术指标"},
	}
	tables := []businesstemplate.RuleTable{
		{ID: "business", Basis: "business"}, {ID: "technical", Basis: "technical"},
		{ID: "both", Basis: "both"}, {ID: "tender"},
	}
	refs, byTable := scoringInputs(tables, analysis)
	if len(refs) != 3 || refs["business_scoring"] != "- 商务标记" ||
		!strings.Contains(refs["technical_scoring"], "细分技术项") ||
		refs["technical_requirements"] != "详细技术指标" {
		t.Fatalf("unexpected category split: %+v", refs)
	}
	if !slices.Equal(byTable["business"].References, []string{"business_scoring"}) ||
		!slices.Equal(byTable["technical"].References, []string{"technical_scoring", "technical_requirements"}) ||
		len(byTable["both"].References) != 3 || len(byTable["tender"].References) != 0 {
		t.Fatalf("unexpected references per table: %+v", byTable)
	}
	businessRefs, _ := scoringInputs(tables[:1], analysis)
	if len(businessRefs) != 1 || strings.Contains(businessRefs["business_scoring"], "技术标记") {
		t.Fatalf("business-only compile received unrelated sections: %+v", businessRefs)
	}
}

func TestRuleBasisUsesTenderWhenAnalysisUnavailable(t *testing.T) {
	combined := "混合评分内容，没有可识别的类别标题"
	tables := []businesstemplate.RuleTable{{ID: "T1", Basis: "both"}}
	analysis := map[string]any{
		"scoringCriteria":       map[string]any{"status": "success", "content": combined},
		"businessScoring":       map[string]any{"status": "success", "content": combined},
		"techRequirements":      map[string]any{"status": "success", "content": " 未提取到 "},
		"technicalRequirements": map[string]any{"status": "error", "content": "旧技术结果"},
	}
	refs, byTable := scoringInputs(tables, analysis)
	if len(refs) != 0 || !slices.Equal(byTable["T1"].TenderOnly, []string{"technical", "business"}) {
		t.Fatalf("expected fallback to tender per category: %+v %+v", refs, byTable)
	}
	analysis["businessScoring"] = &AnalysisItemResult{Status: "success", Content: "单独的商务评分结果"}
	refs, byTable = scoringInputs(tables, analysis)
	if len(refs) != 1 || refs["business_scoring"] != "单独的商务评分结果" || !slices.Equal(byTable["T1"].TenderOnly, []string{"technical"}) {
		t.Fatalf("lost dedicated business evidence: %+v %+v", refs, byTable)
	}
}

func TestRuleBasisMaterialRetainsPreviousFingerprint(t *testing.T) {
	material := rulePageMaterial{Tender: "原文", Tables: []businesstemplate.RuleTable{}, ProjectOverview: "概述"}
	analysis := map[string]any{"previous": &AnalysisItemResult{Status: "success", Content: "内容"}}
	prior, err := json.Marshal(map[string]any{
		"tender": material.Tender, "tables": material.Tables, "outline": material.Outline,
		"project_overview": material.ProjectOverview, "global_facts": material.GlobalFacts, "bid_analysis": analysis,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The legacy material had a defined struct field order.
	var ordered struct {
		Tender          json.RawMessage `json:"tender"`
		Tables          json.RawMessage `json:"tables"`
		Outline         json.RawMessage `json:"outline"`
		ProjectOverview json.RawMessage `json:"project_overview"`
		GlobalFacts     json.RawMessage `json:"global_facts"`
		BidAnalysis     json.RawMessage `json:"bid_analysis"`
	}
	if err := json.Unmarshal(prior, &ordered); err != nil {
		t.Fatal(err)
	}
	legacy, err := json.Marshal(ordered)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := material.fingerprint(analysis)
	if err != nil || hash != storage.HashBytes([]byte(rulePageInstructions+string(legacy))) {
		t.Fatalf("changed the fingerprint used by paused rule runs: %s %v", hash, err)
	}
}
