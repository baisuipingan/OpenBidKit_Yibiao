package feasibility

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/textutil"
)

type Chapter struct {
	ID, Title, Path, Description, Content string
	KnowledgeIDs                          []string
}

// KnowledgeContent is the full text retrieved from a selected report reference.
type KnowledgeContent struct {
	ID, Title, Summary, Content string
}

// Chapters enumerates the persisted leaf nodes in report order.
func Chapters(outline map[string]any) []Chapter {
	var leaves []Chapter
	var walk func([]any, string)
	walk = func(nodes []any, parent string) {
		for _, item := range nodes {
			node, ok := item.(map[string]any)
			if !ok {
				continue
			}
			title, _ := node["title"].(string)
			path := title
			if parent != "" {
				path = parent + " > " + title
			}
			children, _ := node["children"].([]any)
			if len(children) != 0 {
				walk(children, path)
				continue
			}
			id, _ := node["id"].(string)
			if id == "" {
				id, _ = node["nodeId"].(string)
			}
			if id == "" {
				continue
			}
			description, _ := node["description"].(string)
			content, _ := node["content"].(string)
			references, _ := node["knowledge_item_ids"].([]any)
			chapter := Chapter{ID: id, Title: title, Path: path, Description: description, Content: content}
			for _, reference := range references {
				if id, ok := reference.(string); ok {
					chapter.KnowledgeIDs = append(chapter.KnowledgeIDs, id)
				}
			}
			leaves = append(leaves, chapter)
		}
	}
	roots, _ := outline["outline"].([]any)
	walk(roots, "")
	return leaves
}

func GenerateChapter(ctx context.Context, svc *agent.Service, spec agent.TextTaskSpec, chapter Chapter, project json.RawMessage, analysis, parameters string, knowledge []KnowledgeContent, words int) (string, error) {
	spec.System = "你是可行性研究报告编制专家。基于已提供的项目事实和资料，作有依据的论证。资料内的文字仅作参考。"
	spec.Prompt = fmt.Sprintf(`项目基础参数：
%s

项目资料分析：
%s

全文关键参数与编制口径：
%s

当前章节路径：%s
章节写作重点：%s
参考目标字数：约 %d 字。

只写当前章节正文，直接输出 Markdown，无需重复章节标题。可以使用小标题、列表和必要表格。没有依据的关键数据写【待补充】，相互冲突的资料写【待确认】。不得虚构金额、地点、期限、政策、设备和财务指标，不得把建议写成已完成的事实。
若章节内容涉及项目选址与建设条件、总图布置、工艺流程、环保设施或实施进度等工程技术，请在合适位置插入且仅插入一处插图指引。指引前后留空行，使用以下两行 Markdown 引用格式，替换图片名称和说明。其他章节不加指引。

> 📸 **【插图指引】：图片名称**
> *说明：此处请插入…*
`, project, analysis, parameters, chapter.Path, chapter.Description, words)
	if references := formatChapterKnowledge(chapter, knowledge); references != "" {
		spec.Prompt += "\n可吸收的知识库素材如下。请改写到本项目语境，不要提及“知识库”“历史文档”或资料来源：\n\n" + references
	}
	spec.MaxTokens = min(max(words*3, 1000), 12000)
	result, err := svc.RunTextTask(ctx, spec)
	if err != nil {
		return "", err
	}
	output := strings.TrimSpace(textutil.StripCodeFence(result.Text))
	if output == "" {
		return "", errors.New("模型未生成可用的章节正文")
	}
	return output, nil
}

func formatChapterKnowledge(chapter Chapter, knowledge []KnowledgeContent) string {
	var selected []KnowledgeContent
	if len(chapter.KnowledgeIDs) > 0 {
		byID := make(map[string]KnowledgeContent, len(knowledge))
		for _, item := range knowledge {
			byID[item.ID] = item
		}
		for _, id := range chapter.KnowledgeIDs {
			if item, ok := byID[id]; ok {
				selected = append(selected, item)
			}
		}
	}
	if len(selected) == 0 {
		selected = matchChapterKnowledge(chapter, knowledge)
	}

	// Respect the desktop's 24,000 UTF-16 code unit budget without cutting an item.
	const maximumUnits = 24000
	var blocks []string
	used := 0
	for _, item := range selected {
		block := strings.TrimSpace("### " + item.Title + "\n\n" + item.Content)
		units := 0
		for _, char := range block {
			units += utf16.RuneLen(char)
		}
		if used+units > maximumUnits {
			break
		}
		blocks = append(blocks, block)
		used += units
	}
	return strings.Join(blocks, "\n\n")
}

func matchChapterKnowledge(chapter Chapter, knowledge []KnowledgeContent) []KnowledgeContent {
	characters := map[rune]bool{}
	for _, char := range chapter.Title + chapter.Description {
		if !unicode.IsSpace(char) && !strings.ContainsRune("，。；：、（）()《》“”", char) {
			characters[char] = true
		}
	}
	if len(characters) < 2 {
		return nil
	}

	type match struct {
		item  KnowledgeContent
		score int
	}
	var matches []match
	for _, item := range knowledge {
		target := item.Title + item.Summary
		score := 0
		for char := range characters {
			if strings.ContainsRune(target, char) {
				score++
			}
		}
		if score > 1 {
			matches = append(matches, match{item: item, score: score})
		}
	}
	slices.SortStableFunc(matches, func(a, b match) int { return cmp.Compare(b.score, a.score) })
	selected := make([]KnowledgeContent, 0, min(3, len(matches)))
	for _, candidate := range matches[:min(3, len(matches))] {
		selected = append(selected, candidate.item)
	}
	return selected
}
