package content

import (
	"fmt"
	"slices"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/imageplan"
)

func writingBatches(pending []Section) [][]Section {
	const maxSections = 4
	var batches [][]Section
	for batch := range slices.Chunk(pending, maxSections) {
		batches = append(batches, batch)
	}
	return batches
}

func writingImagePrompt(plan *imageplan.Plan, types string, sections []Section) string {
	if plan == nil {
		return ""
	}
	selected := make(map[string]bool, len(sections))
	for _, section := range sections {
		selected[section.NodeID] = true
	}
	return plan.ForSections(selected).ContentPrompt(types)
}

func validateWritingBatch(directory string, batch []Section, format BodyFormat, filter func([]SectionProgress) int) error {
	items, done := scanWorkspaceProgress(directory, batch, format)
	if len(items) == 0 {
		return fmt.Errorf("无法读取本批正文工作区")
	}
	if filter != nil {
		done = filter(items)
	}
	if done == len(batch) {
		return nil
	}
	missing := make([]string, 0, len(batch)-done)
	for _, item := range items {
		if item.Status == "success" {
			continue
		}
		if item.Error != "" {
			missing = append(missing, fmt.Sprintf("「%s」(%s)：%s", item.Title, item.NodeID, item.Error))
		} else {
			missing = append(missing, fmt.Sprintf("「%s」(%s)", item.Title, item.NodeID))
		}
	}
	return fmt.Errorf("本批正文完成 %d/%d 节，继续补写以下小节并保留已完成正文：%s", done, len(batch), strings.Join(missing, "、"))
}
