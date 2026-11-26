package handler

import (
	"context"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent/outline"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
)

func (t *Task) outlineSources(ctx context.Context, tenantID, projectID string, state *service.PlanState) ([]businesstemplate.WordSourceBlocks, []outline.MarkdownSource, error) {
	var words []businesstemplate.WordSourceBlocks
	if t.rulePageWord != nil {
		var err error
		words, err = t.tpSvc.ListTenderWordBlocks(ctx, t.rulePageWord, tenantID, projectID, state)
		if err != nil {
			return nil, nil, err
		}
	}
	markdown, err := t.tpSvc.ListTenderMarkdownLines(ctx, tenantID, projectID, state)
	if err != nil {
		return nil, nil, err
	}
	lines := make([]outline.MarkdownSource, 0, len(markdown))
	for _, source := range markdown {
		current := outline.MarkdownSource{
			SourceID: source.SourceID, End: source.End, Excluded: source.Excluded, Text: source.ModelText(),
			Entries: make([]outline.FormatSourceEntry, 0, len(source.Entries)),
		}
		for _, entry := range source.Entries {
			current.Entries = append(current.Entries, outline.FormatSourceEntry{Position: entry.Position, Text: entry.Text})
		}
		lines = append(lines, current)
	}
	return words, lines, nil
}
