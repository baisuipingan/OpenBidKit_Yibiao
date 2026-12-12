package export

import (
	"fmt"
	"strings"
)

// AttachRulePageAnchors locates each referenced heading and the last exported
// paragraph or business chapter in its subtree.
func AttachRulePageAnchors(sections []Section, references map[string]bool) {
	for index, section := range sections {
		if !references[section.NodeID] || section.TOC {
			continue
		}
		end := index
		for next := index + 1; next < len(sections) && sections[next].Level > section.Level; next++ {
			end = next
		}
		sections[index].PageStarts = append(sections[index].PageStarts, section.NodeID)
		sections[end].PageEnds = append(sections[end].PageEnds, section.NodeID)
	}
}

func writeRulePageAnchors(output *strings.Builder, edge string, ids []string) {
	for _, id := range ids {
		fmt.Fprintf(output, "<p>MILOBIDANCHOR:%s:%s</p>\n", edge, id)
	}
}
