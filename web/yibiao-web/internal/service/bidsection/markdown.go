package bidsection

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

type LineRange struct {
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
	Reason    string `json:"reason,omitempty"`
}

func (r LineRange) within(first, last int) bool {
	return r.StartLine >= first && r.EndLine >= r.StartLine && r.EndLine <= last
}

type Section struct {
	ID            string      `json:"id"`
	Index         int         `json:"index"`
	Unit          string      `json:"unit"`
	Title         string      `json:"title"`
	HeadLine      string      `json:"headLine"`
	Description   string      `json:"description"`
	IncludeRanges []LineRange `json:"includeRanges"`
	Evidence      []string    `json:"evidence"`
}

var newlineReplacer = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func normalizeNewlines(markdown string) string {
	return newlineReplacer.Replace(markdown)
}

// splitText prefers a nearby line break and never splits a UTF-8 character.
func splitText(source string, limit int) []string {
	var segments []string
	for source != "" {
		cut := len(source)
		lineBreak := 0
		count := 0
		for offset, r := range source {
			if count == limit {
				cut = offset
				if lineBreak > 0 {
					cut = lineBreak
				}
				break
			}
			count++
			if r == '\n' && count >= limit-limit/5 {
				lineBreak = offset + 1
			}
		}
		segments = append(segments, source[:cut])
		source = source[cut:]
	}
	return segments
}

type numberedChunk struct {
	text        string
	first, last int
}

func numberedChunks(markdown string, budget int) []numberedChunk {
	var chunks []numberedChunk
	var buffer strings.Builder
	var first, last, size int
	flush := func() {
		chunks = append(chunks, numberedChunk{buffer.String(), first, last})
		buffer.Reset()
		size = 0
	}
	for index, line := range strings.Split(markdown, "\n") {
		lineNumber := index + 1
		label := fmt.Sprintf("L%06d", lineNumber)
		// Leave room for the line label and the display-only fragment counter.
		partLimit := min(2000, budget-40)
		parts := splitText(line, partLimit)
		if len(parts) == 0 {
			parts = []string{""}
		}
		for partIndex, part := range parts {
			row := label
			if len(parts) > 1 {
				row += fmt.Sprintf("[%d/%d]", partIndex+1, len(parts))
			}
			row += " | " + part + "\n"
			rowSize := utf8.RuneCountInString(row)
			if size > 0 && size+rowSize > budget {
				flush()
			}
			if size == 0 {
				first = lineNumber
			}
			last = lineNumber
			size += rowSize
			buffer.WriteString(row)
		}
	}
	if size > 0 {
		flush()
	}
	return chunks
}

// ScopeMarkdown removes ranges exclusive to other sections. Unassigned lines
// are common to the tender, and shared ranges are preserved for the selection.
func ScopeMarkdown(markdown string, sections []Section, selectedID string) (string, error) {
	lines := strings.Split(normalizeNewlines(markdown), "\n")
	keep, err := selectedLines(len(lines), sections, selectedID)
	if err != nil {
		return "", err
	}
	kept := lines[:0]
	for index, line := range lines {
		if keep[index] {
			kept = append(kept, line)
		}
	}
	output := strings.Join(kept, "\n")
	if strings.TrimSpace(output) == "" {
		return "", errors.New("生成投标范围工作副本失败，请重新提取标段")
	}
	return output, nil
}

// SourceLineMasks maps the merged mark-up line selection to each original file.
func SourceLineMasks(parts []string, sections []Section, selectedID string) ([][]bool, error) {
	total := max(0, len(parts)-1)
	counts := make([]int, len(parts))
	for index, part := range parts {
		counts[index] = strings.Count(normalizeNewlines(part), "\n") + 1
		total += counts[index]
	}
	keep, err := selectedLines(total, sections, selectedID)
	if err != nil {
		return nil, err
	}
	var scoped [][]bool
	offset := 0
	for _, size := range counts {
		scoped = append(scoped, keep[offset:offset+size])
		offset += size + 1
	}
	return scoped, nil
}

func selectedLines(lineCount int, sections []Section, selectedID string) ([]bool, error) {
	if selectedID == "" {
		return nil, errors.New("未找到选择的投标范围")
	}

	const (
		selected uint8 = 1 << iota
		other
	)
	ownership := make([]uint8, lineCount)
	seenIDs := make(map[string]bool, len(sections))
	for _, section := range sections {
		if section.ID == "" || seenIDs[section.ID] {
			return nil, errors.New("标段编号无效，请重新识别")
		}
		seenIDs[section.ID] = true
		if len(section.IncludeRanges) == 0 {
			return nil, fmt.Errorf("标段 %s 缺少有效范围，请重新识别", section.ID)
		}
		flag := other
		if section.ID == selectedID {
			flag = selected
		}
		for _, r := range section.IncludeRanges {
			if !r.within(1, lineCount) {
				return nil, fmt.Errorf("标段 %s 行号范围无效，请重新识别", section.ID)
			}
			for i := r.StartLine - 1; i < r.EndLine; i++ {
				ownership[i] |= flag
			}
		}
	}
	if !seenIDs[selectedID] {
		return nil, errors.New("未找到选择的投标范围")
	}

	keep := make([]bool, len(ownership))
	for index, mask := range ownership {
		keep[index] = mask != other
	}
	return keep, nil
}
