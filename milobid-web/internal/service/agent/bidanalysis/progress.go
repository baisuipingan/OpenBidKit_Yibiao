package bidanalysis

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ItemProgress 是工作区扫描出的单个解析项进度。
type ItemProgress struct {
	ID      string
	Label   string
	Status  string // running | success
	Content string
}

// ProgressSnapshot 是招标分析运行中的增量进度快照。
type ProgressSnapshot struct {
	TaskID         string
	DoneCount      int
	TotalCount     int
	Progress       int
	ActiveItemID   string
	ActiveItemName string
	Message        string
	Completed      map[string]ItemProgress
}

// ScanWorkspaceProgress 扫描工作区已落盘的 items/* 文件，返回已完成项和计数。
func ScanWorkspaceProgress(workspaceDir string, items []Item) (map[string]ItemProgress, int) {
	completed := make(map[string]ItemProgress, len(items))
	if strings.TrimSpace(workspaceDir) == "" {
		return completed, 0
	}

	expectedByID := make(map[string]Item, len(items))
	done := 0
	for _, item := range items {
		expectedByID[item.ID] = item
		content, found, err := readItemResult(workspaceDir, item)
		if err != nil || !found {
			continue
		}
		normalized := normalizeScannedContent(item.Output, content)
		if normalized == "" {
			continue
		}
		completed[item.ID] = ItemProgress{
			ID:      item.ID,
			Label:   item.Label,
			Status:  "success",
			Content: normalized,
		}
		done++
	}

	// 兜底：扫描 items/ 目录下额外生成的文件（例如 Agent 直接用前端别名写入）。
	itemsDir := filepath.Join(workspaceDir, "items")
	entries, err := os.ReadDir(itemsDir)
	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(entry.Name()))
			if ext != ".md" && ext != ".json" {
				continue
			}
			id := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			if id == "" {
				continue
			}
			if _, exists := completed[id]; exists {
				continue
			}
			b, readErr := os.ReadFile(filepath.Join(itemsDir, entry.Name()))
			if readErr != nil {
				continue
			}
			output := "markdown"
			label := id
			if item, ok := expectedByID[id]; ok {
				output = item.Output
				label = item.Label
			} else if item, ok := LookupItem(id); ok {
				output = item.Output
				label = item.Label
			} else if ext == ".json" {
				output = "json"
			}
			normalized := normalizeScannedContent(output, string(b))
			if normalized == "" {
				continue
			}
			completed[id] = ItemProgress{
				ID:      id,
				Label:   label,
				Status:  "success",
				Content: normalized,
			}
		}
	}

	return completed, done
}

func normalizeScannedContent(output, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if output == "json" {
		cleaned := CleanJSON(trimmed)
		if json.Valid([]byte(cleaned)) {
			return cleaned
		}
	}
	return trimmed
}

func computeRunningProgress(done, total int, hasActivity bool) int {
	if total <= 0 {
		if hasActivity {
			return 5
		}
		return 0
	}
	if done <= 0 {
		if hasActivity {
			return 5
		}
		return 0
	}
	if done >= total {
		// 100% 留给任务结束并提交资产库后回写。
		return 95
	}
	p := done * 100 / total
	if p < 5 {
		return 5
	}
	if p > 95 {
		return 95
	}
	return p
}

func buildProgressMessage(done, total int, activeLabel, activityHint string) string {
	if activeLabel != "" {
		if done > 0 && total > 0 {
			return fmt.Sprintf("已完成 %d/%d 项，正在提取：%s", done, total, activeLabel)
		}
		return fmt.Sprintf("正在提取：%s", activeLabel)
	}
	if done > 0 && total > 0 {
		if done >= total {
			return fmt.Sprintf("已提取 %d/%d 项，正在汇总并校验结果...", done, total)
		}
		return fmt.Sprintf("已完成 %d/%d 项，正在继续解析...", done, total)
	}
	if activityHint != "" {
		return activityHint
	}
	return "正在读取招标文件并准备解析..."
}

func snapshotSignature(snap ProgressSnapshot) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|%d|%d|%s|%s|", snap.DoneCount, snap.TotalCount, snap.Progress, snap.ActiveItemID, snap.Message)
	keys := make([]string, 0, len(snap.Completed))
	for id := range snap.Completed {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		item := snap.Completed[id]
		_, _ = fmt.Fprintf(h, "%s:%s:%d;", id, item.Status, len(item.Content))
		_, _ = h.Write([]byte(item.Content))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// extractToolActivity 从 sidecar 的 tool_start 事件识别当前正在读取文件或写入哪个解析项。
func extractToolActivity(raw json.RawMessage, items []Item) (activeID, activeLabel, activityHint string, isFileWrite bool) {
	var ev struct {
		ToolName string         `json:"toolName"`
		Args     map[string]any `json:"args"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return "", "", "", false
	}

	tool := strings.ToLower(strings.TrimSpace(ev.ToolName))
	switch tool {
	case "write", "edit":
		pathVal := pickStringArg(ev.Args, "path", "file_path", "filePath", "target")
		if id, label := matchItemFromPath(pathVal, items); id != "" {
			return id, label, "", true
		}
		if strings.Contains(strings.ToLower(filepath.ToSlash(pathVal)), "summary.json") {
			return "", "", "正在汇总解析结果清单...", true
		}
		return "", "", "正在写入解析结果...", true
	case "read", "grep", "find", "ls":
		return "", "", "正在读取招标文件并定位关键条款...", false
	case "bash":
		return "", "", "正在检索和分析招标文件内容...", false
	default:
		return "", "", "", false
	}
}

func pickStringArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func matchItemFromPath(p string, items []Item) (string, string) {
	p = strings.TrimSpace(filepath.ToSlash(p))
	if p == "" {
		return "", ""
	}
	base := filepath.Base(p)
	ext := strings.ToLower(filepath.Ext(base))
	if ext != ".md" && ext != ".json" {
		return "", ""
	}
	id := strings.TrimSuffix(base, filepath.Ext(base))
	if id == "" || id == "summary" || id == "tender" {
		return "", ""
	}
	for _, item := range items {
		if item.ID == id {
			return item.ID, item.Label
		}
	}
	if item, ok := LookupItem(id); ok {
		return item.ID, item.Label
	}
	return "", ""
}
