package content

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

const tableCleanupCheckpointFile = ".table-cleanup.json"

type TableCleanupProgress struct {
	Total     int
	Completed int
	Done      bool
}

type tableCleanupCheckpoint struct {
	Sections  []string `json:"sections"`
	Completed int      `json:"completed"`
}

// RunTableCleanup converts data tables in this task's HTML chapters. Each
// section is replaced atomically. A retry after replacement and before saving
// progress sees the converted section and advances the same checkpoint.
func RunTableCleanup(ctx context.Context, directory string, completed map[string]string, onProgress func(TableCleanupProgress) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	workspace, err := OpenLayoutWorkspace(directory, completed)
	if err != nil {
		return err
	}
	defer workspace.Close()

	var checkpoint tableCleanupCheckpoint
	raw, err := workspace.root.ReadFile(tableCleanupCheckpointFile)
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &checkpoint); err != nil {
			return fmt.Errorf("读取去表格进度失败：%w", err)
		}
	case os.IsNotExist(err):
		for id, source := range completed {
			if strings.HasPrefix(source, openxml.RestrictedBodyPrefix) && sectionHasDataTable(source) {
				checkpoint.Sections = append(checkpoint.Sections, id)
			}
		}
		sort.Strings(checkpoint.Sections)
		if err := checkpoint.save(workspace); err != nil {
			return err
		}
	default:
		return err
	}
	if checkpoint.Completed < 0 || checkpoint.Completed > len(checkpoint.Sections) {
		return fmt.Errorf("去表格小节进度无效")
	}
	targets := make(map[string]bool, len(checkpoint.Sections))
	for _, id := range checkpoint.Sections {
		if !workspace.CanRepair(id) || targets[id] {
			return fmt.Errorf("去表格缺少独立的小节文件：%s", id)
		}
		targets[id] = true
	}
	files := make(map[string]string, len(workspace.files))
	for id, file := range workspace.files {
		if other, exists := files[file]; exists && (targets[id] || targets[other]) {
			return fmt.Errorf("去表格小节 %s 与 %s 使用同一正文文件", id, other)
		}
		files[file] = id
	}

	publish := func() error {
		if onProgress == nil {
			return nil
		}
		return onProgress(TableCleanupProgress{
			Total: len(checkpoint.Sections), Completed: checkpoint.Completed,
			Done: checkpoint.Completed == len(checkpoint.Sections),
		})
	}
	if err := publish(); err != nil {
		return err
	}
	for _, id := range checkpoint.Sections[checkpoint.Completed:] {
		if err := ctx.Err(); err != nil {
			return err
		}
		source := completed[id]
		converted, changed, err := cleanSectionDataTables(source)
		if err != nil {
			return fmt.Errorf("转换小节 %s 的数据表格：%w", id, err)
		}
		if changed {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := workspace.ReplaceSection(id, storage.HashBytes([]byte(source)), converted); err != nil {
				return err
			}
		}
		checkpoint.Completed++
		if err := checkpoint.save(workspace); err != nil {
			return err
		}
		if err := publish(); err != nil {
			return err
		}
	}
	return nil
}

func sectionHasDataTable(source string) bool {
	// Inputs are already normalized by the content runner and have this prefix.
	raw := strings.TrimPrefix(source, openxml.RestrictedBodyPrefix)
	nodes, err := parseWordRepairFragment(raw)
	if err != nil {
		return false
	}
	for _, node := range nodes {
		if isDataTable(node) {
			return true
		}
	}
	return false
}

func (c tableCleanupCheckpoint) save(workspace *LayoutWorkspace) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return workspace.replace(tableCleanupCheckpointFile, data)
}
