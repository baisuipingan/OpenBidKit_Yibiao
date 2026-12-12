package content

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const (
	originalPlanFile       = "original-plan.md"
	originalPlanRangesFile = "original-plan-ranges.md"
)

var originalHeadingPattern = regexp.MustCompile(`^ {0,3}(#{1,6})[ \t]+(.+)$`)
var headingNumberPrefix = regexp.MustCompile(`^(?:第[一二三四五六七八九十百千万0-9]+[章节篇部分]|[一二三四五六七八九十百千万]+[、.．]|[（(][一二三四五六七八九十百千万0-9]+[）)]|[0-9]+(?:[.．][0-9]+)*[、.．）) \t]+)[、.．：: \t]*`)

type originalHeading struct {
	key   string
	level int
	path  []string
	line  int
}

// formatOriginalPlanRanges proposes only unambiguous heading matches and keeps
// the source document as the authority for related or differently named material.
func formatOriginalPlanRanges(source []byte, sections []Section) string {
	lines := originalPlanLines(source)
	headings := originalPlanHeadings(lines)

	var ranges strings.Builder
	for _, section := range sections {
		sectionPath := strings.Split(section.Path, " > ")
		for i, part := range sectionPath {
			sectionPath[i] = originalHeadingKey(part)
		}
		title := originalHeadingKey(section.Title)
		if title == "" {
			continue
		}

		best, score, duplicate := -1, 0, false
		for i, heading := range headings {
			if heading.key != title || originalRangeEnd(lines, headings, i) <= heading.line+1 {
				continue
			}
			match := 1
			for match < len(sectionPath) && match < len(heading.path) {
				if sectionPath[len(sectionPath)-match-1] != heading.path[len(heading.path)-match-1] {
					break
				}
				match++
			}
			if match > score {
				best, score, duplicate = i, match, false
			} else if match == score {
				duplicate = true
			}
		}
		if best >= 0 && !duplicate {
			fmt.Fprintf(&ranges, "- %q：读取原方案第 %d–%d 行并核对当前小节\n",
				section.NodeID, headings[best].line+2, originalRangeEnd(lines, headings, best))
		}
	}
	if ranges.Len() == 0 {
		return ""
	}
	return "# 原方案目录定位\n\n行号从 1 开始，包含首尾。请结合招标要求筛选原文。\n\n" + ranges.String()
}

func originalPlanHeadings(lines []string) []originalHeading {
	var headings []originalHeading
	var parents []originalHeading
	var fence byte
	var fenceSize int
	inTable := false
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " ")
		if len(line)-len(trimmed) <= 3 && len(trimmed) >= 3 &&
			(strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")) {
			size := len(trimmed) - len(strings.TrimLeft(trimmed, string(trimmed[0])))
			if fence == 0 {
				fence, fenceSize = trimmed[0], size
			} else if fence == trimmed[0] && size >= fenceSize && strings.TrimSpace(trimmed[size:]) == "" {
				fence = 0
			}
			continue
		}
		if fence != 0 {
			continue
		}

		lower := strings.ToLower(line)
		if strings.Contains(lower, "<table") {
			inTable = true
		}
		if inTable {
			if strings.Contains(lower, "</table>") {
				inTable = false
			}
			continue
		}

		match := originalHeadingPattern.FindStringSubmatch(line)
		if len(match) == 0 {
			continue
		}
		key := originalHeadingKey(match[2])
		if key == "" {
			continue
		}
		level := len(match[1])
		for len(parents) > 0 && parents[len(parents)-1].level >= level {
			parents = parents[:len(parents)-1]
		}
		path := make([]string, 0, len(parents)+1)
		for _, parent := range parents {
			path = append(path, parent.key)
		}
		heading := originalHeading{key: key, level: level, path: append(path, key), line: i}
		headings = append(headings, heading)
		parents = append(parents, heading)
	}
	return headings
}

// originalRangeEnd is the exclusive zero-based end and the inclusive one-based end.
func originalRangeEnd(lines []string, headings []originalHeading, index int) int {
	end := len(lines)
	if index+1 < len(headings) {
		end = headings[index+1].line
	}
	for end > headings[index].line+1 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return end
}

func originalHeadingKey(title string) string {
	title = headingNumberPrefix.ReplaceAllString(strings.TrimSpace(title), "")
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, title)
}

func originalPlanLines(source []byte) []string {
	normalized := strings.ReplaceAll(strings.ReplaceAll(string(source), "\r\n", "\n"), "\r", "\n")
	return strings.Split(normalized, "\n")
}
