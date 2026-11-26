package service

import (
	"encoding/json"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
)

func businessReviewChapters(chapters []businesstemplate.Chapter, outline []businesstemplate.RuleOutlineNode, blocks []json.RawMessage) []map[string]any {
	perChapter := make(map[string][]json.RawMessage, len(chapters))
	originals := make(map[string]businesstemplate.Chapter)
	attached := make(map[string][]businesstemplate.Chapter)
	bodies := make(map[string][]businesstemplate.Chapter)
	for _, chapter := range chapters {
		perChapter[chapter.ID] = []json.RawMessage{}
		for _, raw := range blocks {
			var block struct {
				Index *int `json:"index"`
			}
			if json.Unmarshal(raw, &block) == nil && block.Index != nil && *block.Index >= chapter.StartBlock && *block.Index < chapter.EndBlock {
				perChapter[chapter.ID] = append(perChapter[chapter.ID], raw)
			}
		}
		if chapter.Generated == nil {
			originals[chapter.ID] = chapter
		} else if chapter.Generated.Mode == "attach" {
			attached[chapter.Generated.After] = append(attached[chapter.Generated.After], chapter)
		} else {
			bodies[chapter.Generated.After] = append(bodies[chapter.Generated.After], chapter)
		}
	}
	titles := make(map[string]string, len(outline))
	for _, item := range outline {
		titles[item.ID] = item.Title
	}
	preview := func(chapterID string) []json.RawMessage {
		content := make([]json.RawMessage, 0, len(perChapter[chapterID]))
		for _, block := range perChapter[chapterID] {
			content = append(content, businesstemplate.PreviewAppendixLayout(block, titles))
		}
		return content
	}
	result := make([]map[string]any, 0, len(chapters))
	for _, node := range outline {
		if chapter, ok := originals[node.ID]; ok {
			content := perChapter[chapter.ID]
			for _, body := range bodies[chapter.ID] {
				content = append(content, preview(body.ID)...)
			}
			result = append(result, map[string]any{"id": chapter.ID, "title": chapter.Title, "auto_fill": chapter.AutoFill, "blocks": content})
		}
		for _, chapter := range attached[node.ID] {
			result = append(result, map[string]any{
				"id": chapter.ID, "title": chapter.Title, "auto_fill": chapter.AutoFill,
				"blocks": preview(chapter.ID), "attached_to": node.Number + " " + node.Title,
			})
		}
	}
	return result
}
