package charts

import (
	"testing"

	"milobid-web/internal/service"
)

func TestConfirmedDurationIsNotAnEstimate(t *testing.T) {
	st := &service.PlanState{ProjectOverview: "2026年3月10日开始。质保期30天。"}
	if n := ExtractLockedDurationDays(st); n != 0 {
		t.Fatal(n)
	}
	st.ProjectOverview += "总工期150日历天。"
	if n := ExtractLockedDurationDays(st); n != 150 {
		t.Fatal(n)
	}
	st.TechRequirements = "工期180天"
	if n := ExtractLockedDurationDays(st); n != 0 {
		t.Fatal(n)
	}
	st.ProjectFoundation.Rules = &service.CompilationRules{Duration: 150, DurationLimit: true}
	if n := ExtractLockedDurationDays(st); n != 0 {
		t.Fatal(n)
	}
	st.SchemeReview.Duration = 148
	if n := ExtractLockedDurationDays(st); n != 148 {
		t.Fatal(n)
	}
}
