package globalfacts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const AdjustmentTaskType = "global-facts-adjustment"
const AdjustmentFile = "global-facts.adjusted.json"
const CurrentFactsFile = "global-facts.current.json"
const AdjustmentRequirementFile = "adjustment-request.md"

const AdjustmentPrompt = `用户要求调整已保存的全局事实。

1. 用 read 读取 global-facts.current.json 和 adjustment-request.md。按需要读取 tender.md 等工作区材料。
2. 以现有事实为准，只改变用户要求涉及的内容。保留其余字段、现有 id 和顺序。根据用户要求新增事实时分配唯一 id。引用材料中的具体内容，缺失信息用【待填写：说明】标注。
3. 使用 write 写入 global-facts.adjusted.json，根结构为 {"groups":[{"id":"...","title":"...","content":"..."}],"summary":"..."}。groups 是调整后的完整结果，不是差异，content 使用 Markdown。summary 用简体中文说明实际调整，不超过 200 字。
4. 写入结果后结束该阶段。`

type AdjustmentResult struct {
	Groups  []Group `json:"groups"`
	Summary string  `json:"summary"`
}

func ReadAdjustment(root *os.Root) (AdjustmentResult, error) {
	file, err := root.Open(AdjustmentFile)
	if err != nil {
		return AdjustmentResult{}, errors.New("AI 未写入全局事实调整结果")
	}
	defer file.Close()
	const maxBytes = 4 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return AdjustmentResult{}, errors.New("无法读取调整结果或结果超出大小限制")
	}
	var result AdjustmentResult
	if err := json.Unmarshal(data, &result); err != nil || len(result.Groups) == 0 {
		return AdjustmentResult{}, errors.New("调整结果缺少有效的全局事实列表")
	}
	ids := make(map[string]bool, len(result.Groups))
	for index, group := range result.Groups {
		if strings.TrimSpace(group.ID) == "" || strings.TrimSpace(group.Title) == "" ||
			strings.TrimSpace(group.Content) == "" || ids[group.ID] {
			return AdjustmentResult{}, fmt.Errorf("全局事实第 %d 项缺少有效字段或使用了重复编号", index+1)
		}
		ids[group.ID] = true
	}
	result.Summary = strings.TrimSpace(result.Summary)
	if result.Summary == "" {
		result.Summary = "全局事实已调整完成"
	} else if utf8.RuneCountInString(result.Summary) > 200 {
		result.Summary = string([]rune(result.Summary)[:200])
	}
	return result, nil
}
