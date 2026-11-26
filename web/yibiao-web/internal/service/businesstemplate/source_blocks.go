package businesstemplate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

// SourceRange names the original Word asset version and its half-open block interval.
type SourceRange struct {
	SourceID    string `json:"source_id"`
	ContentHash string `json:"content_hash"`
	StartBlock  int    `json:"start_block"`
	EndBlock    int    `json:"end_block"`
}

type WordSourceBlocks struct {
	SourceID    string      `json:"source_id"`
	FileName    string      `json:"file_name"`
	ContentHash string      `json:"content_hash"`
	Blocks      []WordBlock `json:"blocks"`
}

type WordBlock struct {
	Index        int    `json:"index"`
	Kind         string `json:"kind"`
	Heading      bool   `json:"heading"`
	OutlineLevel int    `json:"outline_level"`
	Empty        bool   `json:"empty"`
	PageBreak    bool   `json:"page_break"`
	SectionBreak bool   `json:"section_break"`
	Text         string `json:"text"`
	Excluded     bool   `json:"excluded,omitempty"`
}

// ListWordBlocks describes the same Word body coordinates used by exact chapter
// extraction, preserving empty blocks and selected-lot exclusions.
func ListWordBlocks(ctx context.Context, client *openxml.Client, sources []WordSource) ([]WordSourceBlocks, error) {
	if len(sources) == 0 {
		return nil, nil
	}
	work, err := newWorkspace()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(string(work))

	paths := make([]string, 0, len(sources))
	files := make(map[string]string, len(sources))
	sourceIndices := make(map[string]int, len(sources))
	excludedRows := make(map[string]map[int][]int)
	results := make([]WordSourceBlocks, len(sources))
	seenIDs := make(map[string]bool, len(sources))
	for index, source := range sources {
		if source.SourceID == "" || source.ContentHash == "" || source.Path == "" || seenIDs[source.SourceID] {
			return nil, errors.New("招标 Word 原件缺少有效编号或版本")
		}
		seenIDs[source.SourceID] = true
		name := fmt.Sprintf("source-%d.docx", index+1)
		remote := work.remote(name)
		paths = append(paths, remote)
		files[remote] = source.Path
		if len(source.ExcludedTableRows) > 0 {
			excludedRows[remote] = source.ExcludedTableRows
		}
		sourceIndices[name] = index
		results[index] = WordSourceBlocks{SourceID: source.SourceID, FileName: source.FileName, ContentHash: source.ContentHash}
	}

	const filename = "blocks.json"
	output := work.local(filename)
	if err := work.execute(ctx, client, map[string]any{
		"action": "list-blocks", "sources": paths, "excludedTableRows": excludedRows,
	}, openxml.ExecuteOptions{
		Files: files, CollectJobFiles: map[string]string{filename: output},
	}); err != nil {
		return nil, fmt.Errorf("读取招标 Word 原文块失败: %w", err)
	}
	var raw struct {
		Sources []struct {
			Path   string      `json:"path"`
			Blocks []WordBlock `json:"blocks"`
		} `json:"sources"`
	}
	if err := readJSON(output, &raw); err != nil {
		return nil, fmt.Errorf("读取招标 Word 原文块结果失败: %w", err)
	}
	for _, item := range raw.Sources {
		name := path.Base(strings.ReplaceAll(item.Path, "\\", "/"))
		index, ok := sourceIndices[name]
		if !ok {
			return nil, fmt.Errorf("Word 助手返回了未知或重复的原件：%s", item.Path)
		}
		delete(sourceIndices, name)
		excluded := make(map[int]bool, len(sources[index].ExcludedBlocks))
		for _, block := range sources[index].ExcludedBlocks {
			if block < 0 || block >= len(item.Blocks) {
				return nil, fmt.Errorf("招标 Word 原件无法对齐所选标段：%s", results[index].FileName)
			}
			excluded[block] = true
		}
		for i := range item.Blocks {
			if item.Blocks[i].Index != i {
				return nil, fmt.Errorf("Word 助手返回的原文块号不连续：%s", results[index].FileName)
			}
			item.Blocks[i].Excluded = excluded[i]
		}
		results[index].Blocks = item.Blocks
	}
	if len(sourceIndices) != 0 {
		return nil, errors.New("Word 助手未返回全部招标原件的原文块")
	}
	return results, nil
}
