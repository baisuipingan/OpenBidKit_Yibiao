package outline

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/google/uuid"
)

const AdjustmentTaskType = "outline-adjustment"
const CurrentOutlineFile = "outline.current.json"
const AdjustmentFile = "outline.adjusted.json"

const AdjustmentPrompt = `用户要求调整已保存的投标文件目录。

1. 读取 outline.current.json 和 adjustment-request.md。按需阅读 tender.md 等材料。
2. 以文件里的当前目录为基准，只修改用户要求涉及的节点。已有节点原样保留 id；新节点 id 写 null。不要修改或删除既有商务、人工、规则和页码、目录生成等非 AI 章节的处理方式和规则依据。
3. 目录最多六级。每个节点包含 title、description；父节点只设置 children，叶子节点设置 content_mode。技术正文使用 ai-generate。
4. 将完整目录写入 outline.adjusted.json，根结构为 {"outline":[{"id":null,"title":"标题","description":"说明","content_mode":"ai-generate"}],"summary":"..."}。summary 用简体中文说明实际调整，不超过 200 字。
5. 写入结果后结束该阶段。`

type AdjustmentNode struct {
	ID          string            `json:"id"`
	ClientID    string            `json:"client_id,omitempty"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	ContentMode string            `json:"content_mode,omitempty"`
	RuleBasis   string            `json:"rule_basis,omitempty"`
	ModeNote    string            `json:"content_mode_note,omitempty"`
	Children    []*AdjustmentNode `json:"children,omitempty"`
}

type AdjustmentResult struct {
	Outline []*AdjustmentNode `json:"outline"`
	Summary string            `json:"summary"`
}

func ReadAdjustment(root *os.Root, existing []*AdjustmentNode) (AdjustmentResult, error) {
	file, err := root.Open(AdjustmentFile)
	if err != nil {
		return AdjustmentResult{}, errors.New("AI 未写入目录调整结果")
	}
	defer file.Close()
	const maxBytes = 4 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return AdjustmentResult{}, errors.New("无法读取目录调整结果或结果超出大小限制")
	}
	var result AdjustmentResult
	if err := json.Unmarshal(data, &result); err != nil || len(result.Outline) == 0 {
		return AdjustmentResult{}, errors.New("调整结果缺少有效的目录结构")
	}
	if err := ValidateAdjustment(result.Outline, existing); err != nil {
		return AdjustmentResult{}, err
	}
	result.Summary = strings.TrimSpace(result.Summary)
	if result.Summary == "" {
		result.Summary = "目录已调整完成"
	} else if summary := []rune(result.Summary); len(summary) > 200 {
		result.Summary = string(summary[:200])
	}
	return result, nil
}

// ValidateAdjustment resolves new stable IDs and verifies references to existing nodes.
func ValidateAdjustment(nodes, existing []*AdjustmentNode) error {
	if len(nodes) == 0 {
		return errors.New("调整结果缺少有效的目录结构")
	}
	original := make(map[string]*AdjustmentNode)
	var remember func([]*AdjustmentNode)
	remember = func(nodes []*AdjustmentNode) {
		for _, node := range nodes {
			original[node.ID] = node
			remember(node.Children)
		}
	}
	remember(existing)
	seen := make(map[string]bool)
	if err := validateAdjustmentNodes(nodes, 1, original, seen); err != nil {
		return err
	}
	for id, node := range original {
		if isProtectedAdjustmentNode(node) && !seen[id] {
			return fmt.Errorf("调整结果缺少原有的必需章节 %s", node.Title)
		}
	}
	return nil
}

func validateAdjustmentNodes(nodes []*AdjustmentNode, level int, original map[string]*AdjustmentNode, seen map[string]bool) error {
	if level > 6 {
		return errors.New("调整后的目录超过六级")
	}
	for _, node := range nodes {
		if node == nil || strings.TrimSpace(node.Title) == "" {
			return errors.New("调整后的目录包含没有标题的章节")
		}
		node.Title = strings.TrimSpace(node.Title)
		switch {
		case node.ID == "":
			node.ID = uuid.NewString()
		case original[node.ID] == nil || seen[node.ID]:
			return fmt.Errorf("章节 %s 使用了未知或重复的编号，新章节应将 id 留空", node.Title)
		}
		seen[node.ID] = true
		if before := original[node.ID]; isProtectedAdjustmentNode(before) &&
			(node.ContentMode != before.ContentMode || node.RuleBasis != before.RuleBasis || len(node.Children) != 0) {
			return fmt.Errorf("章节 %s 的原有处理方式或规则依据必须保留", node.Title)
		}
		if len(node.Children) > 0 {
			if node.ContentMode != "" || node.RuleBasis != "" || node.ModeNote != "" {
				return fmt.Errorf("父章节 %s 不能指定正文处理方式", node.Title)
			}
			if err := validateAdjustmentNodes(node.Children, level+1, original, seen); err != nil {
				return err
			}
			continue
		}
		switch node.ContentMode {
		case "ai-generate", "template-fill", "directory-generate", "manual-fill":
			if node.RuleBasis != "" {
				return fmt.Errorf("章节 %s 只能在规则和页码模式设置规则依据", node.Title)
			}
		case "rule-page":
			switch node.RuleBasis {
			case "technical", "business", "both":
			default:
				return fmt.Errorf("规则和页码章节 %s 缺少有效依据", node.Title)
			}
		case "other":
			if strings.TrimSpace(node.ModeNote) == "" && original[node.ID] == nil {
				return fmt.Errorf("章节 %s 缺少特殊处理方式说明", node.Title)
			}
		default:
			return fmt.Errorf("章节 %s 的正文处理方式无效", node.Title)
		}
	}
	return nil
}

func isProtectedAdjustmentNode(node *AdjustmentNode) bool {
	return node != nil && len(node.Children) == 0 && node.ContentMode != "" && node.ContentMode != "ai-generate"
}
