package service

import (
	"regexp"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
)

type ruleBasisUse struct {
	References []string `json:"references,omitempty"`
	TenderOnly []string `json:"tender_only,omitempty"`
}

func scoringInputs(tables []businesstemplate.RuleTable, analysis map[string]any) (map[string]string, map[string]ruleBasisUse) {
	overall := ruleAnalysisText(analysis["scoringCriteria"])
	categories := splitRuleScoring(overall)
	business := resolveRuleScoring(ruleAnalysisText(analysis["businessScoring"]), "business", overall, categories)
	technical := resolveRuleScoring(ruleAnalysisText(analysis["techRequirements"]), "technical", "", nil)
	if technical == "" {
		technical = ruleAnalysisText(analysis["technicalRequirements"])
	}
	available := map[string]string{
		"technical_scoring": categories["technical"], "technical_requirements": technical, "business_scoring": business,
	}
	groups := []struct {
		basis string
		keys  []string
	}{
		{"technical", []string{"technical_scoring", "technical_requirements"}},
		{"business", []string{"business_scoring"}},
	}
	scoring := map[string]string{}
	byTable := make(map[string]ruleBasisUse, len(tables))
	for _, table := range tables {
		var usage ruleBasisUse
		for _, group := range groups {
			if table.Basis != "both" && table.Basis != group.basis {
				continue
			}
			before := len(usage.References)
			for _, key := range group.keys {
				if text := available[key]; text != "" {
					scoring[key] = text
					usage.References = append(usage.References, key)
				}
			}
			if len(usage.References) == before {
				usage.TenderOnly = append(usage.TenderOnly, group.basis)
			}
		}
		byTable[table.ID] = usage
	}
	return scoring, byTable
}

func resolveRuleScoring(dedicated, basis, overall string, categories map[string]string) string {
	if dedicated == overall {
		return categories[basis]
	}
	if parts := splitRuleScoring(dedicated); len(parts) != 0 {
		return parts[basis]
	}
	if dedicated != "" {
		return dedicated
	}
	return categories[basis]
}

func ruleAnalysisText(value any) string {
	var status, text string
	switch item := value.(type) {
	case map[string]any:
		status, _ = item["status"].(string)
		text, _ = item["content"].(string)
	case *AnalysisItemResult:
		if item != nil {
			status, text = item.Status, item.Content
		}
	}
	text = strings.TrimSpace(text)
	if status != "success" {
		return ""
	}
	switch text {
	case "未提取到", "没有提及", "招标文件未提及":
		return ""
	default:
		return text
	}
}

var ruleScoringHeading = regexp.MustCompile(`^(?:(?:#{1,6}|[-+*•])\s+)?(?:(?:第?[一二三四五六七八九十百零0-9]+(?:部分|章|节|[、.．)）])|[（(][一二三四五六七八九十百零0-9]+[)）])\s*)?\**(技术|商务|价格)(?:评分(?:标准|细则|要求)?|部分|分|标评分)\**\s*(?:[：:]|[（(][^()（）]*[)）])?\s*\**$`)
var ruleMarkdownHeading = regexp.MustCompile(`^(#{1,6})\s+`)

// splitRuleScoring accepts explicit category headings from the combined Web
// scoring analysis. Unclassified text is kept out of scoped scoring references.
func splitRuleScoring(combined string) map[string]string {
	categories := map[string][]string{}
	categoryNames := map[string]string{"技术": "technical", "商务": "business", "价格": "price"}
	var current string
	var currentLevel int
	for _, line := range strings.Split(combined, "\n") {
		trimmed := strings.TrimSpace(line)
		heading := ruleMarkdownHeading.FindStringSubmatch(trimmed)
		level := 0
		if len(heading) > 0 {
			level = len(heading[1])
		}
		match := ruleScoringHeading.FindStringSubmatch(trimmed)
		if len(match) > 0 {
			current = categoryNames[match[1]]
			currentLevel = level
			continue
		}
		if level > 0 && (currentLevel == 0 || level <= currentLevel) {
			current = ""
		}
		if current != "" {
			categories[current] = append(categories[current], line)
		}
	}
	result := make(map[string]string, len(categories))
	for category, lines := range categories {
		if text := strings.TrimSpace(strings.Join(lines, "\n")); text != "" {
			result[category] = text
		}
	}
	return result
}
