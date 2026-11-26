package service

import (
	"archive/zip"
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/bidsection"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/docparse"
	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestWordScopeRetainsSelectedTableRows(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "标书.docx")
	tableFixture := func(value string, header bool) string {
		properties := ""
		if header {
			properties = "<w:trPr><w:tblHeader/></w:trPr>"
		}
		return "<w:tr>" + properties + "<w:tc><w:p><w:r><w:t>" + value + "</w:t></w:r></w:p></w:tc></w:tr>"
	}
	document := strings.ReplaceAll(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>甲标段资格表</w:t></w:r></w:p>
<w:p><w:r><w:t>乙标段资格表</w:t></w:r></w:p>
<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="2400"/></w:tblGrid>ROWS</w:tbl>
<w:sectPr/></w:body></w:document>`, "ROWS",
		tableFixture("共同表头", true)+tableFixture("共同表头", true)+
			tableFixture("甲标段专用", false)+tableFixture("乙标段专用", false))
	if err := os.WriteFile(path, wordOutlineFixtureDocument(t, document), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := docparse.ToMarkdown(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	markdown := strings.TrimSpace(result.Markdown)
	lots := []bidsection.Section{{ID: "甲"}, {ID: "乙"}}
	for line, value := range strings.Split(markdown, "\n") {
		for index := range lots {
			if strings.Contains(value, lots[index].ID+"标段") {
				lots[index].IncludeRanges = append(lots[index].IncludeRanges, bidsection.LineRange{
					StartLine: line + 1, EndLine: line + 1,
				})
			}
		}
	}
	for _, selected := range []int{0, 1, 0} {
		lot, other := lots[selected].ID, lots[1-selected].ID
		keep, err := bidsection.SourceLineMasks([]string{markdown}, lots, lot)
		if err != nil {
			t.Fatal(err)
		}
		blocks, rows := excludedWordContent(result.WordBlocks, keep[0])
		if !slices.Equal(blocks, []int{1 - selected}) || len(rows) != 1 || !slices.Equal(rows[2], []int{3 - selected}) {
			t.Fatalf("标段 %s content exclusion: blocks=%v, rows=%v", lot, blocks, rows)
		}
		binary := os.Getenv("OPENXML_BINARY")
		if binary == "" {
			continue
		}
		t.Run(lot, func(t *testing.T) {
			word, err := openxml.NewClient(t.Context(), openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
			if err != nil {
				t.Fatal(err)
			}
			defer word.Close()
			sources := []businesstemplate.WordSource{{
				SourceID: "source", FileName: filepath.Base(path), ContentHash: "fixture", Path: path,
				ExcludedBlocks: blocks, ExcludedTableRows: rows,
			}}
			projected, err := businesstemplate.ListWordBlocks(t.Context(), word, sources)
			if err != nil {
				t.Fatal(err)
			}
			block := projected[0].Blocks[2]
			if block.Excluded || !strings.Contains(block.Text, lot+"标段专用") ||
				strings.Contains(block.Text, other+"标段") || strings.Count(block.Text, "共同表头") != 2 {
				t.Fatalf("unexpected Word outline table: %+v", block)
			}
			data, _, err := businesstemplate.ExtractSources(t.Context(), word, sources, []businesstemplate.Chapter{{
				ID: "chapter", Title: lot + "标段资格表",
				SourceRange: &businesstemplate.SourceRange{
					SourceID: "source", ContentHash: "fixture", StartBlock: selected, EndBlock: 3,
				},
			}})
			if err != nil {
				t.Fatal(err)
			}
			archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatal(err)
			}
			stream, err := archive.Open("word/document.xml")
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			xml, err := io.ReadAll(stream)
			if err != nil {
				t.Fatal(err)
			}
			extracted := string(xml)
			if !strings.Contains(extracted, lot+"标段专用") || strings.Contains(extracted, other+"标段") ||
				strings.Count(extracted, "共同表头") != 2 || strings.Count(extracted, "<w:tblHeader") != 2 {
				t.Fatalf("unexpected selected Word table: %s", extracted)
			}
		})
	}
}
