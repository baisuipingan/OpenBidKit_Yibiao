package handler

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/export"
)

// wholeTechnicalSections keeps every accepted outline entry, including leaves
// that require manual completion. The on-screen tree keeps its own numbering.
func wholeTechnicalSections(flat []flatEntry, businessIDs map[string]bool) ([]export.Section, []string) {
	firstTOC, frontEnd, frontCount := -1, -1, 0
	rootIndex, rootCount, extraTOC := -1, 0, 0
	for i, entry := range flat {
		if entry.Level == 1 {
			rootIndex = i
			rootCount++
		}
		if !entry.Leaf || entry.Mode != "directory-generate" {
			continue
		}
		if firstTOC >= 0 {
			extraTOC++
			continue
		}
		firstTOC = i
		frontEnd, frontCount = rootIndex, rootCount
	}

	var warnings []string
	if extraTOC > 0 {
		first := flat[firstTOC]
		warnings = append(warnings, fmt.Sprintf("只在“小节 %s %s”生成目录，其余 %d 个目录小节已标为待填写", first.Number, first.Title, extraTOC))
	}
	sections := make([]export.Section, 0, len(flat))
	for i, entry := range flat {
		section := export.Section{
			NodeID: entry.NodeID, Title: entry.Title, Level: entry.Level, Content: entry.Content,
			Number: entry.Number, Front: i <= frontEnd, TOC: i == firstTOC, Business: businessIDs[entry.NodeID],
		}
		switch {
		case section.Front || section.TOC:
			section.Number = ""
		case frontCount > 0:
			root, suffix, nested := strings.Cut(entry.Number, ".")
			start, _ := strconv.Atoi(root)
			if start <= frontCount {
				section.Number = ""
				break
			}
			section.Number = strconv.Itoa(start - frontCount)
			if nested {
				section.Number += "." + suffix
			}
		}
		if section.TOC {
			section.Content = ""
		} else if entry.Leaf && !section.Business && strings.TrimSpace(section.Content) == "" {
			section.Pending = pendingTechnicalSection(entry)
			if isTechnicalContentMode(&entry.Mode) {
				warnings = append(warnings, fmt.Sprintf("小节 %s %s 的正文尚未生成，已标为待填写", entry.Number, entry.Title))
			}
		}
		sections = append(sections, section)
	}
	return sections, warnings
}

func pendingTechnicalSection(entry flatEntry) string {
	switch entry.Mode {
	case "template-fill":
		return "按招标文件格式补充本节内容"
	case "rule-page":
		return "按招标文件要求逐项编制本节并填写页码"
	case "directory-generate":
		return "生成或更新目录"
	case "manual-fill":
		return "补充本节内容"
	case "other":
		if note := strings.TrimSpace(entry.Note); note != "" {
			return note
		}
		return "该小节采用其他特殊处理模式"
	default:
		if isTechnicalContentMode(&entry.Mode) {
			return "本节正文（未生成完成）"
		}
		return "补充本节内容"
	}
}

// selectBusinessExportChapters resolves source ranges from the saved, filled Word.
// Only ranges still attached to the outline are sent to the converter.
func selectBusinessExportChapters(flat []flatEntry, business *service.BusinessTemplateExport) (*export.BusinessTemplate, map[string]bool) {
	leaves := make(map[string]string, len(flat))
	for _, entry := range flat {
		if entry.Leaf {
			leaves[entry.NodeID] = entry.Mode
		}
	}
	businessIDs := make(map[string]bool, len(business.Chapters))
	for _, chapter := range business.Chapters {
		mode, exists := leaves[chapter.ID]
		if exists && !isTechnicalContentMode(&mode) && mode != "directory-generate" && chapter.Generated == nil {
			businessIDs[chapter.ID] = true
		}
	}

	valid := &export.BusinessTemplate{
		AssetID: business.AssetID, Document: business.Document,
		SignatureFieldIDs: business.SignatureFieldIDs, IdleListFieldIDs: business.IdleListFieldIDs,
	}
	for _, chapter := range business.Chapters {
		if chapter.Generated == nil {
			if businessIDs[chapter.ID] {
				valid.Chapters = append(valid.Chapters, chapter)
			}
			continue
		}
		after := chapter.Generated.After
		_, hasHost := leaves[after]
		if (chapter.Generated.Mode == "body" && businessIDs[after]) || (chapter.Generated.Mode == "attach" && hasHost) {
			valid.Chapters = append(valid.Chapters, chapter)
		}
	}
	if len(valid.Chapters) == 0 {
		return nil, nil
	}
	return valid, businessIDs
}
