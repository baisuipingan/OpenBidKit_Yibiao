package content

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/patrick/yibiao-web/internal/service/storage"
)

const finalizationReadyFile = ".content-finalization-ready"

// ResumeScan 是从旧工作区扫描出的恢复信息。
type ResumeScan struct {
	// TaskID 旧任务 ID
	TaskID string
	// WorkspaceDir 工作区路径
	WorkspaceDir           string
	BodyFormat             BodyFormat
	OriginalPlanHash       string
	FinalizationReady      bool
	RestorationOutlineHash string
	Restoration            *OriginalRestorationStats
	originalRestoration    *validatedOriginalRestoration
	requireOriginalImages  bool
	SectionFiles           map[string]string
	// Completed 已完成的小节 nodeId 集合
	Completed map[string]bool
	// CompletedFiles 已完成的文件名（用于校验文件真的存在）
	CompletedFiles map[string]string
	// TotalWords 已完成小节的总字数
	TotalWords int
	// ManifestUpdatedAt 上次更新时间
	ManifestUpdatedAt time.Time
	// Pending 还没做的小节数
	Pending  int
	Sections []Section
}

// ScanResumeState reads the saved chapter list and verifies that completed text is still present.
func (r *Runner) ScanResumeState(workspaceDir string) (*ResumeScan, error) {
	root, err := os.OpenRoot(workspaceDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	raw, err := root.ReadFile(ManifestFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("没有进度文件")
		}
		return nil, fmt.Errorf("读取进度文件失败: %w", err)
	}

	var manifest Manifest
	if err := json.Unmarshal(cleanJSON(raw), &manifest); err != nil {
		return nil, fmt.Errorf("进度文件格式错误: %w", err)
	}

	originalHash := manifest.OriginalPlanHash
	originalPlan, readOriginalErr := root.ReadFile(originalPlanFile)
	if readOriginalErr == nil {
		actualHash := storage.HashBytes(originalPlan)
		if originalHash != "" && originalHash != actualHash {
			return nil, fmt.Errorf("原方案工作区副本已变更，请重新启动正文生成")
		}
		originalHash = actualHash
	} else if !os.IsNotExist(readOriginalErr) {
		return nil, fmt.Errorf("读取工作区原方案失败：%w", readOriginalErr)
	}

	scan := &ResumeScan{
		TaskID:           manifest.TaskID,
		OriginalPlanHash: originalHash,
		WorkspaceDir:     workspaceDir,
		BodyFormat:       manifest.sectionBodyFormat(BodyFormatMarkdown),
		SectionFiles:     make(map[string]string),
		Completed:        make(map[string]bool),
		CompletedFiles:   make(map[string]string),
	}
	if _, err := root.Stat(finalizationReadyFile); err == nil {
		scan.FinalizationReady = true
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("读取正文保存进度失败：%w", err)
	}

	if manifest.UpdatedAt != "" {
		if t, err := time.Parse(time.RFC3339, manifest.UpdatedAt); err == nil {
			scan.ManifestUpdatedAt = t
		}
	}

	for _, item := range manifest.Generated {
		if item.NodeID != "" {
			scan.Sections = append(scan.Sections, Section{NodeID: item.NodeID, Title: item.Title})
			scan.SectionFiles[item.NodeID] = item.File
		}
	}

	if len(originalPlan) > 0 {
		targets, outlineHash, err := readOriginalRestorationTargets(root)
		if err != nil {
			return nil, fmt.Errorf("读取原方案还原目录失败：%w", err)
		}
		scan.RestorationOutlineHash = outlineHash
		if outlineHash == "" {
			targets = scan.Sections
		}
		saved, err := loadOriginalRestoration(root, originalPlan, targets, outlineHash)
		if err == nil && hasSavedRestorationBody(root, saved) {
			scan.originalRestoration = saved
			scan.Restoration = &saved.Stats
		}
		scan.requireOriginalImages = len(originalImageReferences(string(originalPlan))) > 0
	}
	for _, item := range manifest.Generated {
		if item.NodeID == "" {
			continue
		}
		status := normalizeSectionStatus(item.Status)
		if status == "pending" || status == "success" {
			body, err := readSectionFile(root, item, scan.BodyFormat)
			if err == nil && strings.TrimSpace(body.Content) != "" &&
				(!scan.requireOriginalImages || verifyOriginalImagesInSection(item.NodeID, body.Content, scan.originalRestoration) == nil) {
				scan.Completed[item.NodeID] = true
				scan.CompletedFiles[item.NodeID] = item.File
				scan.TotalWords += body.Words
				continue
			}
		}
		scan.Pending++
	}

	return scan, nil
}

// WorkspaceProgress applies the original image checks used to choose completed work.
func (scan *ResumeScan) WorkspaceProgress(sections []Section) ([]SectionProgress, int) {
	items, done := scanWorkspaceProgress(scan.WorkspaceDir, sections, scan.BodyFormat)
	if scan.requireOriginalImages {
		done, _ = protectOriginalImageProgress(items, scan.originalRestoration)
	}
	return items, done
}

// FindResumableWorkspaces 在根目录下找出可恢复的工作区。
//
// 用途：服务重启后展示"有哪些任务可以接着做"。
//
// 排序：按 manifest 更新时间倒序（最近的在前面），
// 因为用户最可能想恢复刚中断的那个。
func FindResumableWorkspaces(rootDir string) ([]*ResumeScan, error) {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	out := make([]*ResumeScan, 0, len(entries))
	r := &Runner{}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		// 跳过内部目录（会话持久化等）
		if len(name) > 0 && name[0] == '_' {
			continue
		}

		dir := filepath.Join(rootDir, name)
		scan, err := r.ScanResumeState(dir)
		if err != nil {
			continue
		}

		// 一个都没完成的不算可恢复（等于从头做，没必要）
		if len(scan.Completed) == 0 {
			continue
		}

		if scan.TaskID == "" {
			scan.TaskID = name
		}
		out = append(out, scan)
	}

	// 最近更新的在前
	sort.Slice(out, func(i, j int) bool {
		return out[i].ManifestUpdatedAt.After(out[j].ManifestUpdatedAt)
	})

	return out, nil
}
