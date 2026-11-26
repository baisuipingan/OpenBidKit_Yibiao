package outline

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"
)

const (
	FormatBasisTemplate             = "format-template"
	FormatBasisResponseRequirements = "response-requirements"
)

// FormatRange uses zero-based Word block positions or one-based Markdown line positions.
// End is exclusive.
type FormatRange struct {
	Source      string `json:"source,omitempty"`
	Start       int    `json:"start"`
	End         int    `json:"end"`
	ContentHash string `json:"content_hash,omitempty"`
}

func (r *FormatRange) UnmarshalJSON(data []byte) error {
	var fields struct {
		Source      string `json:"source"`
		Start       *int   `json:"start"`
		End         *int   `json:"end"`
		ContentHash string `json:"content_hash"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields.Start == nil || fields.End == nil {
		return fmt.Errorf("原文位置必须包含整数 start 和 end")
	}
	*r = FormatRange{Source: fields.Source, Start: *fields.Start, End: *fields.End, ContentHash: fields.ContentHash}
	return nil
}

type FormatOutline struct {
	Basis       string               `json:"basis"`
	FormatScope []*FormatRange       `json:"format_scope"`
	Outline     []*FormatOutlineNode `json:"outline"`
}

type FormatOutlineNode struct {
	Title     string               `json:"title"`
	Source    *FormatRange         `json:"source,omitempty"`
	PostAward *bool                `json:"post_award,omitempty"`
	Children  []*FormatOutlineNode `json:"children,omitempty"`
}

type FormatSources map[string]FormatSource

type FormatSource struct {
	Start   int
	End     int
	Entries []FormatSourceEntry // Original text in ascending position order.
}

type FormatSourceEntry struct {
	Position int
	Text     string
}

// ValidateFormatOutline checks the submitted positions against the original blocks or lines.
func ValidateFormatOutline(data []byte, sources FormatSources) error {
	var submitted struct {
		FormatOutline
		Scope json.RawMessage `json:"format_scope"`
	}
	if err := json.Unmarshal(cleanJSON(data), &submitted); err != nil {
		return fmt.Errorf("读取一级目录定位失败：%w", err)
	}
	if len(submitted.Outline) == 0 {
		return fmt.Errorf("/outline 缺少一级目录")
	}

	switch submitted.Basis {
	case FormatBasisResponseRequirements:
		if !bytes.Equal(submitted.Scope, []byte("null")) {
			return fmt.Errorf("/format_scope 须在按响应文件要求生成目录时设为 null")
		}
		for i, node := range submitted.Outline {
			if node == nil || strings.TrimSpace(node.Title) == "" {
				return fmt.Errorf("/outline/%d 缺少目录标题", i)
			}
			if node.Source != nil || node.PostAward != nil || len(node.Children) > 0 {
				return fmt.Errorf("/outline/%d 按响应文件要求生成时只填写平铺的一级目录", i)
			}
		}
		return nil
	case FormatBasisTemplate:
		if len(submitted.Scope) == 0 {
			return fmt.Errorf("/format_scope 缺少格式章节的原文范围")
		}
		if err := json.Unmarshal(submitted.Scope, &submitted.FormatScope); err != nil {
			return fmt.Errorf("/format_scope 无效：%w", err)
		}
	default:
		return fmt.Errorf("/basis 请选择 %s 或 %s", FormatBasisTemplate, FormatBasisResponseRequirements)
	}

	if len(submitted.FormatScope) == 0 {
		return fmt.Errorf("/format_scope 缺少格式章节的原文范围")
	}
	scopes := make([]FormatRange, 0, len(submitted.FormatScope))
	for i, scope := range submitted.FormatScope {
		path := fmt.Sprintf("/format_scope/%d", i)
		validated, err := resolveFormatRange(scope, sources, path)
		if err != nil {
			return err
		}
		for j, earlier := range scopes {
			if validated.Source == earlier.Source && validated.Start < earlier.End && earlier.Start < validated.End {
				return fmt.Errorf("%s 与 /format_scope/%d 的原文范围重叠", path, j)
			}
		}
		scopes = append(scopes, validated)
	}
	return validateFormatNodes(submitted.Outline, scopes, sources, "/outline")
}

func resolveFormatRange(anchor *FormatRange, sources FormatSources, path string) (FormatRange, error) {
	if anchor == nil {
		return FormatRange{}, fmt.Errorf("%s 缺少 source 原文位置", path)
	}
	resolved := *anchor
	resolved.Source = strings.TrimSpace(resolved.Source)
	if resolved.Source == "" && len(sources) == 1 {
		for key := range sources {
			resolved.Source = key
		}
	}
	source, ok := sources[resolved.Source]
	if !ok {
		if resolved.Source == "" && len(sources) > 1 {
			return FormatRange{}, fmt.Errorf("%s 原文来自多份文件，请填写 source 来源 ID", path)
		}
		return FormatRange{}, fmt.Errorf("%s 找不到来源 %q，请使用原文结构中列出的来源 ID", path, resolved.Source)
	}
	if resolved.Start >= resolved.End {
		return FormatRange{}, fmt.Errorf("%s 原文位置无效，start 必须小于 end", path)
	}
	if resolved.Start < source.Start || resolved.End > source.End {
		return FormatRange{}, fmt.Errorf("%s 的范围 [%d, %d) 超出来源 %q 的范围 [%d, %d)",
			path, resolved.Start, resolved.End, resolved.Source, source.Start, source.End)
	}
	return resolved, nil
}

func validateFormatNodes(nodes []*FormatOutlineNode, parents []FormatRange, sources FormatSources, path string) error {
	previousScope := 0
	previousEnd := parents[0].Start
	for i, node := range nodes {
		nodePath := fmt.Sprintf("%s/%d", path, i)
		if node == nil || strings.TrimSpace(node.Title) == "" {
			return fmt.Errorf("%s 缺少目录标题", nodePath)
		}
		position, err := resolveFormatRange(node.Source, sources, nodePath+"/source")
		if err != nil {
			return err
		}
		scopeIndex := slices.IndexFunc(parents, func(parent FormatRange) bool {
			return position.Source == parent.Source && position.Start >= parent.Start && position.End <= parent.End
		})
		switch {
		case scopeIndex < 0:
			return fmt.Errorf("%s 的范围 [%d, %d) 须完整位于同一来源的上级范围内", nodePath, position.Start, position.End)
		case scopeIndex < previousScope:
			return fmt.Errorf("%s 须按 format_scope 的段落顺序排列", nodePath)
		case scopeIndex > previousScope:
			previousEnd = parents[scopeIndex].Start
		}
		if position.Start < previousEnd {
			return fmt.Errorf("%s 与前一个同级目录重叠或顺序颠倒", nodePath)
		}
		previousScope, previousEnd = scopeIndex, position.End
		if err := validateFormatTitle(node.Title, position, sources[position.Source].Entries, nodePath); err != nil {
			return err
		}
		if err := validateFormatNodes(node.Children, []FormatRange{position}, sources, nodePath+"/children"); err != nil {
			return err
		}
	}
	return nil
}

func validateFormatTitle(title string, position FormatRange, entries []FormatSourceEntry, path string) error {
	const titleCheckEntries = 3
	first := sort.Search(len(entries), func(i int) bool { return entries[i].Position >= position.Start })
	var text strings.Builder
	var excerpt []string
	for _, entry := range entries[first:] {
		if entry.Position >= position.End || len(excerpt) >= titleCheckEntries {
			break
		}
		if strings.TrimSpace(entry.Text) == "" {
			continue
		}
		text.WriteString(entry.Text)
		preview := []rune(strings.Join(strings.Fields(entry.Text), " "))
		if len(preview) > 60 {
			preview = append(preview[:60], '…')
		}
		excerpt = append(excerpt, fmt.Sprintf("%d %s", entry.Position, string(preview)))
	}
	normalized := normalizeFormatTitle(title)
	if normalized != "" && strings.Contains(normalizeFormatTitle(text.String()), normalized) {
		return nil
	}
	if len(excerpt) == 0 {
		excerpt = []string{"该范围内没有文字"}
	}
	return fmt.Errorf("%s/title 标题 %q 与位置 %d 起的原文不符。原文为 %s。请照抄标题或修正 source.start",
		path, title, position.Start, strings.Join(excerpt, "；"))
}

func normalizeFormatTitle(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) || r == '\uFEFF' {
			return -1
		}
		return unicode.ToLower(r)
	}, text)
}
