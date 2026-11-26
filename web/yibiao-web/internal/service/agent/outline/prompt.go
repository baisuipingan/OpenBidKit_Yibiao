package outline

import (
	"encoding/json"
	"fmt"
	"github.com/patrick/yibiao-web/internal/service/textutil"
	"os"
	"path/filepath"
	"strings"
)

// BuildWorkspaceInstructions 构造工作区约定。
//
// 明确列出工具，避免 Agent 反复试探或去翻软件源码。
func BuildWorkspaceInstructions(toolDecls []any) string {
	var sb strings.Builder

	sb.WriteString("你是投标文件编写专家，当前任务是编制技术标目录。\n\n")

	sb.WriteString("## 当前工作区\n\n")
	sb.WriteString("- `tender.md`：招标文件（已就位，直接读）\n")
	sb.WriteString("- 阶段文件包含评分分析、初始目录、叶子分配、子目录及最终 `outline.json`\n\n")

	sb.WriteString("## 可用业务工具\n\n")
	if len(toolDecls) == 0 {
		sb.WriteString("（本会话未注册业务工具，用原生 read/write/bash 即可）\n")
	} else {
		for _, d := range toolDecls {
			b, err := json.Marshal(d)
			if err != nil {
				continue
			}
			var m struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			}
			if json.Unmarshal(b, &m) == nil && m.Name != "" {
				sb.WriteString(fmt.Sprintf("- `%s`：%s\n", m.Name, m.Description))
			}
		}
		sb.WriteString("\n需要这些能力时直接调用，不要先用 bash 去搜索工具是否存在。\n")
	}

	sb.WriteString("\n## 重要约束\n\n")
	sb.WriteString("1. **只操作当前工作区**，不要读取软件自身的源码或安装目录\n")
	sb.WriteString("2. 招标文件可能很长，先用 `bash` 看文件大小，再用 `grep` 定位关键词（如「评分」「技术分」）\n")
	sb.WriteString("3. 不要编造招标文件里没有的内容\n")
	sb.WriteString("4. 完成后不要输出总结，直接结束\n")

	return sb.String()
}

// readWorkspaceFile 读工作区文件。
func readWorkspaceFile(workspaceDir, name string) ([]byte, error) {
	root, err := os.OpenRoot(workspaceDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := root.ReadFile(filepath.FromSlash(name))
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败: %w", name, err)
	}
	return data, nil
}

// cleanJSON 清理可能被代码块包裹的 JSON。
func cleanJSON(data []byte) []byte {
	return []byte(textutil.StripCodeFence(string(data)))
}
