package service

import (
	"crypto/sha256"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

type TechnicalScoringPoint struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Weight      *float64 `json:"weight"`
	Requirement string   `json:"requirement"`
	Reference   string   `json:"reference,omitempty"`
	Source      string   `json:"source"`
}

type TechnicalScoringReview struct {
	Points        []TechnicalScoringPoint `json:"points"`
	DeclaredTotal *float64                `json:"declaredTotal,omitempty"`
	Rules         string                  `json:"rules,omitempty"`
	Warning       string                  `json:"warning,omitempty"`
}

var (
	scoringHeading      = regexp.MustCompile(`^(#{1,6})\s+(.+)$`)
	scoringNumbering    = regexp.MustCompile(`^(?:[（(]?[一二三四五六七八九十百\d]+[)）、.．]\s*)+`)
	scoringSection      = regexp.MustCompile(`^(?:技术(?:标|文件|部分)?(?:评[分审](?:标准|细则|要求)?)|施工组织设计评分(?:标准|细则)?)(?:$|[（(：:])`)
	scoringTotal        = regexp.MustCompile(`^(?:技术(?:标|文件|部分)?(?:评分)?(?:总分|分值)|技术(?:标|文件|部分)评分满分)[：:]\s*(\d+(?:\.\d+)?)\s*分\s*[。.]?$`)
	scoringHeadingTotal = regexp.MustCompile(`[（(][^（）()]*?(\d+(?:\.\d+)?)\s*分[）)]$`)
	scoringBullet       = regexp.MustCompile(`^(?:[-+*]\s+|\d+[.、)]\s*)(.+)$`)
	scoringListScore    = regexp.MustCompile(`^(.+?)[：:]\s*(\d+(?:\.\d+)?\s*分|未单列分值|未单列|未明确分值|未注明分值)(?:$|[。．：:；;，,]\s*)(.*)$`)
	scoringParenScore   = regexp.MustCompile(`^(.+?)[（(]\s*(\d+(?:\.\d+)?\s*分)\s*[）)]\s*(?:[。．：:；;，,]\s*|$)(.*)$`)
	scoringScoreCell    = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*(?:分)?$`)
	scoringEmphasis     = regexp.MustCompile(`\*\*([^*]+)\*\*|__([^_]+)__`)
)

// DeriveTechnicalScoring reads the scoring artifact, including older Markdown lists.
func DeriveTechnicalScoring(tasks map[string]any) *TechnicalScoringReview {
	for _, id := range []string{"scoringCriteria", "businessScoring"} {
		item, _ := tasks[id].(map[string]any)
		status, _ := item["status"].(string)
		content, _ := item["content"].(string)
		if (status == "" || status == "success") && strings.TrimSpace(content) != "" {
			return parseTechnicalScoring(content)
		}
	}
	return nil
}

func parseTechnicalScoring(markdown string) *TechnicalScoringReview {
	review := &TechnicalScoringReview{Points: []TechnicalScoringPoint{}}
	var document, reference string
	var rules []string
	var inRules, foundSection bool
	level, ruleIndent, currentPoint := 0, -1, -1
	var columns map[string]int
	seen := map[string]bool{}
	setTotal := func(total *float64) {
		if total == nil {
			return
		}
		if review.DeclaredTotal != nil && *review.DeclaredTotal != *total {
			review.Warning = "解析中的技术总分有冲突，请对照原文核对。"
			return
		}
		review.DeclaredTotal = total
	}
	for _, raw := range strings.Split(markdown, "\n") {
		line := strings.TrimSpace(raw)
		plain := scoringEmphasis.ReplaceAllString(line, "$1$2")
		if match := scoringHeading.FindStringSubmatch(plain); match != nil {
			depth, heading := len(match[1]), match[2]
			if level > 0 && depth <= level {
				level, inRules = 0, false
			}
			if level == 0 && scoringSection.MatchString(scoringNumbering.ReplaceAllString(heading, "")) {
				if foundSection {
					review.Warning = "解析中有多个技术评分小节，请对照当前标段的评标办法核对。"
					break
				}
				foundSection, level = true, depth
				reference = strings.Trim(strings.Join([]string{document, heading}, " / "), " /")
				if total := scoringHeadingTotal.FindStringSubmatch(heading); total != nil {
					setTotal(scoringValue(total[1]))
				}
			} else if level == 0 && depth == 1 {
				document = heading
			} else if level > 0 {
				inRules, ruleIndent = scoringRule(heading), -1
			}
			columns, currentPoint = nil, -1
			continue
		}
		bullet := scoringBullet.FindStringSubmatch(plain)
		if bullet != nil {
			plain = strings.TrimSpace(bullet[1])
		}
		if match := scoringTotal.FindStringSubmatch(plain); match != nil {
			setTotal(scoringValue(match[1]))
			continue
		}
		if level == 0 || line == "" {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " \t"))
		if inRules && ruleIndent >= 0 && bullet != nil && indent <= ruleIndent {
			inRules = false
		}
		if inRules {
			rules = append(rules, strings.TrimRight(raw, "\r"))
			continue
		}
		title, _, _ := strings.Cut(strings.ReplaceAll(plain, "：", ":"), ":")
		if bullet != nil && scoringRule(title) {
			inRules, ruleIndent, currentPoint = true, indent, -1
			rules = append(rules, strings.TrimRight(raw, "\r"))
			continue
		}

		point := TechnicalScoringPoint{Reference: reference, Source: "parsed"}
		if strings.HasPrefix(line, "|") {
			cells := scoringTableCells(plain)
			if header := scoringTableColumns(cells); header != nil {
				columns, currentPoint = header, -1
				continue
			}
			get := func(key string) string {
				if index, ok := columns[key]; ok && index < len(cells) {
					return cells[index]
				}
				return ""
			}
			point.Title, point.Requirement = get("title"), get("detail")
			if score := get("score"); strings.ContainsAny(score, "%％") {
				point.Requirement = strings.TrimSpace("原文权重 " + score + "。" + point.Requirement)
			} else {
				point.Weight = scoringValue(score)
			}
			if ref := get("reference"); ref != "" && ref != "—" && ref != "未注明" {
				point.Reference = ref
			}
		} else if currentPoint >= 0 && indent > 0 {
			p := &review.Points[currentPoint]
			p.Requirement = strings.TrimSpace(p.Requirement + "\n" + line)
			continue
		} else if bullet != nil {
			columns = nil
			currentPoint = -1
			match := scoringListScore.FindStringSubmatch(plain)
			if match == nil {
				match = scoringParenScore.FindStringSubmatch(plain)
			}
			if match != nil {
				point.Title, point.Weight, point.Requirement = match[1], scoringValue(match[2]), match[3]
			}
		}
		point.Title = strings.TrimSpace(point.Title)
		if strings.Trim(point.Title, "-: ") == "" || scoringSummary(point.Title) {
			continue
		}
		if scoringRule(point.Title) {
			rules = append(rules, "- "+point.Title+" "+point.Requirement)
			continue
		}
		if seen[point.Title] {
			review.Warning = "解析中存在同名评分项，请对照原文核对是否为重复项。"
			continue
		}
		seen[point.Title] = true
		key := sha256.Sum256([]byte(point.Title))
		point.ID = fmt.Sprintf("criterion_%x", key[:8])
		review.Points = append(review.Points, point)
		currentPoint = len(review.Points) - 1
	}
	review.Rules = strings.Join(rules, "\n")
	weights := make([]*float64, 0, len(review.Points))
	for _, point := range review.Points {
		weights = append(weights, point.Weight)
	}
	if review.Warning == "" && !ScoringTotalMatches(review.DeclaredTotal, weights) {
		review.Warning = "评分明细与技术总分不一致，请核对缺项、重复项和分值。"
	}
	return review
}

func ScoringTotalMatches(declared *float64, weights []*float64) bool {
	if declared == nil {
		return true
	}
	var sum float64
	complete := true
	for _, weight := range weights {
		if weight == nil {
			complete = false
		} else {
			sum += *weight
		}
	}
	return sum <= *declared+1e-7 && (!complete || math.Abs(sum-*declared) < 1e-7)
}

func scoringValue(value string) *float64 {
	match := scoringScoreCell.FindStringSubmatch(strings.TrimSpace(value))
	if match == nil {
		return nil
	}
	weight, err := strconv.ParseFloat(match[1], 64)
	if err != nil || weight <= 0 || math.IsInf(weight, 0) || math.IsNaN(weight) {
		return nil
	}
	return &weight
}

func scoringSummary(title string) bool {
	for _, prefix := range []string{"总分", "小计", "合计", "总计", "说明", "备注", "前置条件", "技术文件分值", "技术部分总分"} {
		if strings.HasPrefix(title, prefix) {
			return true
		}
	}
	return false
}

func scoringRule(title string) bool {
	for _, word := range []string{"扣分", "归零", "零分", "超页", "废标", "否决"} {
		if strings.Contains(title, word) {
			return true
		}
	}
	return false
}

func scoringTableCells(line string) []string {
	line = strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|")
	cells := strings.Split(strings.ReplaceAll(line, `\|`, "\x00"), "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(strings.ReplaceAll(cells[i], "\x00", "|"))
	}
	return cells
}

func scoringTableColumns(cells []string) map[string]int {
	columns := make(map[string]int)
	for i, cell := range cells {
		switch cell {
		case "评分项", "评分项名称", "评分大项", "评分因素", "评审因素", "评分要素", "评审项", "评审内容":
			columns["title"] = i
		case "最高分", "满分", "分值", "分值权重", "权重", "分值（分）", "分值(分)":
			columns["score"] = i
		case "评分标准", "评分细则", "评审标准", "得分要求":
			columns["detail"] = i
		case "原文位置", "原文条款", "来源", "数据来源":
			columns["reference"] = i
		}
	}
	_, hasTitle := columns["title"]
	_, hasScore := columns["score"]
	if !hasTitle || !hasScore {
		return nil
	}
	return columns
}

// ReviewedTechnicalScoringPoints gives precedence to an explicitly saved review.
func (st *PlanState) ReviewedTechnicalScoringPoints() []TechnicalScoringPoint {
	if st.ScoringPoints == nil {
		if st.TechnicalScoring != nil {
			return st.TechnicalScoring.Points
		}
		return nil
	}
	points := make([]TechnicalScoringPoint, 0, len(st.ScoringPoints))
	for _, raw := range st.ScoringPoints {
		row, _ := raw.(map[string]any)
		title, _ := row["title"].(string)
		title = strings.TrimSpace(title)
		if title == "" {
			continue
		}
		requirement, _ := row["requirement"].(string)
		id, _ := row["id"].(string)
		reference, _ := row["reference"].(string)
		points = append(points, TechnicalScoringPoint{
			ID: id, Reference: reference, Title: title, Requirement: strings.TrimSpace(requirement), Weight: scoringValue(fmt.Sprint(row["weight"])),
		})
	}
	return points
}

func (st *PlanState) ValidateTechnicalScoring() error {
	review := st.TechnicalScoring
	if review == nil {
		return nil
	}
	if st.ScoringPoints == nil && review.Warning != "" {
		return fmt.Errorf("%s", review.Warning)
	}
	points := st.ReviewedTechnicalScoringPoints()
	weights := make([]*float64, 0, len(points))
	for _, point := range points {
		weights = append(weights, point.Weight)
	}
	if !ScoringTotalMatches(review.DeclaredTotal, weights) {
		return fmt.Errorf("评分表与技术总分 %g 分不一致，请核对并保存评分点", *review.DeclaredTotal)
	}
	return nil
}
