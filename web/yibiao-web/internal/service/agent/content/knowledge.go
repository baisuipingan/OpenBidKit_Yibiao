package content

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/storage"
)

const KnowledgeCatalogFile = "knowledge/index.json"
const knowledgeSnapshotFile = "knowledge-snapshot.json"

type KnowledgeSource struct {
	ID    string                 `json:"document_id"`
	Name  string                 `json:"name"`
	File  string                 `json:"file,omitempty"`
	Items []KnowledgeItemSummary `json:"items,omitempty"`
}

type KnowledgeItemSummary struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

type knowledgeSnapshot struct {
	FileHashes map[string]string         `json:"file_hashes,omitempty"`
	Chapters   map[string][]KnowledgeRef `json:"chapters,omitempty"`
}

func prepareKnowledgeSnapshot(opts StartOptions, pending []Section) (knowledgeSnapshot, error) {
	if opts.Resume == nil {
		saved := knowledgeSnapshot{FileHashes: make(map[string]string, len(opts.KnowledgeFiles))}
		for name, data := range opts.KnowledgeFiles {
			saved.FileHashes[name] = storage.HashBytes(data)
		}
		for _, section := range opts.Sections {
			if len(section.KnowledgeRefs) == 0 {
				continue
			}
			if saved.Chapters == nil {
				saved.Chapters = make(map[string][]KnowledgeRef)
			}
			saved.Chapters[section.NodeID] = section.KnowledgeRefs
		}
		return saved, nil
	}

	root, err := os.OpenRoot(opts.Resume.WorkspaceDir)
	if err != nil {
		return knowledgeSnapshot{}, err
	}
	defer root.Close()
	raw, err := root.ReadFile(knowledgeSnapshotFile)
	if os.IsNotExist(err) {
		if _, statErr := root.Stat("knowledge"); statErr == nil || !os.IsNotExist(statErr) {
			return knowledgeSnapshot{}, fmt.Errorf("原任务的知识库引用快照不可用，请重新启动正文生成")
		}
		return knowledgeSnapshot{}, nil // Older runs do not have a reference snapshot.
	}
	if err != nil {
		return knowledgeSnapshot{}, fmt.Errorf("读取原任务的知识库引用失败: %w", err)
	}
	var saved knowledgeSnapshot
	if err := json.Unmarshal(raw, &saved); err != nil {
		return knowledgeSnapshot{}, fmt.Errorf("读取原任务的知识库引用失败: %w", err)
	}
	for name, expected := range saved.FileHashes {
		if !strings.HasPrefix(name, "knowledge/") {
			return knowledgeSnapshot{}, fmt.Errorf("原任务的知识库资料路径无效，请重新启动正文生成")
		}
		data, err := root.ReadFile(name)
		if err != nil || storage.HashBytes(data) != expected {
			return knowledgeSnapshot{}, fmt.Errorf("原任务的知识库资料缺失或已变更，请重新启动正文生成")
		}
	}
	for i := range pending {
		pending[i].KnowledgeRefs = saved.Chapters[pending[i].NodeID]
	}
	return saved, nil
}
