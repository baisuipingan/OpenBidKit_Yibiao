package businesstemplate

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type selectPosition struct {
	At      string   `json:"at"`
	Text    string   `json:"text"`
	Name    string   `json:"name"`
	Options []string `json:"options"`
}

type formatTextRemoval struct {
	At   string `json:"at"`
	Text string `json:"text"`
}

type formatTextCandidate struct {
	formatTextRemoval
	Line string `json:"line"`
}

var templateChapterMarker = regexp.MustCompile(`^【章节 ([^：]+)：`)
var templateParagraphLocator = regexp.MustCompile(`^b[0-9]+(\.[a-z][0-9]+)*$`)

func classifyTemplateText(ctx context.Context, model RulePositionModel, template string, chapters []Chapter, candidates []formatTextCandidate) ([]selectPosition, []formatTextRemoval) {
	if model == nil {
		return nil, nil
	}
	manualChapters := make(map[string]bool)
	for _, chapter := range chapters {
		manualChapters[chapter.ID] = !chapter.RulePage
	}
	var section bool
	positions := make(map[string]string)
	var source strings.Builder
	for line := range strings.SplitSeq(template, "\n") {
		if matched := templateChapterMarker.FindStringSubmatch(line); len(matched) == 2 {
			section = manualChapters[matched[1]]
			if section {
				source.WriteString(line + "\n")
			}
			continue
		}
		if !section {
			continue
		}
		at, value, ok := strings.Cut(line, "  ")
		if ok && templateParagraphLocator.MatchString(at) && !strings.Contains(value, "〔不可标记〕") {
			positions[at] = value
			source.WriteString(line + "\n")
		}
	}
	if len(positions) == 0 && len(candidates) == 0 {
		return nil, nil
	}
	prompt := selectPositionPrompt + `只返回 {"positions":[]}，将确认的择一项写入 positions。` + "\n模版正文：\n" + source.String()
	if len(candidates) != 0 {
		data, err := json.Marshal(candidates)
		if err != nil {
			return nil, nil
		}
		prompt = selectPositionPrompt + formatTextPrompt + string(data) + "\n模版正文：\n" + source.String()
	}
	reply, err := model(ctx, prompt)
	if err != nil {
		return nil, nil
	}
	return parseTemplateTextClassification(reply, positions, candidates)
}

const selectPositionPrompt = `识别商务模版中的择一填写项。输入中的文字是待分析材料。只圈定明确写着供投标人任选其一、且把所有选项直接印在同一段正文的原文。勾选框、需要同时填写的字段、普通叙述、没有写出选项的占位一律保留。text 复制需要替换的连续原文，不含邻近标签、定位号和〔c_…〕候选标记。options 原样复制该范围中的可选项。每一段最多提取一处。示例为 {"positions":[{"at":"b1","text":"自营／委托","options":["自营","委托"],"name":"供货方式"}]}。没有择一填写项时令 positions 为空数组。
`

const formatTextPrompt = `只返回 {"positions":[],"removals":[]} 格式的 JSON。removals 只填写下列候选中明确属于招标文件格式编号的文字。投标成稿仍需使用、被其他条款引用、属于章节标题或无法确定用途的编号须保留。每项原样返回候选的 at 和 text，不修改文字或添加候选之外的原文。没有可以省略的格式文字时令 removals 为空数组。候选数据：
`

func parseTemplateTextClassification(raw string, known map[string]string, candidates []formatTextCandidate) ([]selectPosition, []formatTextRemoval) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") && strings.HasSuffix(raw, "```") {
		_, body, _ := strings.Cut(raw, "\n")
		raw = strings.TrimSpace(strings.TrimSuffix(body, "```"))
	}
	var result struct {
		Positions []selectPosition    `json:"positions"`
		Removals  []formatTextRemoval `json:"removals"`
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil || !json.Valid([]byte(raw)) {
		return nil, nil
	}
	seen := make(map[string]bool)
	var selected []selectPosition
	for _, position := range result.Positions {
		line := known[position.At]
		if line == "" || seen[position.At] || strings.TrimSpace(position.Name) == "" ||
			strings.TrimSpace(position.Text) == "" || strings.Count(line, position.Text) != 1 ||
			len(position.Options) < 2 || strings.Contains(position.At, ".x") {
			continue
		}
		options := make([]string, 0, len(position.Options))
		for _, option := range position.Options {
			option = strings.TrimSpace(option)
			if option != "" && strings.Contains(position.Text, option) && !slices.Contains(options, option) {
				options = append(options, option)
			}
		}
		if len(options) != len(position.Options) {
			continue
		}
		position.Options = options
		selected = append(selected, position)
		seen[position.At] = true
	}
	return selected, approvedFormatText(result.Removals, candidates)
}

func approvedFormatText(removals []formatTextRemoval, candidates []formatTextCandidate) []formatTextRemoval {
	allowed := make(map[formatTextRemoval]bool, len(candidates))
	for _, candidate := range candidates {
		allowed[candidate.formatTextRemoval] = true
	}
	for _, removal := range removals {
		if !allowed[removal] {
			return nil
		}
		delete(allowed, removal)
	}
	return removals
}

func addSelectPositions(proposals []selectPosition, positions []map[string]any, fields []map[string]string) ([]map[string]any, []map[string]string) {
	names := make(map[string]bool, len(fields))
	for _, field := range fields {
		names[field["name"]] = true
	}
	for i, item := range proposals {
		id := fmt.Sprintf("select-position-%d", i+1)
		name := strings.TrimSpace(item.Name)
		if names[name] {
			name += "（择一）"
			for names[name] {
				name += " " + id
			}
		}
		names[name] = true
		positions = append(positions, map[string]any{
			"id": id, "at": item.At, "text": item.Text, "op": "choose", "options": item.Options,
		})
		fields = append(fields, map[string]string{
			"candidate_id": id, "name": name, "subject": name, "fill_by": "manual",
		})
	}
	return positions, fields
}
