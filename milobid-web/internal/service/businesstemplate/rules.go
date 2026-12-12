package businesstemplate

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

type RuleTableFill struct {
	FieldIDs []string  `json:"field_ids,omitempty"`
	Slot     string    `json:"slot,omitempty"`
	Rebuild  bool      `json:"rebuild,omitempty"`
	Columns  []string  `json:"columns,omitempty"`
	Rows     []RuleRow `json:"rows"`
}

type RuleRow struct {
	From   int        `json:"from,omitempty"`
	Like   int        `json:"like,omitempty"`
	Cells  []RuleCell `json:"cells,omitempty"`
	Group  *string    `json:"group,omitempty"`
	Values []string   `json:"values,omitempty"`
}

type RuleCell struct {
	Column *int   `json:"column"`
	Value  string `json:"value"`
}

type RuleTable struct {
	Kind        string         `json:"kind"`
	ID          string         `json:"id"`
	ChapterID   string         `json:"chapter_id"`
	Title       string         `json:"chapter_title"`
	Basis       string         `json:"basis"`
	Name        string         `json:"name,omitempty"`
	Instruction string         `json:"instruction,omitempty"`
	ChapterText string         `json:"chapter_text"`
	Rows        []RuleTableRow `json:"rows,omitempty"`
	fieldIDs    []string
	slot        string
}

type RuleTableRow struct {
	Number int                 `json:"number"`
	Cells  []RuleTableCellSpec `json:"cells"`
}

type RuleTableCellSpec struct {
	Column   int      `json:"column"`
	Text     string   `json:"text"`
	Rule     []string `json:"rule_fields,omitempty"`
	fieldIDs []string
}

type ruleLayoutBlock struct {
	Type     string            `json:"type"`
	Index    *int              `json:"index"`
	FieldID  string            `json:"field_id"`
	Segments []ruleLayoutText  `json:"segments"`
	Blocks   []ruleLayoutBlock `json:"blocks"`
	Rows     []ruleLayoutRow   `json:"rows"`
}

type ruleLayoutText struct {
	Text    string `json:"text"`
	FieldID string `json:"field_id"`
	Break   bool   `json:"break"`
	Tab     bool   `json:"tab"`
}

type ruleLayoutRow struct {
	Cells []struct {
		Column *int              `json:"column"`
		Blocks []ruleLayoutBlock `json:"blocks"`
	} `json:"cells"`
}

// RuleTables reads existing table coordinates and rule field controls from the
// same immutable Word layout used by the review form.
func RuleTables(layout json.RawMessage, fields FieldSet, basisByChapter map[string]string) ([]RuleTable, error) {
	var layoutFile struct {
		Blocks []ruleLayoutBlock `json:"blocks"`
	}
	if err := json.Unmarshal(layout, &layoutFile); err != nil {
		return nil, err
	}
	byID := make(map[string]string)
	slots := make(map[string]Field)
	for _, field := range fields.Fields {
		if field.FillBy == "rule" {
			byID[field.ID] = field.Name
			if field.Kind == "table" {
				slots[field.ID] = field
			}
		}
	}
	var tables []RuleTable
	used := make(map[string]bool)
	for _, chapter := range fields.Chapters {
		if !chapter.RulePage {
			continue
		}
		var chapterText []string
		first := len(tables)
		for _, block := range layoutFile.Blocks {
			if block.Index == nil || *block.Index < chapter.StartBlock || *block.Index >= chapter.EndBlock {
				continue
			}
			if slot, exists := slots[block.FieldID]; block.Type == "field" && exists {
				if used[slot.ID] {
					return nil, fmt.Errorf("规则表位置 %s 在模版中出现多次", slot.ID)
				}
				used[slot.ID] = true
				id := "T" + strconv.Itoa(len(tables)+1)
				tables = append(tables, RuleTable{
					Kind: "new", ID: id, ChapterID: chapter.ID,
					Title: chapter.Title, Basis: basisByChapter[chapter.ID],
					Name: slot.Name, Instruction: slot.Instruction, slot: slot.ID,
				})
				chapterText = append(chapterText, "【"+id+"：在此新建表格】")
				continue
			}
			if block.Type != "table" {
				text, _ := renderRuleLayout([]ruleLayoutBlock{block}, byID)
				if text != "" {
					chapterText = append(chapterText, text)
				}
				continue
			}
			table := RuleTable{
				Kind: "list", ID: "T" + strconv.Itoa(len(tables)+1), ChapterID: chapter.ID,
				Title: chapter.Title, Basis: basisByChapter[chapter.ID],
			}
			for index, row := range block.Rows {
				spec := RuleTableRow{Number: index + 1, Cells: []RuleTableCellSpec{}}
				for _, cell := range row.Cells {
					if cell.Column == nil {
						continue
					}
					text, ids := renderRuleLayout(cell.Blocks, byID)
					entry := RuleTableCellSpec{Column: *cell.Column, Text: text, fieldIDs: ids}
					for _, id := range ids {
						if used[id] {
							return nil, fmt.Errorf("规则表字段 %s 在模版中出现多次", id)
						}
						used[id] = true
						entry.Rule = append(entry.Rule, byID[id])
						table.fieldIDs = append(table.fieldIDs, id)
					}
					spec.Cells = append(spec.Cells, entry)
				}
				table.Rows = append(table.Rows, spec)
			}
			if len(table.fieldIDs) != 0 {
				chapterText = append(chapterText, "【"+table.ID+"】")
				tables = append(tables, table)
			}
		}
		for index := first; index < len(tables); index++ {
			tables[index].ChapterText = strings.Join(chapterText, "\n")
		}
	}
	if len(used) != len(byID) {
		return nil, errors.New("部分规则字段所在的表格无法定位")
	}
	return tables, nil
}

func renderRuleLayout(blocks []ruleLayoutBlock, fields map[string]string) (string, []string) {
	var lines, ids []string
	for _, block := range blocks {
		var text strings.Builder
		appendField := func(id string) {
			if name, ok := fields[id]; ok {
				ids = append(ids, id)
				text.WriteString("［待填：" + name + "］")
			}
		}
		appendField(block.FieldID)
		for _, segment := range block.Segments {
			text.WriteString(segment.Text)
			appendField(segment.FieldID)
			if segment.Break || segment.Tab {
				text.WriteByte(' ')
			}
		}
		if block.FieldID == "" && len(block.Blocks) != 0 {
			nested, nestedIDs := renderRuleLayout(block.Blocks, fields)
			text.WriteString(nested)
			ids = append(ids, nestedIDs...)
		}
		if content := strings.TrimSpace(text.String()); content != "" {
			lines = append(lines, content)
		}
	}
	return strings.Join(lines, "\n"), ids
}

type RuleOutlineNode struct {
	ID     string `json:"-"`
	Number string `json:"number"`
	Title  string `json:"title"`
	Mode   string `json:"mode,omitempty"`
	Note   string `json:"note,omitempty"`
	Leaf   bool   `json:"leaf"`
}

var ruleNumberReference = regexp.MustCompile(`\{\{\s*页码(文字)?\s*[:：]\s*([^{}]*?)\s*\}\}`)
var storedRuleReference = regexp.MustCompile(`\{\{YBPAGE:([0-9a-f-]{36})(?:\|text)?\}\}`)

func ReadRuleTableFills(raw string, specs []RuleTable, outline []RuleOutlineNode) ([]RuleTableFill, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") {
		_, body, ok := strings.Cut(raw, "\n")
		if !ok || !strings.HasSuffix(body, "```") {
			return nil, errors.New("规则编制结果不是完整 JSON")
		}
		raw = strings.TrimSpace(strings.TrimSuffix(body, "```"))
	}
	var result struct {
		Tables []ruleTableResult `json:"tables"`
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil || !json.Valid([]byte(raw)) {
		return nil, errors.New("规则编制结果格式错误")
	}

	sections := make(map[string]RuleOutlineNode, len(outline))
	for _, node := range outline {
		sections[node.Number] = node
	}
	specByID := make(map[string]RuleTable, len(specs))
	for _, spec := range specs {
		specByID[spec.ID] = spec
	}
	fills := make([]RuleTableFill, 0, len(specs))
	for _, table := range result.Tables {
		spec, exists := specByID[table.ID]
		if !exists || len(table.Rows) == 0 {
			return nil, fmt.Errorf("规则表 %s 不存在、重复或没有编制结果", table.ID)
		}
		delete(specByID, table.ID)
		fill, err := compileRuleTable(table, spec, sections)
		if err != nil {
			return nil, err
		}
		fills = append(fills, fill)
	}
	if len(specByID) > 0 {
		return nil, errors.New("规则编制结果遗漏了模版中的表格")
	}
	return fills, nil
}

type ruleTableResult struct {
	ID      string          `json:"id"`
	Rebuild bool            `json:"rebuild,omitempty"`
	Columns []string        `json:"columns,omitempty"`
	Rows    []ruleRowResult `json:"rows"`
}

type ruleRowResult struct {
	From   *int              `json:"from,omitempty"`
	Like   *int              `json:"like,omitempty"`
	Cells  []RuleCell        `json:"cells,omitempty"`
	Group  *string           `json:"group,omitempty"`
	Values map[string]string `json:"values,omitempty"`
}

func compileRuleTable(table ruleTableResult, spec RuleTable, sections map[string]RuleOutlineNode) (RuleTableFill, error) {
	fill := RuleTableFill{
		FieldIDs: spec.fieldIDs, Slot: spec.slot, Rebuild: table.Rebuild, Columns: table.Columns,
		Rows: make([]RuleRow, 0, len(table.Rows)),
	}
	if spec.slot != "" && table.Rebuild {
		return RuleTableFill{}, fmt.Errorf("规则表 %s 是新建表，不能使用 rebuild", table.ID)
	}
	ownColumns := spec.slot != "" || table.Rebuild
	if !ownColumns && table.Columns != nil {
		return RuleTableFill{}, fmt.Errorf("规则表 %s 新建或重建时才可给出列名", table.ID)
	}
	if ownColumns {
		if err := validateRuleColumns(table.Columns); err != nil {
			return RuleTableFill{}, fmt.Errorf("规则表 %s：%w", table.ID, err)
		}
	}

	previousFrom := 0
	dataRows := 0
	for index, inputRow := range table.Rows {
		var row RuleRow
		var err error
		if ownColumns {
			row, err = compileStructuredRuleRow(inputRow, table.Columns)
		} else {
			row, err = compileListRuleRow(inputRow, spec.Rows, previousFrom)
		}
		if err != nil {
			return RuleTableFill{}, fmt.Errorf("规则表 %s 第 %d 条结果：%w", table.ID, index+1, err)
		}
		if row.From != 0 {
			previousFrom = row.From
		}
		if row.Group == nil && (row.From == 0 || len(row.Cells) > 0) {
			dataRows++
		}
		var referenceErr error
		row = transformRuleRow(row, func(value string) string {
			converted, err := convertRuleReferences(value, sections)
			if referenceErr == nil {
				referenceErr = err
			}
			return converted
		})
		if referenceErr != nil {
			return RuleTableFill{}, fmt.Errorf("规则表 %s 第 %d 条结果：%w", table.ID, index+1, referenceErr)
		}
		fill.Rows = append(fill.Rows, row)
	}
	if dataRows == 0 {
		return RuleTableFill{}, fmt.Errorf("规则表 %s 至少要有一行数据", table.ID)
	}
	return fill, nil
}

func validateRuleColumns(columns []string) error {
	if len(columns) < 2 {
		return errors.New("新建或重建需要至少两列")
	}
	seen := make(map[string]bool, len(columns))
	for _, column := range columns {
		name := strings.TrimSpace(column)
		if name == "" || seen[name] {
			return errors.New("列名须非空且唯一")
		}
		seen[name] = true
	}
	return nil
}

func compileListRuleRow(row ruleRowResult, rows []RuleTableRow, previousFrom int) (RuleRow, error) {
	if row.Group != nil || row.Values != nil || (row.From == nil) == (row.Like == nil) {
		return RuleRow{}, errors.New("按模版填写时每行须指定原行或样板行，并按网格列填写")
	}
	index := row.Like
	if row.From != nil {
		index = row.From
	}
	if *index < 1 || *index > len(rows) || (row.From != nil && *index <= previousFrom) {
		return RuleRow{}, errors.New("模版行号无效，原地填写的行须递增")
	}
	template := rows[*index-1]
	allowed := make(map[int]RuleTableCellSpec)
	for _, cell := range template.Cells {
		if row.Like != nil || len(cell.fieldIDs) != 0 {
			allowed[cell.Column] = cell
		}
	}
	if len(row.Cells) != len(allowed) {
		return RuleRow{}, errors.New("请逐格填写可写单元格，缺少依据时填写【待填写：具体原因】")
	}
	for i := range row.Cells {
		cell := &row.Cells[i]
		if cell.Column == nil {
			return RuleRow{}, errors.New("列不存在、重复或不可写")
		}
		templateCell, ok := allowed[*cell.Column]
		if !ok {
			return RuleRow{}, errors.New("列不存在、重复或不可写")
		}
		delete(allowed, *cell.Column)
		price := isRulePriceCell(templateCell, rows[:*index-1], template)
		value, err := ruleCellValue(cell.Value, price, len(templateCell.fieldIDs) != 0)
		if err != nil {
			return RuleRow{}, fmt.Errorf("第 %d 列：%w", *cell.Column+1, err)
		}
		cell.Value = value
	}

	result := RuleRow{Cells: row.Cells}
	if row.From != nil {
		result.From = *index
	} else {
		result.Like = *index
	}
	return result, nil
}

func compileStructuredRuleRow(row ruleRowResult, columns []string) (RuleRow, error) {
	if row.From != nil || row.Like != nil || row.Cells != nil || (row.Group == nil) == (row.Values == nil) {
		return RuleRow{}, errors.New("新建或重建时每行须提供分组名或按列名填写的值")
	}
	if row.Group != nil {
		if strings.TrimSpace(*row.Group) == "" {
			return RuleRow{}, errors.New("分组名不能为空")
		}
		return RuleRow{Group: row.Group}, nil
	}

	values := make([]string, 0, len(columns))
	if len(row.Values) != len(columns) {
		return RuleRow{}, errors.New("数据行的列名须与表头一致")
	}
	for _, column := range columns {
		value, ok := row.Values[column]
		if !ok {
			return RuleRow{}, fmt.Errorf("数据行缺少 %q 列", column)
		}
		value, err := ruleCellValue(value, isRulePriceLabel(column), true)
		if err != nil {
			return RuleRow{}, fmt.Errorf("%q 列：%w", column, err)
		}
		values = append(values, value)
	}
	return RuleRow{Values: values}, nil
}

const manualRulePrice = "【待填写：报价金额由投标人填写】"

var rulePriceLabel = regexp.MustCompile(`^(?:(?:本次|投标|响应|分项|最终|综合|中标|含税|不含税|未税|税前|税后)\s*)*(?:报价(?:金额|总额|总价|单价|合计|小计)?|总报价|总价|单价|合价|金额|总金额|合计金额|小计金额|价格)(?:\s*[(（][^()（）]+[)）])?$`)
var ruleManualReason = regexp.MustCompile(`^【待填写[：:]([^】]+)】$`)

func isRulePriceLabel(label string) bool {
	return rulePriceLabel.MatchString(strings.TrimSpace(label))
}

func isRulePriceCell(cell RuleTableCellSpec, preceding []RuleTableRow, row RuleTableRow) bool {
	for _, label := range cell.Rule {
		if isRulePriceLabel(label) {
			return true
		}
	}
	for i := len(preceding) - 1; i >= 0; i-- {
		previous := preceding[i]
		if len(previous.Cells) != len(row.Cells) {
			continue
		}
		header := true
		price := false
		for j, candidate := range previous.Cells {
			if candidate.Column != row.Cells[j].Column || len(candidate.Rule) != 0 {
				header = false
				break
			}
			if candidate.Column == cell.Column {
				price = isRulePriceLabel(candidate.Text)
			}
		}
		if header {
			return price
		}
	}
	return false
}

func ruleCellValue(value string, price, required bool) (string, error) {
	if price {
		return manualRulePrice, nil
	}
	text := strings.TrimSpace(value)
	if required && text == "" {
		return "", errors.New("单元格没有取值，请填写或写【待填写：具体原因】")
	}
	if strings.HasPrefix(text, "【待填写") {
		reason := ruleManualReason.FindStringSubmatch(text)
		if len(reason) == 0 || strings.TrimSpace(reason[1]) == "" {
			return "", errors.New("待填写标记须注明具体原因")
		}
	}
	return value, nil
}

func transformRuleRow(row RuleRow, transform func(string) string) RuleRow {
	row.Cells = append([]RuleCell(nil), row.Cells...)
	row.Values = append([]string(nil), row.Values...)
	for index, cell := range row.Cells {
		row.Cells[index].Value = transform(cell.Value)
	}
	for index, value := range row.Values {
		row.Values[index] = transform(value)
	}
	if row.Group != nil {
		value := transform(*row.Group)
		row.Group = &value
	}
	return row
}

func convertRuleReferences(value string, nodes map[string]RuleOutlineNode) (string, error) {
	if strings.Contains(value, "{{YBPAGE:") {
		return "", errors.New("页码引用须使用目录编号")
	}
	var conversionError error
	value = ruleNumberReference.ReplaceAllStringFunc(value, func(ref string) string {
		parts := ruleNumberReference.FindStringSubmatch(ref)
		node, ok := nodes[strings.TrimSpace(parts[2])]
		id, err := uuid.Parse(node.ID)
		if !ok || err != nil || node.Mode == "directory-generate" {
			conversionError = fmt.Errorf("页码引用 %s 没有对应的投标章节", ref)
			return ref
		}
		form := ""
		if parts[1] != "" {
			form = "|text"
		}
		return "{{YBPAGE:" + id.String() + form + "}}"
	})
	if conversionError == nil && strings.Contains(storedRuleReference.ReplaceAllString(value, ""), "{{") {
		conversionError = errors.New("页码引用须使用 {{页码:目录编号}} 或 {{页码文字:目录编号}}")
	}
	return value, conversionError
}

// BusinessValuePageReferences converts review text to stable Word tokens.
func BusinessValuePageReferences(value string, outline []RuleOutlineNode) (string, map[string]bool, error) {
	if !strings.Contains(value, "{{页码") && !strings.Contains(value, "{{ 页码") &&
		!strings.Contains(value, "{{YBPAGE") && !ruleNumberReference.MatchString(value) {
		return value, nil, nil
	}
	nodes := make(map[string]RuleOutlineNode, len(outline))
	for _, node := range outline {
		nodes[node.Number] = node
	}
	converted, err := convertRuleReferences(value, nodes)
	if err != nil {
		return "", nil, err
	}
	return converted, businessPageReferenceIDs(converted), nil
}

func businessPageReferenceIDs(value string) map[string]bool {
	ids := make(map[string]bool)
	for _, match := range storedRuleReference.FindAllStringSubmatch(value, -1) {
		ids[match[1]] = true
	}
	return ids
}

func ReferencedBusinessValueNodes(values map[string]string) map[string]bool {
	ids := make(map[string]bool)
	for _, value := range values {
		for id := range businessPageReferenceIDs(value) {
			ids[id] = true
		}
	}
	return ids
}

func DisplayBusinessValuePageReferences(value string, numbers map[string]string) string {
	return storedRuleReference.ReplaceAllStringFunc(value, func(token string) string {
		match := storedRuleReference.FindStringSubmatch(token)
		number := numbers[match[1]]
		if number == "" {
			return "【待填写：引用章节已移除】"
		}
		form := "页码"
		if strings.HasSuffix(token, "|text}}") {
			form = "页码文字"
		}
		return "{{" + form + ":" + number + "}}"
	})
}

func ReferencedRuleNodes(tables []RuleTableFill) map[string]bool {
	ids := make(map[string]bool)
	collect := func(value string) {
		for _, match := range storedRuleReference.FindAllStringSubmatch(value, -1) {
			ids[match[1]] = true
		}
	}
	for _, table := range tables {
		for _, row := range table.Rows {
			for _, cell := range row.Cells {
				collect(cell.Value)
			}
			for _, value := range row.Values {
				collect(value)
			}
			if row.Group != nil {
				collect(*row.Group)
			}
		}
	}
	return ids
}

func PreviewRuleReferences(tables []RuleTableFill, titles map[string]string) []RuleTableFill {
	preview := make([]RuleTableFill, len(tables))
	for i, table := range tables {
		preview[i] = table
		preview[i].Rows = make([]RuleRow, len(table.Rows))
		for j, row := range table.Rows {
			preview[i].Rows[j] = transformRuleRow(row, func(value string) string {
				return storedRuleReference.ReplaceAllStringFunc(value, func(match string) string {
					return pageReferenceLabel(titles[storedRuleReference.FindStringSubmatch(match)[1]])
				})
			})
		}
	}
	return preview
}

func pageReferenceLabel(title string) string {
	if title == "" {
		return "【待填写：页码】"
	}
	return "〔页码：" + title + "〕"
}

func PreviewAppendixLayout(raw json.RawMessage, titles map[string]string) json.RawMessage {
	return storedRuleReference.ReplaceAllFunc(raw, func(match []byte) []byte {
		id := string(storedRuleReference.FindSubmatch(match)[1])
		label, _ := json.Marshal(pageReferenceLabel(titles[id]))
		return label[1 : len(label)-1]
	})
}

func AppendixReferenceLabels(references map[string]bool, titles map[string]string) map[string]string {
	labels := make(map[string]string, len(references))
	for id := range references {
		labels[id] = pageReferenceLabel(titles[id])
	}
	return labels
}
