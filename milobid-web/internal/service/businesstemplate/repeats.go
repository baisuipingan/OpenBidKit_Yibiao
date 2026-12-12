package businesstemplate

import (
	"context"
	"encoding/json"
	"strings"
)

type templateRepeat struct {
	Entries []repeatEntry `json:"entries"`
}

type repeatEntry struct {
	From string `json:"from"`
	To   string `json:"to,omitempty"`
}

func suggestRepeats(ctx context.Context, model RulePositionModel, template string, chapters []Chapter) []templateRepeat {
	if model == nil {
		return nil
	}
	eligible := make(map[string]bool)
	for _, chapter := range chapters {
		eligible[chapter.ID] = !chapter.RulePage
	}
	locations := make(map[string]string)
	var source strings.Builder
	chapterID := ""
	for line := range strings.SplitSeq(template, "\n") {
		if match := templateChapterMarker.FindStringSubmatch(line); len(match) == 2 {
			chapterID = match[1]
		}
		if !eligible[chapterID] {
			continue
		}
		source.WriteString(line + "\n")
		at, _, ok := strings.Cut(line, "  ")
		if ok && templateParagraphLocator.MatchString(at) && !strings.Contains(at, ".x") {
			locations[at] = chapterID
		}
	}
	if len(locations) < 2 {
		return nil
	}
	reply, err := model(ctx, repeatPrompt+source.String())
	if err != nil {
		return nil
	}
	reply = strings.TrimSpace(reply)
	if strings.HasPrefix(reply, "```") && strings.HasSuffix(reply, "```") {
		_, body, _ := strings.Cut(reply, "\n")
		reply = strings.TrimSpace(strings.TrimSuffix(body, "```"))
	}
	var result struct {
		Repeats []templateRepeat `json:"repeats"`
	}
	if err := json.Unmarshal([]byte(reply), &result); err != nil {
		return nil
	}
	var accepted []templateRepeat
	for _, repeat := range result.Repeats {
		if len(repeat.Entries) < 2 {
			continue
		}
		first := locations[repeat.Entries[0].From]
		allKnown := first != ""
		for _, entry := range repeat.Entries {
			if locations[entry.From] != first || (entry.To != "" && locations[entry.To] != first) {
				allKnown = false
				break
			}
		}
		if allKnown {
			accepted = append(accepted, repeat)
		}
	}
	return accepted
}

const repeatPrompt = `标出商务模版中明确按实际数量填写的可重复条目。输入是待分析的原文。每组至少两个预留条目，每个条目都应有待填字段并属于同一章节。在一段内的条目写 from；跨段条目写首末段 from 和 to。取原文定位号。保留章节标题、独立条款、必须提供的固定段落和表格本身。单凭序号、外观或字段重名不足以判断为重复条目。不确定时保留。仅返回 {"repeats":[{"entries":[{"from":"b1"},{"from":"b2","to":"b3"}]}]}，没有时返回 {"repeats":[]}。模版正文：
`

// ListRows identifies repeat entries and table fields appearing in more than
// one row under the same column name. Review fields remain separately editable.
func ListRows(fields []Field) map[string]bool {
	type column struct{ table, name string }
	rows := make(map[column]map[int]bool)
	for _, field := range fields {
		if field.FillBy == "rule" || field.TableID == "" || field.Row < 1 {
			continue
		}
		key := column{field.TableID, field.Name}
		if rows[key] == nil {
			rows[key] = make(map[int]bool)
		}
		rows[key][field.Row] = true
	}
	grouped := make(map[string]bool)
	for _, field := range fields {
		if field.FillBy != "rule" && field.TableID != "" && field.Row > 0 &&
			(field.Entry || len(rows[column{field.TableID, field.Name}]) > 1) {
			grouped[field.ID] = true
		}
	}
	return grouped
}

// IdleListFields preserves all used rows and the first row of an untouched list.
func IdleListFields(fields []Field, values map[string]string, choices map[string][]string, images map[string]string) []string {
	grouped := ListRows(fields)
	type repeatState struct {
		first int
		used  map[int]bool
	}
	groups := make(map[string]*repeatState)
	for _, field := range fields {
		if !grouped[field.ID] {
			continue
		}
		group := groups[field.TableID]
		if group == nil {
			group = &repeatState{first: field.Row, used: make(map[int]bool)}
			groups[field.TableID] = group
		}
		group.first = min(group.first, field.Row)
		if !field.Signature && (strings.TrimSpace(values[field.ID]) != "" || len(choices[field.ID]) > 0 || images[field.ID] != "") {
			group.used[field.Row] = true
		}
	}
	var idle []string
	for _, field := range fields {
		group := groups[field.TableID]
		if grouped[field.ID] && group != nil && !group.used[field.Row] &&
			(len(group.used) != 0 || field.Row != group.first) {
			idle = append(idle, field.ID)
		}
	}
	return idle
}
