package feasibility

import "strings"

// ImageGuidance holds the text of a two-line Markdown illustration suggestion.
type ImageGuidance struct {
	Title       string
	Description string
}

// SplitImageGuidance returns Markdown segments before, between and after the recognized
// suggestions. With no matching block, it returns the original Markdown unchanged.
func SplitImageGuidance(markdown string) ([]string, []ImageGuidance) {
	lines := strings.Split(markdown, "\n")
	var segments []string
	var guidance []ImageGuidance
	var fence byte
	var fenceLength int
	start := 0
	for i := 0; i+1 < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		trimmed := strings.TrimLeft(line, " ")
		if len(line)-len(trimmed) > 3 || trimmed == "" {
			continue
		}
		marker := trimmed[0]
		if marker == '`' || marker == '~' {
			length := len(trimmed) - len(strings.TrimLeft(trimmed, string(marker)))
			switch {
			case fence != 0 && marker == fence && length >= fenceLength && strings.TrimSpace(trimmed[length:]) == "":
				fence = 0
			case fence == 0 && length >= 3 && (marker != '`' || !strings.Contains(trimmed[length:], "`")):
				fence, fenceLength = marker, length
			}
			continue
		}
		if fence != 0 || (i > 0 && isQuoteLine(lines[i-1])) || (i+2 < len(lines) && isQuoteLine(lines[i+2])) {
			continue
		}
		title, titleOK := guidanceLine(trimmed, "📸 **【插图指引】：", "**")
		description, descriptionOK := guidanceLine(lines[i+1], "*说明：", "*")
		if !titleOK || !descriptionOK {
			continue
		}
		segments = append(segments, strings.Join(lines[start:i], "\n"))
		guidance = append(guidance, ImageGuidance{Title: title, Description: description})
		i++
		start = i + 1
	}
	return append(segments, strings.Join(lines[start:], "\n")), guidance
}

func isQuoteLine(line string) bool {
	trimmed := strings.TrimLeft(line, " ")
	return len(line)-len(trimmed) <= 3 && strings.HasPrefix(trimmed, ">")
}

func guidanceLine(line, prefix, suffix string) (string, bool) {
	if !isQuoteLine(line) {
		return "", false
	}
	content := strings.TrimSpace(strings.TrimPrefix(strings.TrimLeft(line, " "), ">"))
	content, hasPrefix := strings.CutPrefix(content, prefix)
	content, hasSuffix := strings.CutSuffix(content, suffix)
	content = strings.TrimSpace(content)
	return content, hasPrefix && hasSuffix && content != ""
}
