package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/agent/outline"
)

const outlineActivityMinInterval = 1500 * time.Millisecond

// outlineProgressTracker translates raw Agent events into monotonic stage and
// intra-stage progress updates for outline generation.
type outlineProgressTracker struct {
	mu          sync.Mutex
	now         func() time.Time
	stageID     string
	stageTitle  string
	stageBase   int
	stageCeil   int
	progress    int
	lastMessage string
	lastEmitAt  time.Time
}

func newOutlineProgressTracker() *outlineProgressTracker {
	return &outlineProgressTracker{now: time.Now}
}

func (p *outlineProgressTracker) consume(ev agent.TaskEvent) (progress int, message string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.now()
	switch ev.Type {
	case "stage_start":
		var stage struct {
			ID    string `json:"stageId"`
			Index int    `json:"stageIndex"`
			Count int    `json:"stageCount"`
		}
		if json.Unmarshal(ev.Data, &stage) != nil || stage.Count <= 0 {
			return 0, "", false
		}
		label := outline.StageTitle(stage.ID)
		if label == "" {
			return 0, "", false
		}
		base := 10 + 80*stage.Index/stage.Count
		ceil := min(96, 10+80*(stage.Index+1)/stage.Count-2)
		if ceil < base {
			ceil = base
		}
		p.stageID = stage.ID
		p.stageTitle = label
		p.stageBase = base
		p.stageCeil = ceil
		if base > p.progress {
			p.progress = base
		}
		p.lastMessage = label
		p.lastEmitAt = now
		return p.progress, label, true

	case "tool_start":
		if p.stageTitle == "" {
			return 0, "", false
		}
		detail, urgent := describeOutlineToolStart(ev.Data)
		if detail == "" {
			return 0, "", false
		}
		return p.advanceLocked(now, detail, urgent)

	case "turn_start":
		if p.stageTitle == "" {
			return 0, "", false
		}
		return p.advanceLocked(now, "AI 正在分析并组织结果", false)

	case "model_retry_start":
		if p.stageTitle == "" {
			return 0, "", false
		}
		return p.advanceLocked(now, "模型服务繁忙，正在重试", true)

	case "execution_retry":
		if p.stageTitle == "" {
			return 0, "", false
		}
		return p.advanceLocked(now, "当前阶段执行异常，正在自动重试", true)

	case "submission_retry":
		if p.stageTitle == "" {
			return 0, "", false
		}
		return p.advanceLocked(now, "正在根据校验意见修正目录结构", true)

	case "idle_timeout":
		if p.stageTitle == "" {
			return 0, "", false
		}
		return p.advanceLocked(now, "模型响应较慢，正在重新发起请求", true)

	case "compaction_start":
		if p.stageTitle == "" {
			return 0, "", false
		}
		return p.advanceLocked(now, "正在压缩上下文以继续生成", true)

	default:
		return 0, "", false
	}
}

func (p *outlineProgressTracker) advanceLocked(now time.Time, detail string, urgent bool) (int, string, bool) {
	msg := fmt.Sprintf("%s：%s", p.stageTitle, detail)
	if !urgent {
		if msg == p.lastMessage && now.Sub(p.lastEmitAt) < outlineActivityMinInterval*2 {
			return 0, "", false
		}
		if !p.lastEmitAt.IsZero() && now.Sub(p.lastEmitAt) < outlineActivityMinInterval {
			return 0, "", false
		}
	}
	if p.progress < p.stageCeil {
		p.progress++
	} else if msg == p.lastMessage && !urgent {
		return 0, "", false
	}
	p.lastMessage = msg
	p.lastEmitAt = now
	return p.progress, msg, true
}

func describeOutlineToolStart(raw json.RawMessage) (detail string, urgent bool) {
	var tool struct {
		ToolName string         `json:"toolName"`
		Args     map[string]any `json:"args"`
	}
	if json.Unmarshal(raw, &tool) != nil {
		return "", false
	}
	name := strings.ToLower(strings.TrimSpace(tool.ToolName))
	target := extractOutlineToolPath(tool.Args)
	base := path.Base(strings.ReplaceAll(target, "\\", "/"))

	switch name {
	case "read", "read_file":
		switch {
		case base == "评分办法与投标要求.md":
			return "正在读取已确认的评分办法与投标要求", false
		case base == "项目工程事实底账.md":
			return "正在读取工程事实底账", false
		case base == "tender.md":
			return "正在查阅招标文件原文", false
		case base == "score-analysis.md":
			return "正在读取技术评分分析", false
		case base == "outline-initial.json" || base == "outline-confirmed.json":
			return "正在读取一级目录结构", false
		case base == "outline-allocation.md":
			return "正在读取小节分配方案", false
		case base == "outline-expanded.json" || base == "outline-word-adjusted.json":
			return "正在复核展开目录", false
		case base == "original-plan.md":
			return "正在读取原方案文档", false
		case strings.Contains(strings.ReplaceAll(target, "\\", "/"), "knowledge/"):
			return "正在查阅参考知识库", false
		default:
			return "正在读取工作区资料", false
		}
	case "grep", "find", "ls", "list_files":
		return "正在定位招标文件关键条款", false
	case "bash":
		return "正在核对招标文件与工作区资料", false
	case "write", "write_file", "edit":
		switch base {
		case "score-analysis.md":
			return "正在写入技术评分分析", true
		case "outline-initial.json":
			return "正在写入一级目录草案", true
		case "outline-allocation.md":
			return "正在写入小节分配方案", true
		case "outline-expanded.json":
			return "正在写入各级子目录", true
		case "outline-word-adjusted.json":
			return "正在写入小节数量调整结果", true
		case "outline.json":
			return "正在写入最终标书目录", true
		default:
			return "正在写入阶段产物", false
		}
	default:
		return "", false
	}
}

func extractOutlineToolPath(args map[string]any) string {
	for _, key := range []string{"path", "file_path", "filePath", "file"} {
		if value, ok := args[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (t *Task) recordAndPublishOutlineEvent(tracker *outlineProgressTracker, ev agent.TaskEvent, tenantID, projectID, userID, tid string) {
	if tracker == nil {
		return
	}
	progress, message, ok := tracker.consume(ev)
	if !ok {
		return
	}
	tpTask, err := t.tpSvc.PersistOutlineGenerationProgress(context.Background(), tenantID, projectID, tid, message, progress)
	if err != nil {
		t.logger.Warn("保存目录进度失败", "task_id", tid, "error", err)
		return
	}
	if tpTask != nil {
		t.publishTask(tenantID, userID, projectID, map[string]any{
			"projectId":          projectID,
			"task":               tpTask,
			"technicalPlanPatch": map[string]any{"outlineGenerationTask": tpTask},
		})
	}
}
