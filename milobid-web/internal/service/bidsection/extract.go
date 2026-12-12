package bidsection

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"milobid-web/internal/service/textutil"
)

const extractionSystem = "你是严谨的招标文件多标段识别专家。只能基于提供的带行号原文识别标段、标包、分包、采购包、包件或标的。"
const extractionRetrySystem = extractionSystem + `上一次输出格式无效。请直接返回 JSON 对象，sections 必须是数组。没有明确标段时返回 {"sections":[]}。`

const extractionPrompt = `识别本段中明确属于某个可独立投标范围的内容。通用条款和归属不确定的内容不要输出范围。
使用 L 后的实际原文数字作为 startLine 和 endLine，均为从 1 开始的绝对行号，包含首尾行。L000001[1/3] 是第 1 行的第 1 个分片，并未产生新的行号。范围不得超出本段，也不要从分片中推测其他行号。
请使用招标文件中可跨段一致识别的标段名称或编号作为 title，把完整标题放入 headLine，依据只抄录原文。重复标段应沿用名称。不要列出缺少有效范围的候选。
只返回 JSON 对象。没有明确标段时返回 {"sections":[]}。有明确标段时按以下格式返回。
{"sections":[{"unit":"标段","title":"一标段","headLine":"一标段：设备采购及安装","description":"设备采购、安装、调试及售后服务。","includeRanges":[{"startLine":120,"endLine":180,"reason":"一标段采购清单"}],"evidence":["一标段：设备采购及安装"]}]}

带行号文本：
`

// Extract returns sections identified in the complete original Markdown.
// It validates each model range against the exact chunk shown to the model.
func Extract(ctx context.Context, markdown string, contextLimit int, text JSONFunc) ([]Section, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	markdown = normalizeNewlines(markdown)
	if strings.TrimSpace(markdown) == "" {
		return nil, errors.New("请先上传招标文件，再进行多标段识别")
	}
	if text == nil {
		return nil, errors.New("尚未配置标段识别文本模型")
	}

	// Allow room for the segment index in addition to the fixed instructions.
	budget := textBudget(contextLimit) - utf8.RuneCountInString(extractionRetrySystem+extractionPrompt) - 40
	if budget < 64 {
		return nil, errors.New("文本模型上下文不足以提取标段")
	}
	chunks := numberedChunks(markdown, budget)
	var candidates []Section
	for index, chunk := range chunks {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		message := fmt.Sprintf("当前是招标文件第 %d/%d 段。\n\n%s%s", index+1, len(chunks), extractionPrompt, chunk.text)
		sections, err := extractChunk(ctx, text, message, chunk)
		if err != nil {
			return nil, fmt.Errorf("第 %d/%d 段标段提取失败：%w", index+1, len(chunks), err)
		}
		candidates = append(candidates, sections...)
	}
	sections := mergeSections(candidates)
	if len(sections) < 2 {
		return nil, errors.New("未识别到至少两个有效标段")
	}
	return sections, nil
}

func extractChunk(ctx context.Context, text JSONFunc, message string, chunk numberedChunk) ([]Section, error) {
	var decodeErr error
	for _, system := range []string{extractionSystem, extractionRetrySystem} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, err := text(ctx, system, message)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		sections, err := decodeSections(raw, chunk)
		if err == nil {
			return sections, nil
		}
		decodeErr = err
	}
	return nil, decodeErr
}

type modelSection struct {
	Unit            string            `json:"unit"`
	Title           string            `json:"title"`
	HeadLine        string            `json:"headLine"`
	HeadLineAlt     string            `json:"head_line"`
	Description     string            `json:"description"`
	IncludeRanges   []json.RawMessage `json:"includeRanges"`
	IncludeRangeAlt []json.RawMessage `json:"include_ranges"`
	Evidence        []string          `json:"evidence"`
}

func decodeSections(raw string, chunk numberedChunk) ([]Section, error) {
	var response struct {
		Sections []json.RawMessage `json:"sections"`
	}
	if err := json.Unmarshal([]byte(textutil.StripCodeFence(raw)), &response); err != nil || response.Sections == nil {
		return nil, errors.New("标段提取结果的 sections 必须为数组")
	}

	var sections []Section
	for _, candidate := range response.Sections {
		var item modelSection
		if json.Unmarshal(candidate, &item) != nil || strings.TrimSpace(item.Title) == "" {
			continue
		}
		rawRanges := item.IncludeRanges
		if rawRanges == nil {
			rawRanges = item.IncludeRangeAlt
		}
		ranges := decodeRanges(rawRanges, chunk)
		if len(ranges) == 0 {
			continue
		}
		sections = append(sections, Section{
			Unit:          firstNonempty(strings.TrimSpace(item.Unit), "标段"),
			Title:         strings.TrimSpace(item.Title),
			HeadLine:      firstNonempty(strings.TrimSpace(item.HeadLine), strings.TrimSpace(item.HeadLineAlt)),
			Description:   strings.TrimSpace(item.Description),
			IncludeRanges: ranges,
			Evidence:      item.Evidence,
		})
	}
	return sections, nil
}

func decodeRanges(rawRanges []json.RawMessage, chunk numberedChunk) []LineRange {
	var ranges []LineRange
	for _, raw := range rawRanges {
		var r struct {
			StartLine    *int   `json:"startLine"`
			EndLine      *int   `json:"endLine"`
			StartLineAlt *int   `json:"start_line"`
			EndLineAlt   *int   `json:"end_line"`
			Reason       string `json:"reason"`
		}
		if json.Unmarshal(raw, &r) != nil {
			continue
		}
		if r.StartLine == nil {
			r.StartLine = r.StartLineAlt
		}
		if r.EndLine == nil {
			r.EndLine = r.EndLineAlt
		}
		if r.StartLine == nil || r.EndLine == nil {
			continue
		}
		bounds := LineRange{*r.StartLine, *r.EndLine, strings.TrimSpace(r.Reason)}
		if bounds.within(chunk.first, chunk.last) {
			ranges = append(ranges, bounds)
		}
	}
	return ranges
}

func firstNonempty(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

var ordinalTitle = regexp.MustCompile(`^第([一二三四五六七八九十壹贰叁肆伍0-9]+)(标段|标包|分包|采购包|包件|包)$`)

func sectionKey(section Section) string {
	title := strings.ToLower(strings.Join(strings.Fields(section.Title), ""))
	title = ordinalTitle.ReplaceAllString(title, "$1$2")
	return strings.ToLower(section.Unit) + "\x00" + title
}

func mergeSections(candidates []Section) []Section {
	sections := make([]Section, 0, len(candidates))
	byKey := make(map[string]int, len(candidates))
	for _, candidate := range candidates {
		key := sectionKey(candidate)
		if index, exists := byKey[key]; exists {
			section := &sections[index]
			section.HeadLine = firstNonempty(section.HeadLine, candidate.HeadLine)
			section.Description = firstNonempty(section.Description, candidate.Description)
			section.IncludeRanges = append(section.IncludeRanges, candidate.IncludeRanges...)
			section.Evidence = append(section.Evidence, candidate.Evidence...)
		} else {
			byKey[key] = len(sections)
			sections = append(sections, candidate)
		}
	}
	for index := range sections {
		section := &sections[index]
		slices.SortFunc(section.IncludeRanges, compareRange)
		section.IncludeRanges = slices.Compact(section.IncludeRanges)
		section.Evidence = uniqueEvidence(section.Evidence)
	}
	slices.SortStableFunc(sections, func(a, b Section) int {
		return cmp.Compare(a.IncludeRanges[0].StartLine, b.IncludeRanges[0].StartLine)
	})
	for index := range sections {
		sections[index].Index = index + 1
		sections[index].ID = fmt.Sprintf("section-%d", index+1)
	}
	return sections
}

func compareRange(a, b LineRange) int {
	if order := cmp.Compare(a.StartLine, b.StartLine); order != 0 {
		return order
	}
	if order := cmp.Compare(a.EndLine, b.EndLine); order != 0 {
		return order
	}
	return cmp.Compare(a.Reason, b.Reason)
}

func uniqueEvidence(evidence []string) []string {
	out := make([]string, 0, len(evidence))
	seen := make(map[string]bool, len(evidence))
	for _, quote := range evidence {
		quote = strings.TrimSpace(quote)
		if quote != "" && !seen[quote] {
			seen[quote] = true
			out = append(out, quote)
		}
	}
	return out
}
