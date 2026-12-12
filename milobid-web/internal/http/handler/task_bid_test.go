package handler

import (
	"testing"

	"milobid-web/internal/service/agent/bidanalysis"
)

func TestSelectBidAnalysisItemsMapsFrontendAliases(t *testing.T) {
	items := selectBidAnalysisItems([]string{
		"projectOverview",
		"techRequirements",
		"projectInfo",
		"partAInfo",
		"deliveryAndServiceRequirements",
		"responseFileRequirements",
		"scoringCriteria",
	}, nil)

	got := map[string]bool{}
	for _, item := range items {
		got[item.ID] = true
	}
	for _, id := range []string{
		"projectBackground", // alias of projectOverview
		"technicalRequirements",
		"projectInfo",
		"partAInfo",
		"deliveryAndServiceRequirements",
		"responseFileRequirements",
		"scoringCriteria",
	} {
		if !got[id] {
			t.Fatalf("missing item %s in %#v", id, got)
		}
	}
	if len(items) >= len(bidanalysis.DefaultItems) {
		t.Fatalf("expected filtered items, got %d (all defaults=%d)", len(items), len(bidanalysis.DefaultItems))
	}
}

func TestSelectBidAnalysisItemsEmptyFallsBackToDefaults(t *testing.T) {
	items := selectBidAnalysisItems(nil, nil)
	if len(items) != len(bidanalysis.DefaultItems) {
		t.Fatalf("got %d items", len(items))
	}
}

func TestBidAnalysisUILabel(t *testing.T) {
	if bidAnalysisUILabel("projectOverview") != "项目概述" {
		t.Fatal(bidAnalysisUILabel("projectOverview"))
	}
	if bidAnalysisUILabel("procurementList") != "采购清单" {
		t.Fatal(bidAnalysisUILabel("procurementList"))
	}
}

func TestSelectBidAnalysisItemsCoversAll18FrontendItems(t *testing.T) {
	allFrontend := []string{
		"projectOverview", "techRequirements", "projectInfo", "partAInfo",
		"deliveryAndServiceRequirements", "procurementList", "responseFileRequirements",
		"agentInfo", "keyInfo", "marginInfo", "qualificationReview", "complianceCheck",
		"openBid", "evaluationBid", "businessScoring", "discardedBids",
		"signingProcess", "terminationCondition",
	}
	items := selectBidAnalysisItems(allFrontend, nil)
	if len(items) != 18 {
		t.Fatalf("expected all 18 items, got %d", len(items))
	}
}
