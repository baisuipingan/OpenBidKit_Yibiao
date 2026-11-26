package businesstemplate

import "encoding/json"

// AttachmentFields finds eligible fields at the review layout's stored positions.
func AttachmentFields(fields FieldSet, layout json.RawMessage, chapterIDs map[string]bool) ([]Field, error) {
	var view struct {
		Blocks []ruleLayoutBlock `json:"blocks"`
	}
	if err := json.Unmarshal(layout, &view); err != nil {
		return nil, err
	}
	found := make(map[string]bool)
	for _, chapter := range fields.Chapters {
		if !chapterIDs[chapter.ID] {
			continue
		}
		for _, block := range view.Blocks {
			if block.Index != nil && *block.Index >= chapter.StartBlock && *block.Index < chapter.EndBlock {
				findLayoutFields(block, found)
			}
		}
	}
	var images []Field
	for _, field := range fields.Fields {
		if found[field.ID] && field.Kind == "attachment" && !field.Signature {
			images = append(images, field)
		}
	}
	return images, nil
}

func findLayoutFields(block ruleLayoutBlock, result map[string]bool) {
	if block.FieldID != "" {
		result[block.FieldID] = true
	}
	for _, segment := range block.Segments {
		if segment.FieldID != "" {
			result[segment.FieldID] = true
		}
	}
	for _, child := range block.Blocks {
		findLayoutFields(child, result)
	}
	for _, row := range block.Rows {
		for _, cell := range row.Cells {
			for _, child := range cell.Blocks {
				findLayoutFields(child, result)
			}
		}
	}
}
