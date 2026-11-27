package businesstemplate

import (
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestEditBusinessTableOmittedColumns(t *testing.T) {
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

	const document = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>商务应答</w:t></w:r></w:p>
<w:tbl><w:tblPr><w:tblW w:w="7000" w:type="dxa"/><w:tblLayout w:type="fixed"/></w:tblPr>
<w:tblGrid><w:gridCol w:w="1000"/><w:gridCol w:w="1500"/><w:gridCol w:w="2000"/><w:gridCol w:w="2500"/></w:tblGrid>
<w:tr><w:trPr><w:tblHeader/></w:trPr>
<w:tc><w:p><w:r><w:t>编号</w:t></w:r></w:p></w:tc>
<w:tc><w:p><w:r><w:t>项目</w:t></w:r></w:p></w:tc>
<w:tc><w:p><w:bookmarkStart w:id="9" w:name="Bidder" w:colFirst="2" w:colLast="3"/><w:r><w:t>投标人</w:t></w:r><w:bookmarkEnd w:id="9"/></w:p></w:tc>
<w:tc><w:p><w:r><w:t>材料</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:trPr><w:gridBefore w:val="2"/><w:wBefore w:w="2250" w:type="dxa"/></w:trPr>
<w:tc><w:p><w:sdt><w:sdtPr><w:lock w:val="sdtLocked"/><w:id w:val="159"/><w:tag w:val="yibiao:field:f0001"/><w:text/></w:sdtPr><w:sdtContent><w:r><w:t>待填写</w:t></w:r></w:sdtContent></w:sdt></w:p></w:tc>
<w:tc><w:p><w:r><w:t>身份证明</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:trPr><w:gridAfter w:val="2"/><w:wAfter w:w="2500" w:type="pct"/></w:trPr>
<w:tc><w:p><w:r><w:t>一</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>投标服务</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:trPr><w:gridBefore w:val="1"/><w:gridAfter w:val="1"/><w:wBefore w:w="1000" w:type="dxa"/><w:wAfter w:w="2500" w:type="dxa"/></w:trPr>
<w:tc><w:p><w:r><w:t>补充项目</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>固定说明</w:t></w:r></w:p></w:tc></w:tr>
</w:tbl><w:p><w:fldSimple w:instr="REF Bidder"><w:r><w:t>投标人</w:t></w:r></w:fldSimple></w:p><w:sectPr/></w:body></w:document>`
	base := packageCellEditFixture(t, document)
	fields := FieldSet{
		Version:  fieldsVersion,
		Chapters: []Chapter{{ID: "business", Title: "商务应答", StartBlock: 0, EndBlock: 3}},
		Fields:   []Field{{ID: "f0001", Name: "投标人", Kind: "text", TableID: "t1", Row: 2}},
	}
	insertLeading := ParagraphEdit{ChapterID: "business", Block: intPointer(1), Column: intPointer(0),
		Operation: "insert_column_after", ExpectedCells: []string{"编号", "", "一", ""}, Cells: []string{"索引", "", "甲", ""}}
	deleteLeading := ParagraphEdit{ChapterID: "business", Block: intPointer(1), Column: intPointer(0),
		Operation: "delete_column", ExpectedCells: insertLeading.ExpectedCells}
	insertTrailing := ParagraphEdit{ChapterID: "business", Block: intPointer(1), Column: intPointer(3),
		Operation: "insert_column_after", ExpectedCells: []string{"材料", "身份证明", "", ""}, Cells: []string{"新增备注", "原件", "", ""}}
	deleteTrailing := ParagraphEdit{ChapterID: "business", Block: intPointer(1), Column: intPointer(3),
		Operation: "delete_column", ExpectedCells: insertTrailing.ExpectedCells}

	for _, fixture := range []struct {
		name        string
		edit        ParagraphEdit
		markers     []string
		missing     string
		fieldColumn int
	}{
		{"insert leading", insertLeading, []string{`w:colFirst="3" w:colLast="4"`, `<w:gridBefore w:val="3"`,
			`<w:wBefore w:w="3150" w:type="dxa"`, `<w:wBefore w:w="2000" w:type="dxa"`, "索引", "甲"}, "", 3},
		{"delete leading", deleteLeading, []string{`w:colFirst="1" w:colLast="2"`, `<w:gridBefore w:val="1"`,
			`<w:wBefore w:w="1350" w:type="dxa"`}, `<w:wBefore w:w="1000" w:type="dxa"`, 1},
		{"insert trailing", insertTrailing, []string{`w:colFirst="2" w:colLast="3"`, `<w:gridAfter w:val="3"`,
			`<w:wAfter w:w="3889" w:type="pct"`, `<w:wAfter w:w="5000" w:type="dxa"`, "新增备注", "原件"}, "", 2},
		{"delete trailing", deleteTrailing, []string{`w:colFirst="2" w:colLast="2"`, `<w:gridAfter w:val="1"`,
			`<w:wAfter w:w="1111" w:type="pct"`}, `<w:wAfter w:w="2500" w:type="dxa"`, 2},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			output, updated, err := EditParagraphs(ctx, client, base, fields, []ParagraphEdit{fixture.edit})
			if err != nil {
				t.Fatal(err)
			}
			body := readDocumentXML(t, output)
			for _, marker := range append(fixture.markers, `w:instr="REF Bidder"`, `<w:bookmarkEnd w:id="9"`, "固定说明") {
				if !strings.Contains(body, marker) {
					t.Fatalf("missing %q in %s", marker, body)
				}
			}
			if updated.Chapters[0] != fields.Chapters[0] || updated.Fields[0].Row != 2 ||
				(fixture.missing != "" && strings.Contains(body, fixture.missing)) {
				t.Fatalf("adjacent layout or field location changed: %+v %s", updated, body)
			}
			layout, err := Layout(ctx, client, output, updated)
			if err != nil {
				t.Fatal(err)
			}
			var parsed struct {
				Blocks []ruleLayoutBlock `json:"blocks"`
			}
			if err := json.Unmarshal(layout, &parsed); err != nil {
				t.Fatal(err)
			}
			row := parsed.Blocks[1].Rows[1]
			if len(row.Cells) == 0 || row.Cells[0].Column != nil ||
				len(row.Cells) < 2 || row.Cells[1].Column == nil || *row.Cells[1].Column != fixture.fieldColumn {
				t.Fatalf("field grid position or leading gap missing: %s", layout)
			}
			filled, err := Fill(ctx, client, output, updated, map[string]string{"f0001": "测试投标人"})
			if err != nil || !strings.Contains(readDocumentXML(t, filled), "测试投标人") {
				t.Fatalf("could not fill the original control after grid edit: %v", err)
			}
		})
	}

	stale := insertLeading
	stale.ExpectedCells = []string{"编号", "占位格无原文", "一", ""}
	nonempty := insertTrailing
	nonempty.Cells = []string{"新增备注", "原件", "占位格无新值", ""}
	onlyCell := packageCellEditFixture(t, strings.Replace(document, `<w:gridAfter w:val="1"/><w:wBefore w:w="1000" w:type="dxa"/><w:wAfter w:w="2500" w:type="dxa"/></w:trPr>
<w:tc><w:p><w:r><w:t>补充项目</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>固定说明</w:t></w:r></w:p></w:tc>`,
		`<w:gridAfter w:val="2"/></w:trPr><w:tc><w:p><w:r><w:t>补充项目</w:t></w:r></w:p></w:tc>`, 1))
	for _, fixture := range []struct {
		base []byte
		edit ParagraphEdit
	}{
		{base, stale},
		{base, nonempty},
		{onlyCell, ParagraphEdit{ChapterID: "business", Block: intPointer(1), Column: intPointer(1),
			Operation: "delete_column", ExpectedCells: []string{"项目", "", "投标服务", "补充项目"}}},
	} {
		if candidate, _, err := EditParagraphs(ctx, client, fixture.base, fields, []ParagraphEdit{fixture.edit}); err == nil || len(candidate) != 0 {
			t.Fatalf("unsafe edit produced a candidate: %+v %v", fixture.edit, err)
		}
	}
}
