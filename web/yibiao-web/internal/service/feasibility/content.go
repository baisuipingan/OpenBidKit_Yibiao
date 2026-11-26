package feasibility

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/textutil"
)

type Chapter struct {
	ID, Title, Path, Description, Content string
	KnowledgeIDs                          []string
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

func GenerateChapter(ctx context.Context, svc *agent.Service, spec agent.TextTaskSpec, chapter Chapter, project json.RawMessage, analysis, parameters string, knowledge map[string]KnowledgeItem, words int) (string, error) {
	var references []KnowledgeItem
	for _, id := range chapter.KnowledgeIDs {
		if item, ok := knowledge[id]; ok {
			references = append(references, item)
		}
	}
	refJSON, err := json.Marshal(references)
	if err != nil {
		return "", err
	}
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
参考资料：%s

只写当前章节正文，直接输出 Markdown，无需重复章节标题。可以使用小标题、列表和必要表格。没有依据的关键数据写【待补充】，相互冲突的资料写【待确认】。不得虚构金额、地点、期限、政策、设备和财务指标，不得把建议写成已完成的事实。适用时可在相关工程章节写明建议插入的工程图名称与内容。
`, project, analysis, parameters, chapter.Path, chapter.Description, words, refJSON)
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
