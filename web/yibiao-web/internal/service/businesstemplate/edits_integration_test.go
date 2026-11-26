package businesstemplate

import (
	"archive/zip"
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestEditBusinessTableStaticCells(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("OPENXML_BINARY is required for the helper integration test")
	}
	ctx := t.Context()
	client, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	const chapterID = "business"
	fields := FieldSet{
		Version:  fieldsVersion,
		Chapters: []Chapter{{ID: chapterID, Title: "商务响应表", StartBlock: 0, EndBlock: 1}},
		Fields:   []Field{{ID: "f0001", Name: "联系人", Kind: "text", TableID: "t0", Row: 2}},
	}
	base := staticCellEditFixture(t)
	update := func(row, column int, expected, replacement string) ParagraphEdit {
		block := 0
		return ParagraphEdit{ChapterID: chapterID, Block: &block, Operation: "replace_cell", Row: &row, Column: &column,
			Expected: expected, Text: replacement}
	}
	bothAnchors := []ParagraphEdit{
		update(0, 0, "合并标题", "更新后的合并标题"),
		update(1, 0, "纵向分组", "更新后的纵向分组"),
		update(2, 1, "原文字", "已核对的新文字"),
	}
	edited, updated, err := EditParagraphs(ctx, client, base, fields, bothAnchors)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Chapters[0].StartBlock != 0 || updated.Chapters[0].EndBlock != 1 || updated.Fields[0].Row != 2 {
		t.Fatalf("unchanged table layout shifted chapter or field coordinates: %+v", updated)
	}
	body := readDocumentXML(t, edited)
	for _, text := range []string{
		">更新后的合并标题</w:t>", ">更新后的纵向分组</w:t>", ">已核对的新文字</w:t>",
		`<w:gridSpan w:val="2"`, `<w:vMerge w:val="restart"`, "<w:vMerge />",
		"<w:bookmarkStart", `w:name="ProtectedRange"`, `<w:bookmarkEnd w:id="12"`,
		">受书签范围保护的文字</w:t>", "yibiao:field:f0001", "sdtLocked", "<w:b />",
	} {
		if !strings.Contains(body, text) {
			t.Fatalf("edited Word lost %q: %s", text, body)
		}
	}
	filled, err := Fill(ctx, client, edited, updated, map[string]string{"f0001": "更新后的联系人"})
	if err != nil {
		t.Fatal(err)
	}
	filledBody := readDocumentXML(t, filled)
	if !strings.Contains(filledBody, ">更新后的联系人</w:t>") ||
		!strings.Contains(filledBody, ">更新后的合并标题</w:t>") {
		t.Fatalf("business field or edited text missing after refilling: %s", filledBody)
	}

	for _, scenario := range []struct {
		name  string
		edits []ParagraphEdit
		error string
	}{
		{"stale original", []ParagraphEdit{bothAnchors[0], update(1, 0, "过时的分组", "替换")}, "expected"},
		{"duplicate position", []ParagraphEdit{bothAnchors[0], bothAnchors[0]}, "同一单元格"},
		{"covered horizontal column", []ParagraphEdit{update(0, 1, "合并标题", "替换")}, "网格列起点"},
		{"vertical merge continuation", []ParagraphEdit{update(2, 0, "", "替换")}, "起始单元格"},
		{"bookmarked range", []ParagraphEdit{update(3, 1, "受书签范围保护的文字", "替换")}, "书签范围"},
		{"protected field", []ParagraphEdit{update(1, 1, "待填写", "替换")}, "不能包含字段"},
		{"same table row operation", []ParagraphEdit{bothAnchors[0], {
			ChapterID: chapterID, Block: bothAnchors[0].Block, Row: bothAnchors[0].Row, Operation: "delete_row",
		}}, "只能单独提交"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			output, _, err := EditParagraphs(ctx, client, base, fields, scenario.edits)
			if err == nil || !strings.Contains(err.Error(), scenario.error) || len(output) != 0 {
				t.Fatalf("edit should return no candidate and %q, got %v", scenario.error, err)
			}
		})
	}
}

func staticCellEditFixture(t *testing.T) []byte {
	t.Helper()
	const doc = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="2400"/><w:gridCol w:w="2400"/><w:gridCol w:w="2400"/></w:tblGrid>
<w:tr><w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:rPr><w:b/></w:rPr><w:t>合并标题</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>右表头</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:tcPr><w:vMerge w:val="restart"/></w:tcPr><w:p><w:r><w:t>纵向分组</w:t></w:r></w:p></w:tc><w:tc><w:p><w:sdt><w:sdtPr><w:lock w:val="sdtLocked"/><w:id w:val="159"/><w:tag w:val="yibiao:field:f0001"/><w:text/></w:sdtPr><w:sdtContent><w:r><w:t>待填写</w:t></w:r></w:sdtContent></w:sdt></w:p></w:tc><w:tc><w:p/></w:tc></w:tr>
<w:tr><w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p/></w:tc><w:tc><w:p><w:r><w:t>原文字</w:t></w:r></w:p></w:tc><w:tc><w:p/></w:tc></w:tr>
<w:tr><w:tc><w:p><w:bookmarkStart w:id="12" w:name="ProtectedRange"/><w:r><w:t>书签开始</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>受书签范围保护的文字</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>书签结束</w:t></w:r><w:bookmarkEnd w:id="12"/></w:p></w:tc></w:tr>
</w:tbl><w:sectPr/></w:body></w:document>`
	parts := fstest.MapFS{
		"[Content_Types].xml": {Data: []byte(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`)},
		"_rels/.rels":         {Data: []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`)},
		"word/document.xml":   {Data: []byte(doc)},
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	if err := writer.AddFS(parts); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
