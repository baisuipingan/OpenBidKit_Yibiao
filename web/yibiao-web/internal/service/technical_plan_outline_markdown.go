package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/bidsection"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

// TenderMarkdownSource describes a source without an original DOCX. Coordinates
// are one-based and End is exclusive, including gaps for excluded or blank lines.
type TenderMarkdownSource struct {
	SourceID string
	FileName string
	End      int
	Entries  []TenderMarkdownLine
	Excluded map[int]bool
}

type TenderMarkdownLine struct {
	Position int
	Text     string
}

func (source TenderMarkdownSource) ModelText() string {
	var out strings.Builder
	fmt.Fprintf(&out, "\n来源 ID %s  文件 %s  行号范围 [1, %d)\n",
		source.SourceID, strings.Join(strings.Fields(source.FileName), " "), source.End)
	for _, line := range source.Entries {
		fmt.Fprintf(&out, "L%06d | %s\n", line.Position, line.Text)
	}
	return out.String()
}

// ListTenderMarkdownLines reads the original Markdown assets from the project
// scope and omits other lots' text while retaining the source line numbers.
func (s *TechnicalPlanService) ListTenderMarkdownLines(ctx context.Context, tenantID, projectID string, state *PlanState) ([]TenderMarkdownSource, error) {
	if state == nil || !slices.ContainsFunc(state.TenderFiles, func(file TenderFile) bool { return file.SourceDocxPath == "" }) {
		return nil, nil
	}
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	scope := storage.Scope{TenantID: tid.String(), ProjectID: pid.String()}
	parts := make([]string, len(state.TenderFiles))
	for index, source := range state.TenderFiles {
		if source.SourceDocxPath != "" && state.SelectedSectionID == "" {
			continue
		}
		markdown, err := readTenderAsset(ctx, s.artifacts, scope, source.MarkdownPath)
		if err != nil {
			return nil, fmt.Errorf("读取招标文件 %s 的原文行失败: %w", source.FileName, err)
		}
		if source.ContentHash != "" && hashString(markdown) != source.ContentHash {
			return nil, ErrTenderSourceChanged
		}
		parts[index] = markdown
	}
	var masks [][]bool
	if state.SelectedSectionID != "" {
		if state.TenderFile == nil || hashString(strings.Join(parts, "\n\n")) != state.TenderFile.OriginalContentHash {
			return nil, ErrTenderSourceChanged
		}
		data, err := json.Marshal(state.BidSections)
		if err != nil {
			return nil, err
		}
		var lots []bidsection.Section
		if err := json.Unmarshal(data, &lots); err != nil {
			return nil, err
		}
		masks, err = bidsection.SourceLineMasks(parts, lots, state.SelectedSectionID)
		if err != nil {
			return nil, err
		}
	}

	var output []TenderMarkdownSource
	for i, source := range state.TenderFiles {
		if source.SourceDocxPath != "" {
			continue
		}
		var keep []bool
		if masks != nil {
			keep = masks[i]
		}
		numbered := tenderMarkdownLines(source, parts[i], keep)
		if len(numbered.Entries) > 0 {
			output = append(output, numbered)
		}
	}
	return output, nil
}

var tenderOutlineNewlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func tenderMarkdownLines(source TenderFile, markdown string, keep []bool) TenderMarkdownSource {
	lines := strings.Split(tenderOutlineNewlines.Replace(markdown), "\n")
	output := TenderMarkdownSource{SourceID: source.ID, FileName: source.FileName, End: len(lines) + 1}
	if keep != nil {
		output.Excluded = make(map[int]bool)
	}
	for i, line := range lines {
		if keep != nil && !keep[i] {
			output.Excluded[i+1] = true
			continue
		}
		if strings.TrimSpace(line) != "" {
			output.Entries = append(output.Entries, TenderMarkdownLine{Position: i + 1, Text: line})
		}
	}
	return output
}
