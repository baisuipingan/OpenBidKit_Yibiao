package businesstemplate

import (
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestEditBusinessVerticallyMergedRows(t *testing.T) {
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

	fields := FieldSet{Version: fieldsVersion,
		Chapters: []Chapter{{ID: "business", Title: "人员和职责", EndBlock: 1}},
		Fields:   []Field{{ID: "f0001", Name: "后续填报", Kind: "text", TableID: "t0", Row: 5}},
	}
	base := packageCellEditFixture(t, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="1200"/><w:gridCol w:w="1200"/><w:gridCol w:w="2000"/></w:tblGrid>
<w:tr><w:trPr><w:tblHeader/></w:trPr><w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>部门</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>职责</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:tcPr><w:gridSpan w:val="2"/><w:vMerge w:val="restart"/></w:tcPr><w:p><w:r><w:rPr><w:b/></w:rPr><w:t>服务小组</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>第一项</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:tcPr><w:gridSpan w:val="2"/><w:vMerge/></w:tcPr><w:p/></w:tc><w:tc><w:p><w:r><w:t>第二项</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:tcPr><w:gridSpan w:val="2"/><w:vMerge/></w:tcPr><w:p/></w:tc><w:tc><w:p><w:r><w:t>第三项</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>额外部门</w:t></w:r></w:p></w:tc><w:tc><w:p><w:sdt><w:sdtPr><w:id w:val="113"/><w:tag w:val="yibiao:field:f0001"/><w:text/></w:sdtPr><w:sdtContent><w:r><w:t>待填写</w:t></w:r></w:sdtContent></w:sdt></w:p></w:tc></w:tr>
</w:tbl><w:sectPr/></w:body></w:document>`)
	makeEdit := func(op string, row int, original []string, replacement []string) ParagraphEdit {
		return ParagraphEdit{ChapterID: "business", Block: intPointer(0), Operation: op,
			Row: intPointer(row), ExpectedCells: original, Cells: replacement}
	}
	for _, scenario := range []struct {
		name string
		edit ParagraphEdit
		row  int
		want string
		gone string
	}{
		{"insert_after_start", makeEdit("insert_row_after", 1, []string{"服务小组", "第一项"}, []string{"", "新增职责"}), 6, "新增职责", ""},
		{"insert_after_continuation", makeEdit("insert_row_after", 3, []string{"", "第三项"}, []string{"", "末尾新职责"}), 6, "末尾新职责", ""},
		{"delete_continuation", makeEdit("delete_row", 2, []string{"", "第二项"}, nil), 4, "第三项", "第二项"},
		{"promote_continuation", makeEdit("delete_row", 1, []string{"服务小组", "第一项"}, nil), 4, "第二项", "第一项"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			edited, updated, err := EditParagraphs(ctx, client, base, fields, []ParagraphEdit{scenario.edit})
			if err != nil {
				t.Fatal(err)
			}
			after := readDocumentXML(t, edited)
			if updated.Fields[0].Row != scenario.row || strings.Count(after, `w:val="restart"`) != 1 ||
				strings.Count(after, "服务小组") != 1 || !strings.Contains(after, "<w:b />") ||
				!strings.Contains(after, scenario.want) || (scenario.gone != "" && strings.Contains(after, scenario.gone)) {
				t.Fatalf("unexpected merge or shifted field: %+v %s", updated, after)
			}
			filled, err := Fill(ctx, client, edited, updated, map[string]string{"f0001": "已填写负责人"})
			if err != nil || !strings.Contains(readDocumentXML(t, filled), "已填写负责人") {
				t.Fatalf("field refill failed: %v", err)
			}
		})
	}

	invalid := makeEdit("insert_row_after", 1, []string{"服务小组", "第一项"}, []string{"不能覆盖合并区域", "新职责"})
	if edited, _, err := EditParagraphs(ctx, client, base, fields, []ParagraphEdit{invalid}); err == nil || len(edited) != 0 {
		t.Fatal("nonempty text in a merge continuation produced an edited file")
	}
}
