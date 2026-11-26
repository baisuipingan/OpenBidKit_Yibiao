package outline

import (
	"fmt"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
)

const tenderWordBlocksFile = "tender-word-blocks.txt"
const tenderMarkdownLinesFile = "tender-markdown-lines.txt"

type MarkdownSource struct {
	SourceID string
	End      int
	Entries  []FormatSourceEntry
	Excluded map[int]bool
	Text     string
}

type formatMaterial struct {
	sources  FormatSources
	hashes   map[string]string
	excluded map[string]map[int]bool
	files    map[string][]byte
}

func newFormatMaterial(words []businesstemplate.WordSourceBlocks, lines []MarkdownSource) *formatMaterial {
	if len(words) == 0 && len(lines) == 0 {
		return nil
	}
	material := &formatMaterial{
		sources: make(FormatSources), hashes: make(map[string]string),
		excluded: make(map[string]map[int]bool),
		files:    make(map[string][]byte),
	}
	var text strings.Builder
	for _, word := range words {
		source := FormatSource{End: len(word.Blocks)}
		excluded := make(map[int]bool)
		fmt.Fprintf(&text, "\n来源 ID %s  文件 %s  块范围 [0, %d)\n", word.SourceID, word.FileName, source.End)
		for _, block := range word.Blocks {
			if block.Excluded {
				excluded[block.Index] = true
				continue
			}
			if block.Empty || strings.TrimSpace(block.Text) == "" {
				continue
			}
			source.Entries = append(source.Entries, FormatSourceEntry{Position: block.Index, Text: block.Text})
			fmt.Fprintf(&text, "%d [%s] %s\n", block.Index, block.Kind, strings.Join(strings.Fields(block.Text), " "))
		}
		material.sources[word.SourceID] = source
		material.hashes[word.SourceID] = word.ContentHash
		material.excluded[word.SourceID] = excluded
	}
	if len(words) != 0 {
		material.files[tenderWordBlocksFile] = []byte(text.String())
	}
	if len(lines) != 0 {
		var markdown strings.Builder
		for _, source := range lines {
			material.sources[source.SourceID] = FormatSource{Start: 1, End: source.End, Entries: source.Entries}
			material.excluded[source.SourceID] = source.Excluded
			markdown.WriteString(source.Text)
			markdown.WriteByte('\n')
		}
		material.files[tenderMarkdownLinesFile] = []byte(markdown.String())
	}
	return material
}

func (m *formatMaterial) attribute(items []*SelectionItem) error {
	for _, item := range items {
		if item.Source != nil {
			resolved, err := resolveFormatRange(item.Source, m.sources, "")
			if err != nil {
				return err
			}
			if m.excluded[resolved.Source][resolved.Start] {
				return fmt.Errorf("「%s」的原文起点 %d 不在当前标段", item.Title, resolved.Start)
			}
			resolved.ContentHash = m.hashes[resolved.Source]
			item.Source = &resolved
		}
		if err := m.attribute(item.Children); err != nil {
			return err
		}
	}
	return nil
}
