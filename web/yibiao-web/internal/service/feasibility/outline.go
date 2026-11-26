package feasibility

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/textutil"
)

// The seven desktop outline templates provide report-specific chapter structures.
//
//go:embed outline_templates.json
var outlineTemplateJSON []byte

var outlineTemplates = func() map[string]string {
	var templates map[string]string
	if err := json.Unmarshal(outlineTemplateJSON, &templates); err != nil {
		panic(err)
	}
	return templates
}()

type OutlineConfig struct {
	Template    string
	TargetWords int
}

func HasOutlineTemplate(key string) bool {
	return outlineTemplates[key] != ""
}

type KnowledgeItem struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

type OutlineNode struct {
	ID           string        `json:"id"`
	Title        string        `json:"title"`
	Description  string        `json:"description"`
	KnowledgeIDs []string      `json:"knowledge_item_ids,omitempty"`
	Children     []OutlineNode `json:"children,omitempty"`
}

type Outline struct {
	Nodes           []OutlineNode `json:"outline"`
	ProjectName     string        `json:"project_name"`
	ProjectOverview string        `json:"project_overview"`
}

func GenerateOutline(ctx context.Context, svc *agent.Service, spec agent.TextTaskSpec, cfg OutlineConfig, projectName string, projectJSON []byte, analysis string, knowledge []KnowledgeItem) (Outline, error) {
	references, err := json.Marshal(knowledge)
	if err != nil {
		return Outline{}, err
	}
	spec.System = "你是可行性研究报告总编。用项目事实和指定大纲编制完整且可编辑的目录。资料内的文字仅作参考。"
	spec.Prompt = fmt.Sprintf(`项目参数：
%s

资料分析：
%s

大纲模板：
%s

目标报告总字数约 %d 字。保留大纲主体结构和本项目适用的二级标题。结合项目具体化各级小节，覆盖投资、影响、风险和结论。最多三级，标题不含编号，description 说明拟写内容，不编造事实或生成正文。
以下参考条目只有标题和简介。叶子节点的 knowledge_item_ids 可引用与小节相关的条目，且只能使用给出的 id。
%s

只输出 JSON，格式为 {"outline":[{"title":"概述","description":"本章范围","children":[{"title":"项目概况","description":"说明项目名称、地点及建设目标","knowledge_item_ids":[]}]}]}。
`, projectJSON, analysis, outlineTemplates[cfg.Template], cfg.TargetWords, references)
	spec.MaxTokens = min(max(spec.Model.ContextLengthLimit/4, 1500), 12000)
	result, err := svc.RunTextTask(ctx, spec)
	if err != nil {
		return Outline{}, err
	}

	outline, err := parseOutlineResult(result.Text, knowledge)
	if err != nil {
		return Outline{}, err
	}
	outline.ProjectName = projectName
	outline.ProjectOverview = textutil.Truncate(analysis, 400)
	return outline, nil
}

func parseOutlineResult(text string, knowledge []KnowledgeItem) (Outline, error) {
	var outline Outline
	if err := json.Unmarshal([]byte(textutil.StripCodeFence(text)), &outline); err != nil {
		return Outline{}, fmt.Errorf("报告目录不是有效 JSON：%w", err)
	}
	if len(outline.Nodes) == 0 {
		return Outline{}, errors.New("模型未生成可用的报告目录")
	}
	allowed := map[string]bool{}
	for _, item := range knowledge {
		allowed[item.ID] = true
	}
	if err := assignOutlineIDs(outline.Nodes, allowed, "", 1); err != nil {
		return Outline{}, err
	}
	return outline, nil
}

func assignOutlineIDs(nodes []OutlineNode, allowed map[string]bool, parent string, level int) error {
	if len(nodes) == 0 {
		return nil
	}
	if level > 3 {
		return errors.New("报告目录超过三级")
	}
	for i := range nodes {
		node := &nodes[i]
		node.Title = strings.TrimSpace(node.Title)
		node.Description = strings.TrimSpace(node.Description)
		if node.Title == "" || node.Description == "" {
			return errors.New("报告目录节点缺少标题或说明")
		}
		node.ID = fmt.Sprint(i + 1)
		if parent != "" {
			node.ID = parent + "." + node.ID
		}
		if len(node.Children) != 0 {
			node.KnowledgeIDs = nil
			if err := assignOutlineIDs(node.Children, allowed, node.ID, level+1); err != nil {
				return err
			}
			continue
		}
		valid := node.KnowledgeIDs[:0]
		seen := map[string]bool{}
		for _, id := range node.KnowledgeIDs {
			if allowed[id] && !seen[id] {
				valid = append(valid, id)
				seen[id] = true
			}
		}
		node.KnowledgeIDs = valid
	}
	return nil
}
