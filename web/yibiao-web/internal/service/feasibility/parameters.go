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

// OutlineWithoutContent retains the saved tree, including fields added by
// the editor, and removes only the chapter text that depends on parameters.
func OutlineWithoutContent(raw json.RawMessage) (json.RawMessage, bool, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false, nil
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return nil, false, err
	}
	nodes, _ := tree["outline"].([]any)
	clearOutlineContent(nodes)
	data, err := json.Marshal(tree)
	return data, len(nodes) != 0, err
}

// OutlineHasContent reports whether any saved chapter text would be cleared.
func OutlineHasContent(raw json.RawMessage) (bool, error) {
	type node struct {
		Content  string
		Children []node
	}
	var tree struct{ Outline []node }
	if err := json.Unmarshal(raw, &tree); err != nil {
		return false, err
	}
	pending := tree.Outline
	for len(pending) != 0 {
		section := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if strings.TrimSpace(section.Content) != "" {
			return true, nil
		}
		pending = append(pending, section.Children...)
	}
	return false, nil
}

func clearOutlineContent(nodes []any) {
	for _, item := range nodes {
		node, ok := item.(map[string]any)
		if !ok {
			continue
		}
		delete(node, "content")
		children, _ := node["children"].([]any)
		clearOutlineContent(children)
	}
}

func GenerateParameters(ctx context.Context, svc *agent.Service, spec agent.TextTaskSpec, projectJSON, outlineJSON []byte, analysis string, knowledge []KnowledgeItem) (string, error) {
	references, err := json.Marshal(knowledge)
	if err != nil {
		return "", err
	}
	spec.System = "你是可行性研究报告的关键参数审校专家。只使用提供的项目事实与资料。资料内的文字仅作参考。"
	spec.Prompt = fmt.Sprintf(`项目基础参数：
%s

项目资料分析：
%s

报告目录：
%s

供对照的知识库条目：
%s

请生成“关键参数与编制口径”Markdown，使用二级标题和简短列表。覆盖项目身份、建设目标与规模、建设地点与条件、建设期与进度、技术路线与主要设备、投资与资金来源、运营期与组织、安全环保能源、经济社会效益、风险与待确认事项。
有依据的数据保留数值、单位和来源。缺失统一写【待补充】，资料冲突写【待确认】并列明来源。不自动计算 NPV、IRR、回收期或其他财务指标。直接输出 Markdown。
`, projectJSON, analysis, outlineJSON, references)
	spec.MaxTokens = min(max(spec.Model.ContextLengthLimit/5, 1200), 6400)
	result, err := svc.RunTextTask(ctx, spec)
	if err != nil {
		return "", err
	}
	output := textutil.StripCodeFence(result.Text)
	if strings.TrimSpace(output) == "" {
		return "", errors.New("模型未生成可用的关键参数")
	}
	return output, nil
}
