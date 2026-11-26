package businesstemplate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

type ParagraphEdit struct {
	ChapterID     string   `json:"chapter_id"`
	Block         *int     `json:"block"`
	Operation     string   `json:"op"`
	Text          string   `json:"text,omitempty"`
	Row           *int     `json:"row,omitempty"`
	Column        *int     `json:"column,omitempty"`
	Expected      string   `json:"expected,omitempty"`
	ExpectedCells []string `json:"expected_cells,omitempty"`
	Cells         []string `json:"cells,omitempty"`
}

// EditParagraphs edits a candidate Word base and returns the adjusted chapter ranges.
func EditParagraphs(ctx context.Context, client *openxml.Client, base []byte, fields FieldSet, edits []ParagraphEdit) ([]byte, FieldSet, error) {
	if len(base) == 0 || fields.Version != fieldsVersion {
		return nil, FieldSet{}, errors.New("缺少商务模版底稿或字段定义")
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
