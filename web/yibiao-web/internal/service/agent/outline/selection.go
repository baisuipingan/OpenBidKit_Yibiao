package outline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type SelectionItem struct {
	ID          string           `json:"id"`
	Number      string           `json:"number"`
	Title       string           `json:"title"`
	Description string           `json:"description"`
	Attribute   string           `json:"attr,omitempty"`
	ContentMode string           `json:"content_mode,omitempty"`
	RuleBasis   string           `json:"rule_basis,omitempty"`
	PostAward   bool             `json:"post_award,omitempty"`
	Source      *FormatRange     `json:"source,omitempty"`
	Children    []*SelectionItem `json:"children,omitempty"`
}

type Selection struct {
	Items        []*SelectionItem `json:"items"`
	SelectedIDs  []string         `json:"selected_ids"`
	Confirmed    bool             `json:"confirmed"`
	AutoAnswerAt *time.Time       `json:"auto_answer_at,omitempty"`
	Basis        string           `json:"basis,omitempty"`
}

type ConfirmationRequest struct {
	TaskID      string           `json:"taskId"`
	Items       []*SelectionItem `json:"items"`
	SelectedIDs []string         `json:"selectedIds"`
}

func newSelection(contents []byte, maxLevels int, mode string) (Selection, error) {
	var raw struct {
		Basis   string           `json:"basis"`
		Outline []*SelectionItem `json:"outline"`
	}
	if err := json.Unmarshal(cleanJSON(contents), &raw); err != nil {
		return Selection{}, fmt.Errorf("读取一级目录失败：%w", err)
	}
	var walk func([]*SelectionItem, string, int) (bool, error)
	var selected []string
	walk = func(items []*SelectionItem, prefix string, depth int) (bool, error) {
		anySelected := false
		for i, item := range items {
			if item == nil || strings.TrimSpace(item.Title) == "" || depth > maxLevels {
				return false, errors.New("一级目录包含空标题或超过层级限制")
			}
			item.Number = fmt.Sprintf("%s%d", prefix, i+1)
			item.ID = "selection-" + item.Number
			if depth != 1 {
				item.Attribute = ""
			} else if !validAttribute(item.Attribute) {
				item.Attribute = "通用"
			}
			item.ContentMode = normalizeContentMode(item.ContentMode)
			item.RuleBasis = normalizeRuleBasis(item.RuleBasis)
			switch item.ContentMode {
			case "technical":
				item.ContentMode = "ai-generate"
			case "business":
				item.ContentMode = "template-fill"
			case "":
				if len(item.Children) == 0 {
					item.ContentMode = "ai-generate"
				}
			}
			children, err := walk(item.Children, item.Number+".", depth+1)
			if err != nil {
				return false, err
			}
			useLeaf := mode != "standalone-business" ||
				slices.Contains([]string{"template-fill", "rule-page", "directory-generate", "manual-fill"}, item.ContentMode)
			if !item.PostAward && (children || len(item.Children) == 0 && useLeaf) {
				selected = append(selected, item.ID)
				anySelected = true
			}
		}
		return anySelected, nil
	}
	if _, err := walk(raw.Outline, "", 1); err != nil {
		return Selection{}, err
	}
	if len(raw.Outline) == 0 {
		return Selection{}, errors.New("一级目录为空")
	}
	selection := Selection{Items: raw.Outline, SelectedIDs: []string{}, Basis: raw.Basis}
	// A post-award ancestor excludes its entire branch from default selection.
	var retain func([]*SelectionItem)
	retain = func(items []*SelectionItem) {
		for _, item := range items {
			if item.PostAward || !slices.Contains(selected, item.ID) {
				continue
			}
			selection.SelectedIDs = append(selection.SelectedIDs, item.ID)
			retain(item.Children)
		}
	}
	retain(selection.Items)
	return selection, nil
}

func validAttribute(value string) bool {
	return slices.Contains([]string{"通用", "商务/资信", "技术", "其他", "目录", "报价", "业绩"}, value)
}

func (s Selection) Confirm(req ConfirmationRequest) (Selection, error) {
	edits := make(map[string]*SelectionItem)
	var index func([]*SelectionItem)
	index = func(items []*SelectionItem) {
		for _, item := range items {
			if item != nil {
				edits[item.ID] = item
				index(item.Children)
			}
		}
	}
	index(req.Items)
	selected := make(map[string]bool, len(req.SelectedIDs))
	for _, id := range req.SelectedIDs {
		selected[id] = true
	}
	selectedLeaves := 0
	directoryLeaves := 0
	seen := 0
	var apply func([]*SelectionItem, bool) ([]*SelectionItem, error)
	apply = func(items []*SelectionItem, parentSelected bool) ([]*SelectionItem, error) {
		result := make([]*SelectionItem, 0, len(items))
		for _, candidate := range items {
			item := *candidate
			if selected[item.ID] {
				seen++
				if !parentSelected {
					return nil, errors.New("请选择已勾选目录的上级章节")
				}
			}
			if amend := edits[item.ID]; amend != nil {
				if item.Attribute != "" && validAttribute(amend.Attribute) {
					item.Attribute = amend.Attribute
				}
				if len(item.Children) == 0 {
					item.ContentMode = normalizeContentMode(amend.ContentMode)
					item.RuleBasis = normalizeRuleBasis(amend.RuleBasis)
				}
			}
			children, err := apply(item.Children, selected[item.ID])
			if err != nil {
				return nil, err
			}
			item.Children = children
			if len(candidate.Children) > 0 && selected[item.ID] && !anySelectedChild(children, selected) {
				return nil, errors.New("请至少选择一个下级目录")
			}
			if len(candidate.Children) == 0 && selected[item.ID] {
				selectedLeaves++
				if item.ContentMode == "" || (item.ContentMode == "rule-page" && item.RuleBasis == "") {
					return nil, errors.New("请为已选章节指定处理方式和应答依据")
				}
				if item.ContentMode == "directory-generate" {
					directoryLeaves++
				}
			}
			result = append(result, &item)
		}
		return result, nil
	}
	items, err := apply(s.Items, true)
	if err != nil {
		return Selection{}, err
	}
	if selectedLeaves == 0 || seen != len(selected) || directoryLeaves > 1 {
		return Selection{}, errors.New("请选择有效目录，只能选择一个投标文件目录")
	}
	return Selection{Items: items, SelectedIDs: req.SelectedIDs, Confirmed: true, Basis: s.Basis}, nil
}

func anySelectedChild(children []*SelectionItem, selected map[string]bool) bool {
	for _, child := range children {
		if selected[child.ID] {
			return true
		}
	}
	return false
}

func (s Selection) SelectedItems() []*SelectionItem {
	var pick func([]*SelectionItem) []*SelectionItem
	pick = func(items []*SelectionItem) []*SelectionItem {
		var result []*SelectionItem
		for _, candidate := range items {
			if slices.Contains(s.SelectedIDs, candidate.ID) {
				item := *candidate
				item.Children = pick(item.Children)
				result = append(result, &item)
			}
		}
		return result
	}
	return pick(s.Items)
}

func reviewInitialOutline(ctx context.Context, workspace string, maxLevels int, mode string, formats *formatMaterial, review func(context.Context, string, Selection) (Selection, error)) error {
	raw, err := readWorkspaceFile(workspace, initialFile)
	if err != nil {
		return err
	}
	if formats != nil {
		if err := ValidateFormatOutline(raw, formats.sources); err != nil {
			return err
		}
	}
	selection, err := newSelection(raw, maxLevels, mode)
	if err != nil {
		return err
	}
	if formats != nil {
		if err := formats.attribute(selection.Items); err != nil {
			return err
		}
	} else {
		selection.Basis = ""
		clearUnverifiedSources(selection.Items)
	}
	accepted, err := review(ctx, filepath.Base(workspace), selection)
	if err != nil {
		return err
	}
	data, err := json.Marshal(map[string]any{"outline": accepted.SelectedItems()})
	if err != nil {
		return err
	}
	// Keep the original proposal beside the confirmed input for runner retries.
	return os.WriteFile(filepath.Join(workspace, confirmedInitialFile), data, 0o600)
}

func clearUnverifiedSources(items []*SelectionItem) {
	for _, item := range items {
		item.Source = nil
		clearUnverifiedSources(item.Children)
	}
}

func validateConfirmedOutline(workspace string, confirmed Selection) error {
	data, err := readWorkspaceFile(workspace, OutlineFile)
	if err != nil {
		return err
	}
	var actual struct {
		Outline []rawNode `json:"outline"`
	}
	if err := json.Unmarshal(cleanJSON(data), &actual); err != nil {
		return err
	}
	var check func([]*SelectionItem, []rawNode) error
	check = func(selected []*SelectionItem, output []rawNode) error {
		if len(selected) != len(output) {
			return errors.New("保留已确认目录的章节数量和顺序")
		}
		for i, node := range selected {
			got := output[i]
			if strings.TrimSpace(node.Title) != strings.TrimSpace(got.Title) {
				return fmt.Errorf("保留已确认标题：%s", node.Title)
			}
			if len(node.Children) > 0 {
				if err := check(node.Children, got.Children); err != nil {
					return err
				}
				continue
			}
			if node.ContentMode == "ai-generate" && len(got.Children) != 0 {
				continue
			}
			if len(got.Children) != 0 || normalizeContentMode(got.ContentMode) != node.ContentMode ||
				(node.ContentMode == "rule-page" && normalizeRuleBasis(got.RuleBasis) != node.RuleBasis) {
				return fmt.Errorf("保留已确认章节「%s」的内容处理方式及应答依据", node.Title)
			}
		}
		return nil
	}
	return check(confirmed.SelectedItems(), actual.Outline)
}
