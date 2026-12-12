package imageplan

import (
	"strings"
	"testing"
)

func TestHTMLFigureGuidanceOnlyForAllocatedHTML(t *testing.T) {
	for _, kind := range []string{KindMermaid, KindAI, KindHTML} {
		plan := countAllocations([]Allocation{{Groups: []Group{{Layout: LayoutSingle, Kind: kind, Count: 1}}}})
		prompt := plan.ContentPrompt("")
		if strings.Contains(prompt, HTMLFigureGuidance) != (kind == KindHTML) {
			t.Errorf("wrong guidance for %s", kind)
		}
	}
}
