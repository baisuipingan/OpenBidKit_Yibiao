package businesstemplate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

type ParagraphEdit struct {
	ChapterID     string                `json:"chapter_id"`
	Block         *int                  `json:"block"`
	Operation     string                `json:"op"`
	Text          string                `json:"text,omitempty"`
	Row           *int                  `json:"row,omitempty"`
	Column        *int                  `json:"column,omitempty"`
	TablePath     []NestedTablePathStep `json:"table_path,omitempty"`
	Expected      string                `json:"expected,omitempty"`
	ExpectedCells []string              `json:"expected_cells,omitempty"`
	Cells         []string              `json:"cells,omitempty"`
}

// A step picks a direct child table in the specified parent cell.
type NestedTablePathStep struct {
	Row    *int `json:"row"`
	Column *int `json:"column"`
	Table  *int `json:"table"`
}

func (edit *ParagraphEdit) UnmarshalJSON(raw []byte) error {
	type editFields ParagraphEdit
	var input struct {
		editFields
		TablePath json.RawMessage `json:"table_path"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return err
	}
	candidate := ParagraphEdit(input.editFields)
	if input.TablePath != nil {
		decoder := json.NewDecoder(bytes.NewReader(input.TablePath))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&candidate.TablePath); err != nil {
			return fmt.Errorf("内表路径格式无效: %w", err)
		}
		if err := candidate.validateTablePath(); err != nil {
			return err
		}
	}
	if err := candidate.validateColumnEdit(); err != nil {
		return err
	}
	*edit = candidate
	return nil
}

func (edit ParagraphEdit) validateTablePath() error {
	if len(edit.TablePath) == 0 {
		return errors.New("内表路径不能为空")
	}
	if edit.Block == nil || *edit.Block < 0 {
		return errors.New("内表调整需要有效的正文块")
	}
	if edit.Operation != "delete_column" && edit.Operation != "insert_column_after" && (edit.Row == nil || *edit.Row < 0) {
		return errors.New("内表单元格或行调整需要有效的目标行号")
	}
	switch edit.Operation {
	case "replace_cell":
		if edit.Column == nil || *edit.Column < 0 {
			return errors.New("内表单元格调整需要有效的目标列")
		}
	case "insert_row_after", "delete_row":
		if edit.Column != nil || len(edit.ExpectedCells) == 0 {
			return errors.New("内表行增删需要该行全部原文，且不单独指定列")
		}
	case "delete_column", "insert_column_after":
	default:
		return errors.New("内表路径仅用于调整单元格、表格行或列")
	}
	for _, step := range edit.TablePath {
		if step.Row == nil || *step.Row < 0 || step.Column == nil || *step.Column < 0 || step.Table == nil || *step.Table < 0 {
			return errors.New("内表路径每层需要非负整数行、网格列和子表序号")
		}
	}
	return nil
}

func (edit ParagraphEdit) validateColumnEdit() error {
	if edit.Operation != "delete_column" && edit.Operation != "insert_column_after" {
		return nil
	}
	if edit.Block == nil || *edit.Block < 0 || edit.Column == nil || *edit.Column < 0 || len(edit.ExpectedCells) == 0 {
		return errors.New("表格列调整需要有效的正文块、目标列及该列全部原文")
	}
	if edit.Row != nil || edit.Expected != "" || edit.Text != "" {
		return errors.New("表格列调整不接受行号或段落内容")
	}
	if edit.Operation == "delete_column" && edit.Cells != nil {
		return errors.New("删除列不接受新增单元格内容")
	}
	if edit.Operation == "insert_column_after" && len(edit.Cells) != len(edit.ExpectedCells) {
		return errors.New("插入列需要按表格行顺序提供每个新单元格的内容")
	}
	return nil
}

// EditParagraphs edits a candidate Word base and returns the adjusted chapter ranges.
func EditParagraphs(ctx context.Context, client *openxml.Client, base []byte, fields FieldSet, edits []ParagraphEdit) ([]byte, FieldSet, error) {
	if len(base) == 0 || fields.Version != fieldsVersion {
		return nil, FieldSet{}, errors.New("缺少商务模版底稿或字段定义")
	}
	for _, edit := range edits {
		if err := edit.validateColumnEdit(); err != nil {
			return nil, FieldSet{}, err
		}
		if edit.TablePath != nil {
			if err := edit.validateTablePath(); err != nil {
				return nil, FieldSet{}, err
			}
		}
	}
	workspace, err := newWorkspace()
	if err != nil {
		return nil, FieldSet{}, err
	}
	defer os.RemoveAll(string(workspace))

	input, output := workspace.remote("base.docx"), workspace.remote("edited.docx")
	inputPath, outputPath := workspace.local("base.docx"), workspace.local("edited.docx")
	if err := os.WriteFile(inputPath, base, 0o600); err != nil {
		return nil, FieldSet{}, err
	}
	const resultFile = "business-template-edit.json"
	if err := workspace.execute(ctx, client, map[string]any{
		"action": "edit-business-template", "input": input, "output": output,
		"chapters": fields.Chapters, "edits": edits,
	}, openxml.ExecuteOptions{
		Files: map[string]string{input: inputPath}, CollectBack: map[string]string{output: outputPath},
		CollectJobFiles: map[string]string{resultFile: workspace.local(resultFile)},
	}); err != nil {
		return nil, FieldSet{}, fmt.Errorf("调整商务模版底稿失败: %w", err)
	}
	var result struct {
		Chapters  []Chapter        `json:"chapters"`
		FieldRows []fieldRowChange `json:"field_rows"`
	}
	if err := readJSON(workspace.local(resultFile), &result); err != nil {
		return nil, FieldSet{}, err
	}
	if len(result.Chapters) != len(fields.Chapters) {
		return nil, FieldSet{}, errors.New("商务模版调整返回了不完整的目录范围")
	}
	if len(result.FieldRows) > 0 {
		fields.Fields, err = applyFieldRowChanges(fields.Fields, result.FieldRows)
		if err != nil {
			return nil, FieldSet{}, err
		}
	}
	fields.Chapters = slices.Clone(fields.Chapters)
	for i, item := range result.Chapters {
		if item.ID != fields.Chapters[i].ID || !validRange(item) {
			return nil, FieldSet{}, errors.New("商务模版调整返回的目录范围无效")
		}
		fields.Chapters[i].StartBlock, fields.Chapters[i].EndBlock = item.StartBlock, item.EndBlock
	}
	data, err := os.ReadFile(outputPath)
	return data, fields, err
}

type fieldRowChange struct {
	ID   string `json:"id"`
	From int    `json:"from"`
	To   int    `json:"to"`
}

func applyFieldRowChanges(fields []Field, changes []fieldRowChange) ([]Field, error) {
	indexes := make(map[string]int, len(fields))
	for index, field := range fields {
		if _, exists := indexes[field.ID]; exists {
			return nil, errors.New("商务模版字段编号重复，无法更新行号")
		}
		indexes[field.ID] = index
	}

	next := slices.Clone(fields)
	for _, change := range changes {
		index, exists := indexes[change.ID]
		if !exists || change.From < 1 || change.To < 1 || (change.To != change.From+1 && change.To != change.From-1) {
			return nil, errors.New("商务模版调整返回无效的字段行号")
		}
		field := &next[index]
		if field.TableID == "" || field.Row != change.From || field.Entry || field.FillBy == "rule" {
			return nil, fmt.Errorf("商务模版字段 %s 的原行号或分组无法确认", field.Name)
		}
		field.Row = change.To
		delete(indexes, change.ID)
	}
	return next, nil
}
