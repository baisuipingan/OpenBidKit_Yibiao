package businesstemplate

import (
	"archive/zip"
	"bytes"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestBusinessFillPreservesNestedTablesAndMergedRows(t *testing.T) {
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
	fields := FieldSet{Version: fieldsVersion, Fields: []Field{
		{ID: "outer", Name: "外表记录", Kind: "text", TableID: "outer", Row: 2},
		{ID: "inner-live", Name: "内表记录", Kind: "text", TableID: "inner", Row: 2},
		{ID: "inner-idle", Name: "内表记录", Kind: "text", TableID: "inner", Row: 3},
		{ID: "merged-start", Name: "纵向合并", Kind: "text", TableID: "vertical", Row: 2},
		{ID: "merged-stop", Name: "纵向合并", Kind: "text", TableID: "vertical", Row: 3},
		{ID: "section", Name: "加宽分组", Kind: "text", TableID: "horizontal", Row: 2},
		{ID: "short-row", Name: "首个记录", Kind: "text", TableID: "short", Row: 1},
		{ID: "short-row-2", Name: "第二记录", Kind: "text", TableID: "short", Row: 2},
	}}
	input := complexRowsFixture(t)
	idle := []string{"outer", "inner-idle", "merged-start", "merged-stop", "section", "short-row", "short-row-2"}
	t.Run("preserve merged cells and prune ordinary rows", func(t *testing.T) {
		filled, err := FillWithRules(ctx, client, input, fields, map[string]string{"inner-live": "内表已确认值"}, nil, nil, nil, idle)
		if err != nil {
			t.Fatal(err)
		}
		body := readDocumentXML(t, filled)
		for _, keep := range []string{
			"yibiao:field:outer", "yibiao:field:inner-live", "内表已确认值",
			"yibiao:field:merged-start", "yibiao:field:merged-stop", "yibiao:field:section",
		} {
			if !strings.Contains(body, keep) {
				t.Fatalf("filled Word dropped protected content %q: %s", keep, body)
			}
		}
		if strings.Contains(body, "yibiao:field:inner-idle") || strings.Count(body, "<w:tbl>") != 5 ||
			strings.Count(body, "<w:vMerge") != 2 || strings.Count(body, "<w:gridSpan") != 1 ||
			strings.Contains(body, "yibiao:field:short-row\"") || !strings.Contains(body, "yibiao:field:short-row-2") {
			t.Fatalf("unwanted nested or merged row changes: %s", body)
		}
	})
	t.Run("preserve all-idle nested table", func(t *testing.T) {
		filled, err := FillWithRules(ctx, client, input, fields, nil, nil, nil, nil, append(idle, "inner-live"))
		if err != nil {
			t.Fatal(err)
		}
		body := readDocumentXML(t, filled)
		if !strings.Contains(body, "yibiao:field:outer") || strings.Count(body, "<w:tbl>") != 5 {
			t.Fatalf("all-idle render removed the outer row hosting a nested table: %s", body)
		}
	})
}

func complexRowsFixture(t *testing.T) []byte {
	t.Helper()
	const openTable = `<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="2400"/><w:gridCol w:w="2400"/></w:tblGrid>`
	const openSingleColumnTable = `<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="4800"/></w:tblGrid>`
	cell := func(text string) string { return `<w:tc><w:p><w:r><w:t>` + text + `</w:t></w:r></w:p></w:tc>` }
	field := func(id string) string {
		return `<w:p><w:sdt><w:sdtPr><w:tag w:val="yibiao:field:` + id + `"/><w:text/></w:sdtPr><w:sdtContent><w:r><w:t>待填写</w:t></w:r></w:sdtContent></w:sdt></w:p>`
	}
	row := func(cells ...string) string { return `<w:tr>` + strings.Join(cells, "") + `</w:tr>` }
	fieldCell := func(id string) string { return `<w:tc>` + field(id) + `</w:tc>` }
	inner := openTable + row(cell(""), cell("")) + row(cell("1"), fieldCell("inner-live")) +
		row(cell("2"), fieldCell("inner-idle")) + `</w:tbl>`
	outer := openTable + row(cell("外表序号"), cell("外表内容")) +
		row(cell("1"), `<w:tc>`+field("outer")+inner+`<w:p/></w:tc>`) + `</w:tbl>`
	vertical := openTable + row(cell("分组"), cell("条目")) +
		row(`<w:tc><w:tcPr><w:vMerge w:val="restart"/></w:tcPr><w:p/></w:tc>`, fieldCell("merged-start")) +
		row(`<w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p/></w:tc>`, fieldCell("merged-stop")) + `</w:tbl>`
	horizontal := openTable + row(cell("分组"), cell("条目")) +
		row(`<w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr>`+field("section")+`</w:tc>`) + `</w:tbl>`
	short := openSingleColumnTable + row(fieldCell("short-row")) + row(fieldCell("short-row-2")) + `</w:tbl>`
	parts := map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels":         `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml": `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
			outer + vertical + horizontal + short + `<w:sectPr/></w:body></w:document>`,
	}
	var buffer bytes.Buffer
	doc := zip.NewWriter(&buffer)
	for name, data := range parts {
		part, err := doc.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(part, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := doc.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
