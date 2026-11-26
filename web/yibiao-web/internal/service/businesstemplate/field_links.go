package businesstemplate

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

type FieldLink struct {
	Source string `json:"source"`
	Form   string `json:"form"`
	Kind   string `json:"kind,omitempty"`
}

func SuggestFieldLinks(ctx context.Context, model RulePositionModel, fields []Field) map[string]FieldLink {
	if model == nil {
		return nil
	}
	var text []Field
	listRows := ListRows(fields)
	for _, field := range fields {
		if linkableField(field) && !listRows[field.ID] {
			text = append(text, field)
		}
	}
	if len(text) < 2 {
		return nil
	}
	data, err := json.Marshal(text)
	if err != nil {
		return nil
	}
	response, err := model(ctx, fieldLinkPrompt+string(data))
	if err != nil {
		return nil
	}
	response = strings.TrimSpace(response)
	if strings.HasPrefix(response, "```") && strings.HasSuffix(response, "```") {
		_, body, _ := strings.Cut(response, "\n")
		response = strings.TrimSpace(strings.TrimSuffix(body, "```"))
	}
	var result struct {
		Links []struct {
			Target string `json:"target"`
			FieldLink
		} `json:"links"`
	}
	if err := json.Unmarshal([]byte(response), &result); err != nil {
		return nil
	}
	known := make(map[string]bool, len(text))
	for _, field := range text {
		known[field.ID] = true
	}
	candidates := make(map[string]FieldLink)
	conflicting := make(map[string]bool)
	for _, link := range result.Links {
		link.Kind = ""
		if !known[link.Target] || !known[link.Source] || link.Target == link.Source ||
			(link.Form != "same" && link.Form != "uppercase") {
			continue
		}
		if previous, exists := candidates[link.Target]; exists && previous != link.FieldLink {
			conflicting[link.Target] = true
		}
		candidates[link.Target] = link.FieldLink
	}
	valid := make(map[string]FieldLink)
	for target, link := range candidates {
		if _, chained := candidates[link.Source]; !chained && !conflicting[target] {
			valid[target] = link
		}
	}
	return valid
}

func linkableField(field Field) bool {
	return field.Kind == "text" && field.FillBy != "rule" && !field.Signature && !field.Entry
}

const fieldLinkPrompt = `识别投标模版中文字字段的联动关系。下方是带字段编号和上下文的材料。先确认字段描述的是同一项信息。需要原值复制的位置使用 same，需要将同一笔小写金额换成中文大写的位置使用 uppercase，source 为小写金额字段，target 为大写金额字段。金额、税率、不同款项和不同统计口径各自独立。字段拆成年月日或其它部分时分别保留。一个目标只写一次，来源不能又是联动目标。不确定时保留各字段独立填写。只返回 {"links":[{"target":"f0002","source":"f0001","form":"uppercase"}]}。字段 JSON：
`

// ApplyFieldLinks derives the Word values from confirmed source inputs. The
// browser may also send preview values for linked targets.
func ApplyFieldLinks(values map[string]string, links map[string]FieldLink) {
	for target, link := range links {
		if link.Kind == "attachment" {
			continue
		}
		delete(values, target)
		source := strings.TrimSpace(values[link.Source])
		switch link.Form {
		case "same":
			if source != "" {
				values[target] = source
			}
		case "uppercase":
			if amount, ok := toChineseAmount(source); ok {
				values[target] = amount
			}
		}
	}
}

var chineseAmountPattern = regexp.MustCompile(`^([0-9]+)(?:\.([0-9]{1,2}))?$`)
var chineseFinancialDigits = []string{"零", "壹", "贰", "叁", "肆", "伍", "陆", "柒", "捌", "玖"}
var financialDigitPlaces = []string{"", "拾", "佰", "仟"}
var financialGroups = []string{"", "万", "亿", "万亿"}

// toChineseAmount follows the same decimal and spacing rules as the desktop
// confirmation form. It works with decimal strings to avoid rounding.
func toChineseAmount(value string) (string, bool) {
	clean := strings.Map(func(c rune) rune {
		if c == ',' || c == '，' || c == '￥' || c == '¥' || c == '\ufeff' || unicode.IsSpace(c) {
			return -1
		}
		return c
	}, value)
	match := chineseAmountPattern.FindStringSubmatch(strings.TrimSuffix(clean, "元"))
	if match == nil {
		return "", false
	}
	integer := strings.TrimLeft(match[1], "0")
	if len(integer) > 16 {
		return "", false
	}
	fraction := match[2] + "00"
	jiao, fen := fraction[0]-'0', fraction[1]-'0'
	if integer == "" && jiao == 0 && fen == 0 {
		return "零元整", true
	}

	var output strings.Builder
	zero := false
	groupNonzero := false
	for index, character := range []byte(integer) {
		position := len(integer) - index - 1
		digit := character - '0'
		if digit == 0 {
			zero = output.Len() != 0
		} else {
			if zero {
				output.WriteString("零")
			}
			zero = false
			groupNonzero = true
			output.WriteString(chineseFinancialDigits[digit] + financialDigitPlaces[position%4])
		}
		if position%4 == 0 {
			if groupNonzero {
				output.WriteString(financialGroups[position/4])
			}
			groupNonzero = false
		}
	}
	if integer != "" {
		output.WriteString("元")
	}
	if jiao != 0 {
		output.WriteString(chineseFinancialDigits[jiao] + "角")
	} else if integer != "" && fen != 0 {
		output.WriteString("零")
	}
	if fen != 0 {
		output.WriteString(chineseFinancialDigits[fen] + "分")
	} else {
		output.WriteString("整")
	}
	return output.String(), true
}
