package service

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/docparse"
	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestWordScopeWrappedAndMergedTableRows(t *testing.T) {
	const alpha = `<w:tr><w:tc><w:tcPr><w:vMerge w:val="restart"/></w:tcPr><w:p><w:r><w:t>alpha-private</w:t></w:r></w:p></w:tc></w:tr>`
	const beta = `<w:tr><w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p><w:r><w:t>beta-selected</w:t></w:r></w:p></w:tc></w:tr>`
	const nestedRow = `<w:tr><w:tc><w:tbl><w:tblPr/>` + beta + `</w:tbl><w:p/></w:tc></w:tr>`
	sdtWrap := func(rows string) string {
		return `<w:sdt><w:sdtPr><w:lock w:val="sdtLocked"/><w:tag w:val="row-beta"/></w:sdtPr><w:sdtContent>` +
			rows + `</w:sdtContent></w:sdt>`
	}
	customWrap := func(rows string) string {
		return `<w:customXml w:uri="urn:fixture" w:element="fixtureRow"><w:customXmlPr><w:attr w:name="source" w:val="metadata"/></w:customXmlPr>` +
			rows + `</w:customXml>`
	}
	tests := []struct {
		name, rows, wrapper string
		projectable         bool
		selectAlpha         bool
		keepWrapper         bool
		excludedRows        []int
		survivingRows       int
	}{
		{name: "direct merged cells", rows: alpha + beta, projectable: true},
		{name: "locked row control", rows: alpha + sdtWrap(beta), wrapper: "row-beta", projectable: true},
		{name: "custom XML row", rows: alpha + customWrap(beta), wrapper: "fixtureRow", projectable: true},
		{name: "remove locked row control", rows: alpha + sdtWrap(beta), wrapper: "row-beta", projectable: true, selectAlpha: true},
		{name: "remove custom XML row", rows: alpha + customWrap(beta), wrapper: "fixtureRow", projectable: true, selectAlpha: true},
		{name: "retain beta in multi-row control", rows: sdtWrap(alpha + beta), wrapper: "row-beta", projectable: true, keepWrapper: true},
		{name: "retain alpha in multi-row control", rows: sdtWrap(alpha + beta), wrapper: "row-beta", projectable: true, selectAlpha: true, keepWrapper: true},
		{name: "retain beta in multi-row custom XML", rows: customWrap(alpha + beta), wrapper: "fixtureRow", projectable: true, keepWrapper: true},
		{name: "retain alpha in multi-row custom XML", rows: customWrap(alpha + beta), wrapper: "fixtureRow", projectable: true, selectAlpha: true, keepWrapper: true},
		{name: "retain two merged rows in control", rows: sdtWrap(alpha + beta + beta), wrapper: "row-beta", projectable: true, keepWrapper: true, survivingRows: 2},
		{name: "drop empty multi-row control", rows: alpha + sdtWrap(beta+beta), wrapper: "row-beta", projectable: true, selectAlpha: true, excludedRows: []int{1, 2}},
		{name: "drop empty multi-row custom XML", rows: alpha + customWrap(beta+beta), wrapper: "fixtureRow", projectable: true, selectAlpha: true, excludedRows: []int{1, 2}},
		{name: "nested table", rows: alpha + nestedRow},
		{name: "nested table in row control", rows: alpha + sdtWrap(nestedRow)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bid.docx")
			body := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>Chapter</w:t></w:r></w:p><w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="2400"/></w:tblGrid>` +
				test.rows + `</w:tbl><w:sectPr/></w:body></w:document>`
			if err := os.WriteFile(path, wordOutlineFixtureDocument(t, body), 0600); err != nil {
				t.Fatal(err)
			}
			parsed, err := docparse.ToMarkdown(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			selected, other, excludedRow := "beta-selected", "alpha-private", 0
			if test.selectAlpha {
				selected, other, excludedRow = other, selected, 1
			}
			var keep []bool
			for _, line := range strings.Split(strings.TrimSpace(parsed.Markdown), "\n") {
				keep = append(keep, !strings.Contains(line, other))
			}
			excluded, rows := excludedWordContent(parsed.WordBlocks, keep)
			if !test.projectable {
				if !slices.Equal(excluded, []int{1}) || len(rows) != 0 {
					t.Fatalf("unsafe table should use block exclusion: %v %v", excluded, rows)
				}
				return
			}
			wantRows := test.excludedRows
			if wantRows == nil {
				wantRows = []int{excludedRow}
			}
			if len(excluded) != 0 || !slices.Equal(rows[1], wantRows) {
				t.Fatalf("wanted physical rows %v excluded: %v %v", wantRows, excluded, rows)
			}
			binary := os.Getenv("OPENXML_BINARY")
			if binary == "" {
				return
			}
			word, err := openxml.NewClient(t.Context(), openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
			if err != nil {
				t.Fatal(err)
			}
			defer word.Close()
			source := []businesstemplate.WordSource{{SourceID: "source", ContentHash: "fixture", Path: path, ExcludedTableRows: rows}}
			projection, err := businesstemplate.ListWordBlocks(t.Context(), word, source)
			if err != nil {
				t.Fatal(err)
			}
			survivors := max(1, test.survivingRows)
			wantText := strings.TrimSpace(strings.Repeat(selected+" ", survivors))
			if got := projection[0].Blocks[1].Text; got != wantText {
				t.Fatalf("unexpected table projection %q", got)
			}
			data, _, err := businesstemplate.ExtractSources(t.Context(), word, source, []businesstemplate.Chapter{{
				ID: "chapter", Title: "Chapter", StartBlock: 0, EndBlock: 2,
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
			extracted, err := io.ReadAll(stream)
			if err != nil {
				t.Fatal(err)
			}
			wrapperRetained := test.keepWrapper || (test.wrapper != "" && !test.selectAlpha)
			if bytes.Count(extracted, []byte(selected)) != survivors || bytes.Contains(extracted, []byte(other)) ||
				(test.wrapper != "" && bytes.Contains(extracted, []byte(test.wrapper)) != wrapperRetained) ||
				(test.wrapper == "row-beta" && bytes.Contains(extracted, []byte("sdtLocked")) != wrapperRetained) ||
				(test.wrapper == "fixtureRow" && bytes.Contains(extracted, []byte("metadata")) != wrapperRetained) {
				t.Fatalf("row wrapper or lot content changed: %s", extracted)
			}
			decoder := xml.NewDecoder(bytes.NewReader(extracted))
			merged := 0
			for {
				item, err := decoder.Token()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if start, ok := item.(xml.StartElement); ok && start.Name.Local == "vMerge" {
					merged++
					if merged == 1 && (len(start.Attr) != 1 || start.Attr[0].Name.Local != "val" || start.Attr[0].Value != "restart") {
						t.Fatalf("selected row did not restart its merge: %+v", start.Attr)
					}
					if merged > 1 && len(start.Attr) != 0 {
						t.Fatalf("selected continuation row did not continue its merge: %+v", start.Attr)
					}
				}
			}
			if merged != survivors {
				t.Fatalf("wanted %d remaining merged cells, saw %d", survivors, merged)
			}
		})
	}
}
