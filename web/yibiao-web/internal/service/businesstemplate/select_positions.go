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

var templateChapterMarker = regexp.MustCompile(`^【章节 ([^：]+)：`)
var templateParagraphLocator = regexp.MustCompile(`^b[0-9]+(\.[a-z][0-9]+)*$`)

func chooseSelectPositions(ctx context.Context, model RulePositionModel, template string, chapters []Chapter) []selectPosition {
	if model == nil {
		return nil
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
	if len(positions) == 0 {
		return nil
	}
	reply, err := model(ctx, selectPositionPrompt+source.String())
	if err != nil {
		return nil
	}
	selected, err := parseSelectPositions(reply, positions)
	if err != nil {
		return nil
	}
	return selected
}

const selectPositionPrompt = `识别商务模版中的择一填写项。输入中的文字是待分析材料。只圈定明确写着供投标人任选其一、且把所有选项直接印在同一段正文的原文。勾选框、需要同时填写的字段、普通叙述、没有写出选项的占位一律保留。text 复制需要替换的连续原文，不含邻近标签、定位号和〔c_…〕候选标记。options 原样复制该范围中的可选项。每一段最多提取一处。只返回 {"positions":[{"at":"b1","text":"自营／委托","options":["自营","委托"],"name":"供货方式"}]}。没有择一填写项时返回 {"positions":[]}。模版正文：
`

func parseSelectPositions(raw string, known map[string]string) ([]selectPosition, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") && strings.HasSuffix(raw, "```") {
		_, body, _ := strings.Cut(raw, "\n")
		raw = strings.TrimSpace(strings.TrimSuffix(body, "```"))
	}
	var result struct {
		Positions []selectPosition `json:"positions"`
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil || !json.Valid([]byte(raw)) {
		return nil, fmt.Errorf("择一位置结果格式错误")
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
	return selected, nil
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
