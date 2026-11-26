// Package businesstemplate converts business template chapters with OpenXmlHelper.
package businesstemplate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

// Chapter identifies a stable outline node. The block interval is zero-based
// and half-open, measured in the DOCX alongside which the chapter was saved.
type Chapter struct {
	ID          string              `json:"id"`
	Title       string              `json:"title"`
	SourceTitle string              `json:"sourceTitle,omitempty"`
	SourceRange *SourceRange        `json:"source_range,omitempty"`
	StartBlock  int                 `json:"start_block"`
	EndBlock    int                 `json:"end_block"`
	AutoFill    bool                `json:"auto_fill"`
	RulePage    bool                `json:"rule_page,omitempty"`
	Heading     *bool               `json:"heading,omitempty"`
	Generated   *GeneratedPlacement `json:"generated,omitempty"`
}

// FieldSet is the metadata for the immutable DOCX prepared by ApplyTemplateFields.
type FieldSet struct {
	Version  int       `json:"version"`
	Chapters []Chapter `json:"chapters"`
	Fields   []Field   `json:"fields"`
}

type Field struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Subject     string   `json:"subject"`
	Kind        string   `json:"kind"`
	Options     []string `json:"options,omitempty"`
	FillBy      string   `json:"fill_by"`
	TableID     string   `json:"table_id,omitempty"`
	Row         int      `json:"row,omitempty"`
	Entry       bool     `json:"entry,omitempty"`
	Instruction string   `json:"instruction,omitempty"`
	Signature   bool     `json:"signature,omitempty"`
	Context     string   `json:"context,omitempty"`
	Section     string   `json:"section,omitempty"`
}

const fieldsVersion = 2

type chapterRanges struct {
	Version  int       `json:"version"`
	Chapters []Chapter `json:"chapters"`
}

// Extract creates a template from one original DOCX. A chapter with no explicit
// block range is resolved by its original styled Word heading.
func Extract(ctx context.Context, client *openxml.Client, sourcePath string, chapters []Chapter) ([]byte, []Chapter, error) {
	return ExtractSources(ctx, client, []WordSource{{Path: sourcePath}}, chapters)
}

type WordSource struct {
	SourceID          string
	FileName          string
	ContentHash       string
	Path              string
	ExcludedBlocks    []int
	ExcludedTableRows map[int][]int
}

// ExtractSources finds each chapter in any eligible original Word document.
func ExtractSources(ctx context.Context, client *openxml.Client, sourcePaths []WordSource, chapters []Chapter) ([]byte, []Chapter, error) {
	if len(sourcePaths) == 0 || sourcePaths[0].Path == "" || len(chapters) == 0 {
		return nil, nil, errors.New("缺少商务模版招标原件或待提取章节")
	}
	workspace, err := newWorkspace()
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(string(workspace))

	sources := make([]string, 0, len(sourcePaths))
	files := make(map[string]string, len(sourcePaths))
	excluded := make(map[string][]int)
	excludedRows := make(map[string]map[int][]int)
	sourceIndices := make(map[string]int, len(sourcePaths))
	for i, source := range sourcePaths {
		if source.Path == "" {
			return nil, nil, errors.New("缺少商务模版招标原件")
		}
		if source.SourceID != "" {
			if _, exists := sourceIndices[source.SourceID]; exists {
				return nil, nil, fmt.Errorf("招标 Word 原件编号重复：%s", source.SourceID)
			}
			sourceIndices[source.SourceID] = i
		}
		name := workspace.remote(fmt.Sprintf("source-%d.docx", i+1))
		sources = append(sources, name)
		files[name] = source.Path
		if len(source.ExcludedBlocks) > 0 {
			excluded[name] = source.ExcludedBlocks
		}
		if len(source.ExcludedTableRows) > 0 {
			excludedRows[name] = source.ExcludedTableRows
		}
	}
	specs := make([]map[string]any, 0, len(chapters))
	seen := make(map[string]bool, len(chapters))
	for _, chapter := range chapters {
		if chapter.ID == "" || strings.TrimSpace(chapter.Title) == "" || seen[chapter.ID] {
			return nil, nil, errors.New("商务模版章节缺少标题或有效目录编号")
		}
		seen[chapter.ID] = true
		spec := map[string]any{
			"id": chapter.ID, "title": chapter.Title,
			"auto_fill": chapter.AutoFill, "rule_page": chapter.RulePage,
		}
		switch {
		case chapter.SourceRange != nil:
			anchor := chapter.SourceRange
			index, ok := sourceIndices[anchor.SourceID]
			if !ok || anchor.ContentHash == "" || sourcePaths[index].ContentHash != anchor.ContentHash {
				return nil, nil, fmt.Errorf("商务模版章节 %s 的原件已变更，请重新生成目录", chapter.Title)
			}
			if anchor.StartBlock < 0 || anchor.EndBlock <= anchor.StartBlock {
				return nil, nil, fmt.Errorf("商务模版章节 %s 的原文块范围无效", chapter.Title)
			}
			if slices.Contains(sourcePaths[index].ExcludedBlocks, anchor.StartBlock) {
				return nil, nil, fmt.Errorf("商务模版章节 %s 的原文位置不在所选标段", chapter.Title)
			}
			spec["source"] = sources[index]
			spec["startBlock"] = anchor.StartBlock
			spec["endBlock"] = anchor.EndBlock
		case chapter.StartBlock != 0 || chapter.EndBlock != 0:
			if len(sources) != 1 || !validRange(chapter) {
				return nil, nil, fmt.Errorf("商务模版章节 %s 的原文块范围无效", chapter.Title)
			}
			if slices.Contains(sourcePaths[0].ExcludedBlocks, chapter.StartBlock) {
				return nil, nil, fmt.Errorf("商务模版章节 %s 的原文位置不在所选标段", chapter.Title)
			}
			spec["source"] = sources[0]
			spec["startBlock"] = chapter.StartBlock
			spec["endBlock"] = chapter.EndBlock
		default:
			sourceTitle := strings.TrimSpace(chapter.SourceTitle)
			if sourceTitle == "" {
				sourceTitle = chapter.Title
			}
			spec["sourceTitle"] = sourceTitle
		}
		specs = append(specs, spec)
	}

	output := workspace.remote("template.docx")
	rangesPath := workspace.local("template.chapters.json")
	docxPath := workspace.local("template.docx")
	err = workspace.execute(ctx, client, map[string]any{
		"action": "extract-chapters", "sources": sources, "chapters": specs, "output": output,
		"excludedBlocks": excluded, "excludedTableRows": excludedRows,
	}, openxml.ExecuteOptions{
		Files: files,
		CollectBack: map[string]string{
			output: docxPath,
			workspace.remote("template.chapters.json"): rangesPath,
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("抽取商务模版章节失败: %w", err)
	}
	var ranges chapterRanges
	if err := readJSON(rangesPath, &ranges); err != nil {
		return nil, nil, fmt.Errorf("读取商务模版章节失败: %w", err)
	}
	if ranges.Version != 1 || !sameChapters(chapters, ranges.Chapters) {
		return nil, nil, errors.New("抽取的商务模版章节范围与目录不符")
	}
	docx, err := os.ReadFile(docxPath)
	if err != nil {
		return nil, nil, fmt.Errorf("读取抽取的商务模版失败: %w", err)
	}
	return docx, ranges.Chapters, nil
}

// Prepare turns detected text candidates into manual fields. Specialized field
// candidates stay in the document as originally authored.
func Prepare(ctx context.Context, client *openxml.Client, template []byte, chapters []Chapter) ([]byte, FieldSet, error) {
	return PrepareWithRulePositions(ctx, client, template, chapters, nil)
}

func PrepareWithRulePositions(ctx context.Context, client *openxml.Client, template []byte, chapters []Chapter, propose RulePositionModel) ([]byte, FieldSet, error) {
	if len(template) == 0 || len(chapters) == 0 || !sameChapters(chapters, chapters) {
		return nil, FieldSet{}, errors.New("缺少商务模版原件或有效章节范围")
	}
	workspace, err := newWorkspace()
	if err != nil {
		return nil, FieldSet{}, err
	}
	defer os.RemoveAll(string(workspace))

	ranges, err := json.Marshal(chapterRanges{Version: 1, Chapters: chapters})
	if err != nil {
		return nil, FieldSet{}, err
	}
	inputPath := workspace.local("template.docx")
	rangesPath := workspace.local("template.chapters.json")
	if err := os.WriteFile(inputPath, template, 0o600); err != nil {
		return nil, FieldSet{}, err
	}
	if err := os.WriteFile(rangesPath, ranges, 0o600); err != nil {
		return nil, FieldSet{}, err
	}
	input := workspace.remote("template.docx")
	files := map[string]string{
		input: inputPath,
		workspace.remote("template.chapters.json"): rangesPath,
	}
	const scanOutput = "template-field-candidates.json"
	const templateText = "template-text.txt"
	candidatesPath := workspace.local(scanOutput)
	collect := map[string]string{scanOutput: candidatesPath}
	scanRequest := map[string]any{"action": "scan-template-fields", "input": input}
	ruleChapters := make(map[string]bool)
	for _, chapter := range chapters {
		if chapter.RulePage {
			ruleChapters[chapter.ID] = true
		}
	}
	if propose != nil {
		scanRequest["format_text_candidates"] = true
		if len(ruleChapters) > 0 {
			scanRequest["rule_table_positions"] = true
		}
		collect[templateText] = workspace.local(templateText)
	}
	if err := workspace.execute(ctx, client, scanRequest, openxml.ExecuteOptions{
		Files: files, CollectJobFiles: collect,
	}); err != nil {
		return nil, FieldSet{}, fmt.Errorf("扫描商务模版字段失败: %w", err)
	}
	var scan struct {
		Version    int         `json:"version"`
		Candidates []candidate `json:"candidates"`
		Contexts   []struct {
			ID           string `json:"context_id"`
			ColumnHeader string `json:"column_header"`
		} `json:"contexts"`
		Positions  []ruleTablePosition   `json:"rule_table_positions"`
		FormatText []formatTextCandidate `json:"format_text_candidates"`
	}
	if err := readJSON(candidatesPath, &scan); err != nil {
		return nil, FieldSet{}, fmt.Errorf("读取商务模版字段候选失败: %w", err)
	}
	if scan.Version != 1 {
		return nil, FieldSet{}, errors.New("商务模版字段候选格式无效")
	}
	var templateSource string
	if propose != nil {
		source, err := os.ReadFile(workspace.local(templateText))
		if err != nil {
			return nil, FieldSet{}, err
		}
		templateSource = string(source)
	}
	var choices []ruleTablePositionChoice
	if len(scan.Positions) > 0 {
		choices, err = chooseRuleTablePositions(ctx, propose, scan.Positions, scan.Candidates, templateSource)
		if err != nil {
			return nil, FieldSet{}, fmt.Errorf("识别规则表编制位置失败: %w", err)
		}
	}

	headerByContext := make(map[string]string, len(scan.Contexts))
	for _, context := range scan.Contexts {
		headerByContext[context.ID] = strings.TrimSpace(context.ColumnHeader)
	}
	for index, candidate := range scan.Candidates {
		if candidate.Kind == "empty-table-cell" && !ruleChapters[candidate.ChapterID] {
			if header := headerByContext[candidate.ContextID]; header != "" {
				scan.Candidates[index].Name = header
			}
		}
	}
	fields, ignored := classifyCandidatesForChapters(scan.Candidates, ruleChapters)
	positions, fields, ignored := applyRuleTablePositions(choices, scan.Positions, fields, ignored)
	alternatives, removals := classifyTemplateText(ctx, propose, templateSource, chapters, scan.FormatText)
	repeats := suggestRepeats(ctx, propose, templateSource, chapters)
	selectedPositions, selectedFields := addSelectPositions(alternatives, slices.Clone(positions), slices.Clone(fields))

	output := workspace.remote("base.docx")
	fieldsOutput := workspace.remote("fields.json")
	docxPath := workspace.local("base.docx")
	fieldsPath := workspace.local("fields.json")
	request := map[string]any{
		"action": "apply-template-fields", "input": input, "output": output,
		"fields_output": fieldsOutput, "fields": selectedFields, "ignored_candidate_ids": ignored, "positions": selectedPositions, "repeats": repeats,
	}
	if len(removals) > 0 {
		request["removals"] = removals
	}
	options := openxml.ExecuteOptions{
		Files: files, CollectBack: map[string]string{output: docxPath, fieldsOutput: fieldsPath},
	}
	err = workspace.execute(ctx, client, request, options)
	if err != nil && len(removals) > 0 && ctx.Err() == nil {
		delete(request, "removals")
		err = workspace.execute(ctx, client, request, options)
	}
	if err != nil && len(repeats) > 0 && ctx.Err() == nil {
		delete(request, "repeats")
		err = workspace.execute(ctx, client, request, options)
	}
	if err != nil && len(alternatives) > 0 && ctx.Err() == nil {
		request["positions"], request["fields"] = positions, fields
		err = workspace.execute(ctx, client, request, options)
	}
	if err != nil {
		return nil, FieldSet{}, fmt.Errorf("准备商务模版字段失败: %w", err)
	}
	var definitions FieldSet
	if err := readJSON(fieldsPath, &definitions); err != nil {
		return nil, FieldSet{}, fmt.Errorf("读取商务模版字段定义失败: %w", err)
	}
	if definitions.Version != fieldsVersion || !sameChapters(chapters, definitions.Chapters) {
		return nil, FieldSet{}, errors.New("商务模版字段定义与章节范围不符")
	}
	baseDocx, err := os.ReadFile(docxPath)
	if err != nil {
		return nil, FieldSet{}, fmt.Errorf("读取商务模版底稿失败: %w", err)
	}
	return baseDocx, definitions, nil
}

func applyRuleTablePositions(choices []ruleTablePositionChoice, available []ruleTablePosition, fields []map[string]string, ignored []string) ([]map[string]any, []map[string]string, []string) {
	if len(choices) == 0 {
		return nil, fields, ignored
	}
	byPosition := make(map[string]ruleTablePosition, len(available))
	for _, position := range available {
		byPosition[position.At] = position
	}
	replaced := make(map[string]bool)
	positions := make([]map[string]any, 0, len(choices))
	for i, choice := range choices {
		at := byPosition[choice.At]
		if !at.Heading {
			for _, id := range at.Candidates {
				replaced[id] = true
			}
		}
		id := fmt.Sprintf("rule-position-%d", i+1)
		positions = append(positions, map[string]any{"id": id, "at": choice.At, "op": "table"})
		fields = append(fields, map[string]string{
			"candidate_id": id, "name": choice.Name, "subject": choice.Name,
			"fill_by": "rule", "instruction": choice.Instruction,
		})
	}
	fields = slices.DeleteFunc(fields, func(field map[string]string) bool {
		id := field["candidate_id"]
		if replaced[id] {
			ignored = append(ignored, id)
			return true
		}
		return false
	})
	return positions, fields, ignored
}

type candidate struct {
	ID        string `json:"candidate_id"`
	Kind      string `json:"kind"`
	Name      string `json:"suggested_name"`
	ChapterID string `json:"chapter_id"`
	TableID   string `json:"table_id"`
	ContextID string `json:"context_id"`
}

func classifyCandidates(candidates []candidate) ([]map[string]string, []string) {
	return classifyCandidatesForChapters(candidates, nil)
}

func classifyCandidatesForChapters(candidates []candidate, ruleChapters map[string]bool) (fields []map[string]string, ignored []string) {
	fields = make([]map[string]string, 0, len(candidates))
	ignored = make([]string, 0)
	textNames := make(map[string]bool)
	manualNames := make(map[string]bool)
	for _, item := range candidates {
		if !ruleChapters[item.ChapterID] || item.TableID == "" {
			manualNames[strings.TrimSpace(item.Name)] = true
		}
	}
	var specialized []candidate
	for _, candidate := range candidates {
		switch candidate.Kind {
		case "checkbox-group", "attachment-note", "attachment-slot":
			if ruleChapters[candidate.ChapterID] && candidate.TableID != "" {
				ignored = append(ignored, candidate.ID)
			} else {
				specialized = append(specialized, candidate)
			}
		case "text-placeholder", "underlined-space", "hint-placeholder", "blank-gap", "after-label", "empty-table-cell":
			name := strings.TrimSpace(candidate.Name)
			if name == "" {
				name = "待填写 " + candidate.ID
			}
			fillBy := "manual"
			if ruleChapters[candidate.ChapterID] && candidate.TableID != "" {
				fillBy = "rule"
				if manualNames[name] {
					name += "（规则）"
					for manualNames[name] {
						name += " " + candidate.ID
					}
				}
			}
			fields = append(fields, map[string]string{
				"candidate_id": candidate.ID, "name": name, "subject": name, "fill_by": fillBy,
			})
			textNames[name] = true
		default:
			ignored = append(ignored, candidate.ID)
		}
	}
	specializedKinds := make(map[string]string)
	for _, item := range specialized {
		kind, label := "attachment", "附件"
		if item.Kind == "checkbox-group" {
			kind, label = "choice", "勾选项"
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = label + " " + item.ID
		}
		if textNames[name] || (specializedKinds[name] != "" && specializedKinds[name] != kind) {
			name += "（" + label + "）"
			for textNames[name] || (specializedKinds[name] != "" && specializedKinds[name] != kind) {
				name += " " + item.ID
			}
		}
		specializedKinds[name] = kind
		fields = append(fields, map[string]string{
			"candidate_id": item.ID, "name": name, "subject": name, "fill_by": "manual",
		})
	}
	return fields, ignored
}

// Fill renders a new document from the prepared base and the current field
// values. Missing values retain their placeholders. Empty values clear them.
func Fill(ctx context.Context, client *openxml.Client, baseDocx []byte, fields FieldSet, values map[string]string) ([]byte, error) {
	return FillWithRules(ctx, client, baseDocx, fields, values, nil, nil, nil, nil)
}

func FillWithRules(ctx context.Context, client *openxml.Client, baseDocx []byte, fields FieldSet, values map[string]string, selections map[string][]string, attachments map[string]string, ruleTables []RuleTableFill, removeRowFieldIDs []string) ([]byte, error) {
	if len(baseDocx) == 0 || fields.Version != fieldsVersion {
		return nil, errors.New("缺少商务模版底稿或字段定义")
	}
	workspace, err := newWorkspace()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(string(workspace))

	input := workspace.remote("base.docx")
	files := map[string]string{input: workspace.local("base.docx")}
	imagePaths := make(map[string]string, len(attachments))
	for _, id := range slices.Sorted(maps.Keys(attachments)) {
		source := attachments[id]
		staged := workspace.remote(fmt.Sprintf("attachment-%d%s", len(imagePaths)+1, filepath.Ext(source)))
		imagePaths[id] = staged
		files[staged] = source
	}
	renderValues, err := buildFillValues(fields.Fields, values, selections, imagePaths)
	if err != nil {
		return nil, err
	}
	output := workspace.remote("filled.docx")
	inputPath := workspace.local("base.docx")
	outputPath := workspace.local("filled.docx")
	if err := os.WriteFile(inputPath, baseDocx, 0o600); err != nil {
		return nil, err
	}
	if err := workspace.execute(ctx, client, map[string]any{
		"action": "fill-template-fields", "input": input, "output": output, "values": renderValues, "rule_tables": ruleTables, "remove_row_field_ids": removeRowFieldIDs,
	}, openxml.ExecuteOptions{
		Files: files, CollectBack: map[string]string{output: outputPath},
	}); err != nil {
		return nil, fmt.Errorf("回填商务模版失败: %w", err)
	}
	return os.ReadFile(outputPath)
}

func buildFillValues(fields []Field, values map[string]string, selections map[string][]string, images map[string]string) ([]map[string]any, error) {
	byID := make(map[string]Field, len(fields))
	for _, field := range fields {
		byID[field.ID] = field
	}
	renderValues := make([]map[string]any, 0, len(values)+len(selections)+len(images))
	for _, id := range slices.Sorted(maps.Keys(values)) {
		field, exists := byID[id]
		if !exists || field.Kind != "text" || field.Signature || field.FillBy == "rule" {
			return nil, fmt.Errorf("商务模版字段 %s 无法在线填写", id)
		}
		value := values[id]
		entry := map[string]any{"id": id}
		if strings.TrimSpace(value) == "" {
			entry["blank"] = true
		} else {
			entry["value"] = value
		}
		renderValues = append(renderValues, entry)
	}
	for _, id := range slices.Sorted(maps.Keys(selections)) {
		field, exists := byID[id]
		if !exists || (field.Kind != "choice" && field.Kind != "select") || field.Signature || field.FillBy == "rule" {
			return nil, fmt.Errorf("商务模版字段 %s 无法在线勾选", id)
		}
		selected := selections[id]
		for _, option := range selected {
			if !slices.Contains(field.Options, option) {
				return nil, fmt.Errorf("商务模版字段 %s 包含无效选项", field.Name)
			}
		}
		if len(selected) == 0 {
			continue
		}
		if field.Kind == "select" {
			if len(selected) != 1 {
				return nil, fmt.Errorf("商务模版字段 %s 只能选一项", field.Name)
			}
			renderValues = append(renderValues, map[string]any{"id": id, "option": selected[0]})
		} else {
			renderValues = append(renderValues, map[string]any{"id": id, "selected": selected})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(images)) {
		field, exists := byID[id]
		if !exists || field.Kind != "attachment" || field.Signature || field.FillBy == "rule" {
			return nil, fmt.Errorf("商务模版字段 %s 无法添加附件", id)
		}
		renderValues = append(renderValues, map[string]any{"id": id, "image": images[id]})
	}
	return renderValues, nil
}

// Preview slices the selected chapter into an independent DOCX.
func Preview(ctx context.Context, client *openxml.Client, filledDocx []byte, chapter Chapter) ([]byte, error) {
	return PreviewWithAppendices(ctx, client, filledDocx, chapter, nil)
}

// PreviewWithAppendices includes additional chapter ranges and labels page references.
func PreviewWithAppendices(ctx context.Context, client *openxml.Client, filledDocx []byte, chapter Chapter, labels map[string]string, supplementary ...Chapter) ([]byte, error) {
	if len(filledDocx) == 0 || !validRange(chapter) {
		return nil, errors.New("缺少商务模版或有效章节范围")
	}
	workspace, err := newWorkspace()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(string(workspace))

	input := workspace.remote("filled.docx")
	inputPath := workspace.local("filled.docx")
	outputPath := workspace.local("chapter.docx")
	if err := os.WriteFile(inputPath, filledDocx, 0o600); err != nil {
		return nil, err
	}
	if err := workspace.execute(ctx, client, map[string]any{
		"action": "slice-template-chapter", "input": input,
		"start_block": chapter.StartBlock, "end_block": chapter.EndBlock,
		"additional_ranges": supplementary, "reference_labels": labels,
	}, openxml.ExecuteOptions{
		Files: map[string]string{input: inputPath}, CollectJobFiles: map[string]string{"chapter.docx": outputPath},
	}); err != nil {
		return nil, fmt.Errorf("生成商务章节预览失败: %w", err)
	}
	return os.ReadFile(outputPath)
}

// Layout returns the helper's original paragraph, table, and field layout for
// the business review form. Top-level block indexes refer to fields.Chapters.
func Layout(ctx context.Context, client *openxml.Client, baseDocx []byte, fields FieldSet) (json.RawMessage, error) {
	if len(baseDocx) == 0 || fields.Version != fieldsVersion {
		return nil, errors.New("缺少商务模版底稿或字段定义")
	}
	workspace, err := newWorkspace()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(string(workspace))

	input := workspace.remote("base.docx")
	inputPath := workspace.local("base.docx")
	const fileName = "template-layout.json"
	outputPath := workspace.local(fileName)
	if err := os.WriteFile(inputPath, baseDocx, 0o600); err != nil {
		return nil, err
	}
	if err := workspace.execute(ctx, client, map[string]any{
		"action": "read-template-layout", "input": input,
	}, openxml.ExecuteOptions{
		Files: map[string]string{input: inputPath}, CollectJobFiles: map[string]string{fileName: outputPath},
	}); err != nil {
		return nil, fmt.Errorf("读取商务模版版式失败: %w", err)
	}
	layout, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, err
	}
	if !json.Valid(layout) {
		return nil, errors.New("商务模版版式格式无效")
	}
	return layout, nil
}

func validRange(chapter Chapter) bool {
	return chapter.StartBlock >= 0 && chapter.EndBlock > chapter.StartBlock
}

func sameChapters(expected, actual []Chapter) bool {
	if len(expected) != len(actual) {
		return false
	}
	previousEnd := 0
	seen := make(map[string]bool, len(actual))
	for index, chapter := range actual {
		if chapter.ID == "" || chapter.ID != expected[index].ID || seen[chapter.ID] ||
			!validRange(chapter) || chapter.StartBlock < previousEnd {
			return false
		}
		seen[chapter.ID] = true
		previousEnd = chapter.EndBlock
	}
	return true
}

type temporaryWorkspace string

func newWorkspace() (temporaryWorkspace, error) {
	dir, err := os.MkdirTemp("", "openbidkit-business-template-")
	return temporaryWorkspace(dir), err
}

func (w temporaryWorkspace) local(name string) string {
	return filepath.Join(string(w), name)
}

func (w temporaryWorkspace) remote(name string) string {
	return path.Join(filepath.Base(string(w)), name)
}

func (w temporaryWorkspace) execute(ctx context.Context, client *openxml.Client, req map[string]any, opts openxml.ExecuteOptions) error {
	if client == nil {
		return errors.New("未配置 Word 助手")
	}
	opts.WorkspaceSubdir = filepath.Base(string(w))
	_, err := client.ExecuteWithFiles(ctx, req, opts)
	return err
}

func readJSON(filename string, out any) error {
	raw, err := os.ReadFile(filename)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
