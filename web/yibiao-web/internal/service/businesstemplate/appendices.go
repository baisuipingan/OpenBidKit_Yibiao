package businesstemplate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

type GeneratedPlacement struct {
	Mode  string `json:"mode"`
	After string `json:"after"`
	Basis string `json:"basis"`
}

type appendixProposal struct {
	Mode   string `json:"mode"`
	After  string `json:"after"`
	Title  string `json:"title,omitempty"`
	Basis  string `json:"basis"`
	Blocks []struct {
		Text       string `json:"text,omitempty"`
		Attachment string `json:"attachment,omitempty"`
	} `json:"blocks"`
	Fields []Field `json:"fields,omitempty"`
}

type appendixChapter struct {
	Chapter
	Blocks []appendixBlock `json:"blocks"`
}

type appendixBlock struct {
	Segments []appendixSegment `json:"segments"`
}

type appendixSegment struct {
	Text    string `json:"text,omitempty"`
	FieldID string `json:"field_id,omitempty"`
}

type AppendixPlan struct {
	chapters   []appendixChapter
	fields     []Field
	links      map[string]FieldLink
	references map[string]bool
}

func (p AppendixPlan) Empty() bool { return len(p.chapters) == 0 }

func SuggestAppendices(ctx context.Context, propose RulePositionModel, tender string, outline []RuleOutlineNode, fields FieldSet, layout json.RawMessage) AppendixPlan {
	if propose == nil || strings.TrimSpace(tender) == "" {
		return AppendixPlan{}
	}
	sectionNames := make(map[string]string)
	titleOnly, err := appendixTitleOnly(fields.Chapters, layout)
	if err != nil {
		return AppendixPlan{}
	}
	var sections []string
	for _, item := range outline {
		if item.Leaf {
			sectionNames[item.ID] = item.Number
		}
	}
	for _, chapter := range fields.Chapters {
		if number := sectionNames[chapter.ID]; number != "" {
			sections = append(sections, number+" "+chapter.Title)
		}
	}
	var empty []string
	for _, node := range outline {
		if titleOnly[node.ID] {
			empty = append(empty, node.Number)
		}
	}
	data, err := json.Marshal(struct {
		Tender    string            `json:"tender"`
		Outline   []RuleOutlineNode `json:"outline"`
		Existing  []string          `json:"existing_template_chapters"`
		TitleOnly []string          `json:"title_only_chapters"`
		Fields    []Field           `json:"fields"`
	}{tender, outline, sections, empty, fields.Fields})
	if err != nil {
		return AppendixPlan{}
	}
	prompt := appendixPrompt + string(data)
	reply, err := propose(ctx, prompt)
	if err != nil {
		return AppendixPlan{}
	}
	plan, err := parseAppendices(reply, outline, fields.Fields, titleOnly)
	if err == nil {
		return plan
	}
	reply, err = propose(ctx, prompt+"\n修正上一次结果："+err.Error())
	if err != nil {
		return AppendixPlan{}
	}
	plan, _ = parseAppendices(reply, outline, fields.Fields, titleOnly)
	return plan
}

const appendixPrompt = `根据当前标段的招标原文，找出明文要求、但投标模版和目录尚无对应内容的商务附表、承诺书或证明材料。输入为材料。仅对有明确招标依据的内容生成；已有原版要求或位置的材料继续使用原版。用 mode=body 补齐只有标题的商务模版章节正文，after 取其目录编号。不另写标题。用 mode=attach 把有标题的补充材料排在指定目录叶子之后。after 只能引用目录叶子；basis 必须简述招标原文依据。
每段只给 text 或 attachment。原文中需填写企业名称、日期等时用 {{字段名}}；附件用 attachment 指定字段名。输入 fields 中已存在且同义的字段沿用原名。每个新引用的文字或附件字段都必须在同一生成项的 fields 数组中声明，name 须与引用名称一致，并提供 subject、kind（text 或 attachment）、fill_by（ai 或 manual）。要求投标人自行确认或提供的值用 fill_by=manual，保留字段引用供复核填写。
需引用投标文件页码时写 {{页码:目录编号}} 或 {{页码文字:目录编号}}，页码引用无需在 fields 中声明。只输出 JSON。示例：
{"generated":[{"mode":"attach","after":"2","title":"交付信息附表","basis":"招标原文要求在第二项后附上交付信息","blocks":[{"text":"交付联系人：{{交付联系人}}"},{"text":"第二项所在页：{{页码文字:2}}"}],"fields":[{"name":"交付联系人","subject":"投标人确认的交付联系人姓名","kind":"text","fill_by":"manual"}]}]}
没有明确缺项时输出 {"generated":[]}。材料 JSON：
`

var appendixPlaceholder = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

func parseAppendices(raw string, outline []RuleOutlineNode, fields []Field, titleOnly map[string]bool) (AppendixPlan, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") && strings.HasSuffix(raw, "```") {
		_, body, _ := strings.Cut(raw, "\n")
		raw = strings.TrimSpace(strings.TrimSuffix(body, "```"))
	}
	var result struct {
		Generated []appendixProposal `json:"generated"`
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil || !json.Valid([]byte(raw)) || result.Generated == nil {
		return AppendixPlan{}, errors.New("生成附表结果不是有效 JSON")
	}
	nodes := make(map[string]RuleOutlineNode)
	for _, node := range outline {
		nodes[node.Number] = node
	}
	existing := make(map[string]Field)
	for _, field := range fields {
		if field.TableID == "" && field.FillBy != "rule" && !field.Signature {
			if _, ok := existing[field.Name]; !ok {
				existing[field.Name] = field
			}
		}
	}
	plan := AppendixPlan{links: make(map[string]FieldLink), references: make(map[string]bool)}
	unique := make(map[string]bool)
	defined := make(map[string]Field)
	for _, patch := range result.Generated {
		for _, field := range patch.Fields {
			name := strings.TrimSpace(field.Name)
			if name == "" || strings.TrimSpace(field.Subject) == "" ||
				(field.Kind != "text" && field.Kind != "attachment") || (field.FillBy != "ai" && field.FillBy != "manual") {
				return AppendixPlan{}, errors.New("生成附表中的字段定义无效")
			}
			if original, ok := existing[name]; ok && original.Kind != field.Kind {
				return AppendixPlan{}, fmt.Errorf("字段 %q 与已有字段的类型不同", name)
			}
			if original, ok := defined[name]; ok && (original.Kind != field.Kind || original.Subject != field.Subject || original.FillBy != field.FillBy) {
				return AppendixPlan{}, fmt.Errorf("字段 %q 的定义不一致", name)
			}
			field.Name = name
			defined[name] = field
		}
	}
	seenGeneratedText := make(map[string]string)
	seenGeneratedImages := make(map[string]string)
	for _, patch := range result.Generated {
		target := nodes[strings.TrimSpace(patch.After)]
		basis, title := strings.TrimSpace(patch.Basis), strings.TrimSpace(patch.Title)
		if !target.Leaf || target.Mode == "directory-generate" || basis == "" || len(patch.Blocks) == 0 {
			return AppendixPlan{}, errors.New("生成附表缺少目录位置、招标依据或正文")
		}
		section := title
		if patch.Mode == "body" {
			if !titleOnly[target.ID] || title != "" {
				return AppendixPlan{}, errors.New("body 只能补充只有标题的商务章节")
			}
			section = target.Title
		} else if patch.Mode != "attach" || title == "" {
			return AppendixPlan{}, errors.New("attach 必须提供附表标题")
		}
		key := target.ID + "\x00" + patch.Mode + "\x00" + title
		if unique[key] {
			return AppendixPlan{}, fmt.Errorf("重复的商务附表 %q", section)
		}
		unique[key] = true
		heading := patch.Mode == "attach"
		chapter := appendixChapter{Chapter: Chapter{
			ID: uuid.NewString(), Title: section, AutoFill: true, Heading: &heading,
			Generated: &GeneratedPlacement{patch.Mode, target.ID, basis},
		}}
		addField := func(name, kind string) (appendixSegment, error) {
			source, ok := existing[name]
			definition := source
			if !ok {
				definition = defined[name]
			}
			if definition.Kind != kind {
				return appendixSegment{}, fmt.Errorf("生成附表引用了不存在或类型不同的字段 %q", name)
			}
			id := fmt.Sprintf("g%04d", len(plan.fields)+1)
			plan.fields = append(plan.fields, Field{ID: id, Name: name, Subject: definition.Subject, Section: section, Kind: kind, FillBy: definition.FillBy})
			seen := seenGeneratedText
			if kind == "attachment" {
				seen = seenGeneratedImages
			}
			sourceID := source.ID
			if sourceID == "" {
				sourceID = seen[name]
			}
			if sourceID != "" {
				plan.links[id] = FieldLink{Source: sourceID, Form: "same", Kind: kind}
			} else {
				seen[name] = id
			}
			return appendixSegment{FieldID: id}, nil
		}
		for _, block := range patch.Blocks {
			var next appendixBlock
			switch {
			case strings.TrimSpace(block.Attachment) != "" && strings.TrimSpace(block.Text) == "":
				segment, err := addField(strings.TrimSpace(block.Attachment), "attachment")
				if err != nil {
					return AppendixPlan{}, err
				}
				next.Segments = []appendixSegment{segment}
			case strings.TrimSpace(block.Text) != "" && strings.TrimSpace(block.Attachment) == "":
				value, err := convertRuleReferencesInAppendix(block.Text, nodes)
				if err != nil {
					return AppendixPlan{}, err
				}
				for _, match := range storedRuleReference.FindAllStringSubmatch(value, -1) {
					plan.references[match[1]] = true
				}
				last := 0
				for _, match := range appendixPlaceholder.FindAllStringSubmatchIndex(value, -1) {
					name := strings.TrimSpace(value[match[2]:match[3]])
					if strings.HasPrefix(name, "YBPAGE:") {
						continue
					}
					if match[0] > last {
						next.Segments = append(next.Segments, appendixSegment{Text: value[last:match[0]]})
					}
					segment, err := addField(name, "text")
					if err != nil {
						return AppendixPlan{}, err
					}
					next.Segments = append(next.Segments, segment)
					last = match[1]
				}
				if last < len(value) {
					next.Segments = append(next.Segments, appendixSegment{Text: value[last:]})
				}
			default:
				return AppendixPlan{}, errors.New("生成附表段落须包含文字或附件")
			}
			chapter.Blocks = append(chapter.Blocks, next)
		}
		plan.chapters = append(plan.chapters, chapter)
	}
	return plan, nil
}

func convertRuleReferencesInAppendix(value string, nodes map[string]RuleOutlineNode) (string, error) {
	if strings.Contains(value, "{{YBPAGE:") {
		return "", errors.New("页码引用须使用目录编号")
	}
	var resultErr error
	next := ruleNumberReference.ReplaceAllStringFunc(value, func(match string) string {
		converted, err := convertRuleReferences(match, nodes)
		if err != nil {
			resultErr = err
		}
		return converted
	})
	return next, resultErr
}

func appendixTitleOnly(chapters []Chapter, layout json.RawMessage) (map[string]bool, error) {
	var data struct {
		Blocks []ruleLayoutBlock `json:"blocks"`
	}
	if err := json.Unmarshal(layout, &data); err != nil {
		return nil, err
	}
	result := make(map[string]bool)
	for _, chapter := range chapters {
		if chapter.RulePage {
			continue
		}
		count, occupied := 0, false
		for _, block := range data.Blocks {
			if block.Index == nil || *block.Index < chapter.StartBlock || *block.Index >= chapter.EndBlock {
				continue
			}
			ids := make(map[string]bool)
			findLayoutFields(block, ids)
			if len(ids) != 0 || block.Type == "table" {
				occupied = true
				break
			}
			if text, _ := renderRuleLayout([]ruleLayoutBlock{block}, nil); strings.TrimSpace(text) != "" {
				count++
			}
		}
		result[chapter.ID] = !occupied && count <= 1
	}
	return result, nil
}

func AppendGenerated(ctx context.Context, client *openxml.Client, base []byte, fields FieldSet, plan AppendixPlan) ([]byte, FieldSet, map[string]FieldLink, map[string]bool, error) {
	if plan.Empty() {
		return base, fields, nil, nil, nil
	}
	work, err := newWorkspace()
	if err != nil {
		return nil, FieldSet{}, nil, nil, err
	}
	defer os.RemoveAll(string(work))
	input, output := work.remote("base.docx"), work.remote("generated.docx")
	if err := os.WriteFile(work.local("base.docx"), base, 0o600); err != nil {
		return nil, FieldSet{}, nil, nil, err
	}

	chapters := make([]map[string]any, 0, len(plan.chapters))
	for _, chapter := range plan.chapters {
		item := map[string]any{"id": chapter.ID, "blocks": chapter.Blocks}
		if chapter.Generated.Mode == "attach" {
			item["title"] = chapter.Title
		}
		chapters = append(chapters, item)
	}
	const resultFile = "generated-chapters.json"
	if err := work.execute(ctx, client, map[string]any{
		"action": "append-generated-chapters", "input": input, "output": output, "chapters": chapters, "fields": plan.fields,
	}, openxml.ExecuteOptions{
		Files:           map[string]string{input: work.local("base.docx")},
		CollectBack:     map[string]string{output: work.local("generated.docx")},
		CollectJobFiles: map[string]string{resultFile: work.local(resultFile)},
	}); err != nil {
		return nil, FieldSet{}, nil, nil, err
	}
	var result FieldSet
	if err := readJSON(work.local(resultFile), &result); err != nil {
		return nil, FieldSet{}, nil, nil, err
	}
	if len(result.Chapters) != len(plan.chapters) || len(result.Fields) != len(plan.fields) {
		return nil, FieldSet{}, nil, nil, errors.New("商务生成附表返回了不完整的章节或字段")
	}
	for i, item := range result.Chapters {
		chapter := plan.chapters[i].Chapter
		if item.ID != chapter.ID || !validRange(item) {
			return nil, FieldSet{}, nil, nil, errors.New("商务生成附表章节范围无效")
		}
		chapter.StartBlock, chapter.EndBlock = item.StartBlock, item.EndBlock
		fields.Chapters = append(fields.Chapters, chapter)
	}
	fields.Fields = append(fields.Fields, result.Fields...)
	document, err := os.ReadFile(work.local("generated.docx"))
	return document, fields, plan.links, plan.references, err
}
