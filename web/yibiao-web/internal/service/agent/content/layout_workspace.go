package content

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

type LayoutWorkspace struct {
	root  *os.Root
	files map[string]string
}

func OpenLayoutWorkspace(workspace string, completed map[string]string) (*LayoutWorkspace, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	layout := &LayoutWorkspace{root: root, files: make(map[string]string)}
	if err := layout.loadSections(completed); err != nil {
		_ = root.Close()
		return nil, err
	}
	return layout, nil
}

func (w *LayoutWorkspace) loadSections(completed map[string]string) error {
	data, err := w.root.ReadFile(ManifestFile)
	if err != nil {
		return err
	}
	var manifest Manifest
	if err := json.Unmarshal(cleanJSON(data), &manifest); err != nil {
		return err
	}
	format := manifest.SectionBodyFormat()
	for _, section := range manifest.Generated {
		source, exists := completed[section.NodeID]
		if !exists || !strings.HasPrefix(source, openxml.RestrictedBodyPrefix) {
			continue
		}
		body, location, err := readSectionFileLocation(w.root, section, format)
		if err != nil {
			return err
		}
		location = filepath.Clean(location)
		if body.Content != source || !strings.HasPrefix(location, SectionsDir+string(filepath.Separator)) {
			return fmt.Errorf("格式自检章节路径或内容已变更：%s", section.Title)
		}
		w.files[section.NodeID] = location
	}
	return nil
}

func (w *LayoutWorkspace) Close() {
	_ = w.root.Close()
}

func (w *LayoutWorkspace) CanRepair(id string) bool {
	return w.files[id] != ""
}

const layoutCheckpointFile = ".layout-check.json"

func (w *LayoutWorkspace) LoadCheckpoint(value any) error {
	data, err := w.root.ReadFile(layoutCheckpointFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func (w *LayoutWorkspace) SaveCheckpoint(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return w.replace(layoutCheckpointFile, data)
}

// ReplaceSection is idempotent if a retry finds an already written repair.
func (w *LayoutWorkspace) ReplaceSection(id, beforeHash, after string) error {
	location := w.files[id]
	if location == "" {
		return fmt.Errorf("格式自检章节文件已变更：%s", id)
	}
	data, err := w.root.ReadFile(location)
	if err != nil {
		return err
	}
	previous, err := NormalizeSectionBody(BodyFormatHTML, string(data))
	if err != nil {
		return err
	}
	if previous.Content == after {
		return nil
	}
	if storage.HashBytes([]byte(previous.Content)) != beforeHash {
		return fmt.Errorf("格式自检章节在补写期间已变更：%s", id)
	}
	raw, ok := strings.CutPrefix(after, openxml.RestrictedBodyPrefix)
	if !ok {
		return fmt.Errorf("格式自检修复缺少正文格式标识：%s", id)
	}
	if _, err := openxml.ParseRestrictedBody(raw); err != nil {
		return err
	}
	return w.replace(location, []byte(raw))
}

func (w *LayoutWorkspace) replace(location string, data []byte) error {
	return replaceWorkspaceFile(w.root, location, data)
}

func replaceWorkspaceFile(root *os.Root, location string, data []byte) error {
	tmp := filepath.Join(filepath.Dir(location), ".layout-"+uuid.NewString())
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Rename(tmp, location)
}
