package export

import (
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
)

func TestBusinessPageEndExcludesGeneratedAttachments(t *testing.T) {
	const host = "host"
	section := Section{NodeID: host, Title: "商务承诺书", Business: true, Level: 1, PageStarts: []string{host}, PageEnds: []string{host}}
	attachment := businesstemplate.Chapter{ID: "attachment", Title: "应答附表", Generated: &businesstemplate.GeneratedPlacement{Mode: "attach", After: host}}
	body := businesstemplate.Chapter{ID: "body", Title: section.Title, Generated: &businesstemplate.GeneratedPlacement{Mode: "body", After: host}}
	for _, test := range []struct {
		name     string
		chapters []businesstemplate.Chapter
		endOn    string
	}{
		{"standalone attachment", []businesstemplate.Chapter{attachment}, host},
		{"inline body then attachment", []businesstemplate.Chapter{attachment, body}, body.ID},
	} {
		t.Run(test.name, func(t *testing.T) {
			markup, _, err := new(Service).buildBusinessHTML([]Section{section}, test.chapters)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(strings.TrimSpace(markup), "\n") {
				isTarget := strings.Contains(line, `data-yb-business-chapter="`+test.endOn+`"`)
				if hasEnd := strings.Contains(line, `data-yb-anchor-end="`+host+`"`); hasEnd != isTarget {
					t.Fatalf("end anchor should belong to %s: %s", test.endOn, line)
				}
			}
		})
	}
}
