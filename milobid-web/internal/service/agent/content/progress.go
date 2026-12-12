package content

import (
	"encoding/json"
	"os"
	"strings"
)

// SectionProgress 是工作区扫描出的单节进度。
type SectionProgress struct {
	NodeID  string
	Title   string
	Status  string // pending | running | success | error
	Content string
	text    string
	Words   int
	Error   string
}

// ScanWorkspaceProgress 扫描工作区 manifest + sections，得到 UI 可用的小节进度。
//
// 优先读 manifest，缺失或未更新时，按预期文件名探测磁盘。
func ScanWorkspaceProgress(workspaceDir string, expected []Section) ([]SectionProgress, int) {
	return scanWorkspaceProgress(workspaceDir, expected, BodyFormatMarkdown)
}

func scanWorkspaceProgress(workspaceDir string, expected []Section, format BodyFormat) ([]SectionProgress, int) {
	byID := map[string]SectionProgress{}
	for _, s := range expected {
		byID[s.NodeID] = SectionProgress{
			NodeID: s.NodeID,
			Title:  s.Title,
			Status: "pending",
		}
	}

	root, err := os.OpenRoot(workspaceDir)
	if err != nil {
		return nil, 0
	}
	defer root.Close()
	if raw, err := root.ReadFile(ManifestFile); err == nil {
		var manifest Manifest
		if json.Unmarshal(cleanJSON(raw), &manifest) == nil {
			format = manifest.sectionBodyFormat(format)
			for _, item := range manifest.Generated {
				st := normalizeSectionStatus(item.Status)
				prog := SectionProgress{
					NodeID: item.NodeID,
					Title:  item.Title,
					Status: st,
					Error:  item.Error,
					Words:  item.Words,
				}
				if body, readErr := readSectionFile(root, item, format); readErr == nil {
					prog.Content = body.Content
					prog.text = body.Text
					if prog.Words <= 0 || format == BodyFormatHTML {
						prog.Words = body.Words
					}
					if strings.TrimSpace(body.Content) != "" && (st == "pending" || st == "success") {
						prog.Status = "success"
					} else if st == "success" {
						prog.Status = "pending"
					}
				} else if st == "success" {
					// manifest 说完成但文件不在：仍记 pending，避免虚报
					prog.Status = "pending"
				}
				if item.NodeID != "" {
					byID[item.NodeID] = prog
				}
			}
		}
	}

	// 兜底：按预期文件名扫磁盘（Agent 可能写了文件但未及时更新 manifest）
	for _, s := range expected {
		cur := byID[s.NodeID]
		if cur.Status == "success" || cur.Status == "running" || cur.Status == "error" {
			continue
		}
		file := expectedSectionFile(s, format, nil)
		body, err := readSectionFile(root, SectionState{NodeID: s.NodeID, File: file}, format)
		if err == nil && strings.TrimSpace(body.Content) != "" {
			cur.Content = body.Content
			cur.text = body.Text
			cur.Words = body.Words
			cur.Status = "success"
			byID[s.NodeID] = cur
		}
	}

	out := make([]SectionProgress, 0, len(expected))
	done := 0
	for _, s := range expected {
		p := byID[s.NodeID]
		if p.NodeID == "" {
			p = SectionProgress{NodeID: s.NodeID, Title: s.Title, Status: "pending"}
		}
		if p.Status == "success" {
			done++
		}
		out = append(out, p)
	}
	return out, done
}

// ProgressMap 把扫描结果转成 contentGenerationSections 形态。
func ProgressMap(items []SectionProgress) map[string]any {
	out := make(map[string]any, len(items))
	for _, item := range items {
		preview := SectionPreview(item.Content, item.text)
		entry := map[string]any{
			"id":      item.NodeID,
			"title":   item.Title,
			"status":  item.Status,
			"content": preview,
		}
		if item.Words > 0 {
			entry["words"] = item.Words
		}
		if item.Error != "" {
			entry["error"] = item.Error
		}
		out[item.NodeID] = entry
	}
	return out
}

func normalizeSectionStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "done", "success", "completed":
		return "success"
	case "error", "failed":
		return "error"
	case "running", "in_progress":
		return "running"
	default:
		return "pending"
	}
}
