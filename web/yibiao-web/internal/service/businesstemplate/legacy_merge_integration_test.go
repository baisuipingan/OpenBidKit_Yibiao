package businesstemplate

import (
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestEditBusinessLegacyHorizontalMerges(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("OPENXML_BINARY is required for the helper integration test")
	}
	client, err := openxml.NewClient(t.Context(), openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	const document = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:tbl><w:tblPr><w:tblW w:w="6000" w:type="dxa"/></w:tblPr><w:tblGrid><w:gridCol w:w="2000"/><w:gridCol w:w="1800"/><w:gridCol w:w="2200"/></w:tblGrid>
<w:tr><w:trPr><w:tblHeader/></w:trPr>
<w:tc><w:tcPr><w:tcW w:w="2000" w:type="dxa"/><w:hMerge w:val="restart"/></w:tcPr><w:p><w:r><w:t>工作项目</w:t></w:r></w:p></w:tc>
<w:tc><w:tcPr><w:tcW w:w="1800" w:type="dxa"/><w:hMerge/></w:tcPr><w:p><w:r><w:t>详细分类</w:t></w:r></w:p></w:tc>
<w:tc><w:p><w:bookmarkStart w:id="7" w:name="Summary" w:colFirst="2" w:colLast="2"/><w:r><w:t>说明</w:t></w:r><w:bookmarkEnd w:id="7"/></w:p></w:tc></w:tr>
<w:tr>
<w:tc><w:tcPr><w:tcW w:w="2000" w:type="dxa"/><w:hMerge w:val="restart"/>
<w:tcBorders><w:left w:val="single" w:sz="8"/><w:right w:val="dashed" w:sz="4"/></w:tcBorders></w:tcPr><w:p><w:r><w:t>巡检项目</w:t></w:r></w:p></w:tc>
<w:tc><w:tcPr><w:tcW w:w="1800" w:type="dxa"/><w:hMerge w:val="continue"/>
<w:tcBorders><w:right w:val="double" w:sz="12"/></w:tcBorders></w:tcPr><w:p/></w:tc>
<w:tc><w:p><w:r><w:t>每日记录</w:t></w:r></w:p></w:tc></w:tr>
<w:tr>
<w:tc><w:tcPr><w:hMerge w:val="restart"/></w:tcPr><w:p><w:sdt><w:sdtPr><w:id w:val="177"/><w:tag w:val="yibiao:field:f0001"/><w:text/></w:sdtPr><w:sdtContent><w:r><w:t>待填写</w:t></w:r></w:sdtContent></w:sdt></w:p></w:tc>
<w:tc><w:tcPr><w:hMerge/></w:tcPr><w:p/></w:tc>
<w:tc><w:p><w:fldSimple w:instr="REF Summary"><w:r><w:t>说明</w:t></w:r></w:fldSimple></w:p></w:tc></w:tr>
</w:tbl><w:sectPr/></w:body></w:document>`
	base := packageCellEditFixture(t, document)
	fields := FieldSet{Version: fieldsVersion,
		Chapters: []Chapter{{ID: "business", Title: "巡检清单", EndBlock: 1}},
		Fields:   []Field{{ID: "f0001", Name: "巡检负责人", Kind: "text", TableID: "t0", Row: 3}},
	}

	verifyFill := func(t *testing.T, input []byte, manifest FieldSet, row int) {
		t.Helper()
		if manifest.Fields[0].Row != row {
			t.Fatalf("field row=%d, want %d", manifest.Fields[0].Row, row)
		}
		filled, err := Fill(t.Context(), client, input, manifest, map[string]string{"f0001": "测试负责人"})
		if err != nil {
			t.Fatal(err)
		}
		body := readDocumentXML(t, filled)
		for _, value := range []string{"测试负责人", "详细分类", `w:name="Summary"`, `w:instr="REF Summary"`} {
			if !strings.Contains(body, value) {
				t.Fatalf("missing %q in filled DOCX: %s", value, body)
			}
		}
	}
	t.Run("layout", func(t *testing.T) {
		layout, err := Layout(t.Context(), client, base, fields)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(layout), `"column":0,"col_span":2`) != 3 || strings.Contains(string(layout), `"column":1`) ||
			!strings.Contains(string(layout), "详细分类") {
			t.Fatalf("legacy group was split or lost visible text: %s", layout)
		}
	})
	for _, operation := range []struct {
		op          string
		span        string
		width       string
		bookmark    string
		newContents []string
	}{
		{"insert_column_after", `<w:gridSpan w:val="3"`, `<w:tcW w:w="5800" w:type="dxa"`, `w:colFirst="3" w:colLast="3"`, []string{"", "", ""}},
		{"delete_column", "<w:gridSpan ", `<w:tcW w:w="1800" w:type="dxa"`, `w:colFirst="1" w:colLast="1"`, nil},
	} {
		t.Run(operation.op, func(t *testing.T) {
			edit := ParagraphEdit{ChapterID: "business", Block: intPointer(0), Column: intPointer(0),
				Operation: operation.op, ExpectedCells: []string{"工作项目详细分类", "巡检项目", "待填写"}, Cells: operation.newContents}
			result, manifest, err := EditParagraphs(t.Context(), client, base, fields, []ParagraphEdit{edit})
			if err != nil {
				t.Fatal(err)
			}
			body := readDocumentXML(t, result)
			spanCount := 3
			if operation.op == "delete_column" {
				spanCount = 0
			}
			if strings.Contains(body, "<w:hMerge") || strings.Count(body, operation.span) != spanCount ||
				strings.Count(body, operation.width) != 2 || !strings.Contains(body, operation.bookmark) ||
				!strings.Contains(body, `w:val="double"`) || strings.Contains(body, `w:val="dashed"`) {
				t.Fatalf("incorrect legacy merge width, border or bookmark: %s", body)
			}
			verifyFill(t, result, manifest, 3)
		})
	}
	t.Run("insert_row_after", func(t *testing.T) {
		edit := ParagraphEdit{ChapterID: "business", Block: intPointer(0), Row: intPointer(1), Operation: "insert_row_after",
			ExpectedCells: []string{"巡检项目", "每日记录"}, Cells: []string{"新增项目", "新增说明"}}
		result, manifest, err := EditParagraphs(t.Context(), client, base, fields, []ParagraphEdit{edit})
		if err != nil {
			t.Fatal(err)
		}
		body := readDocumentXML(t, result)
		if strings.Count(body, "<w:hMerge") != 4 || strings.Count(body, `<w:gridSpan w:val="2"`) != 2 ||
			!strings.Contains(body, "新增项目") {
			t.Fatalf("new row did not retain the legacy horizontal span: %s", body)
		}
		verifyFill(t, result, manifest, 4)
	})
	t.Run("continuation_bookmark", func(t *testing.T) {
		unsafeDoc := strings.Replace(document, `<w:r><w:t>详细分类</w:t></w:r>`,
			`<w:bookmarkStart w:id="8" w:name="Continuation"/><w:r><w:t>详细分类</w:t></w:r><w:bookmarkEnd w:id="8"/>`, 1)
		unsafe := packageCellEditFixture(t, unsafeDoc)
		edit := ParagraphEdit{ChapterID: "business", Block: intPointer(0), Column: intPointer(0), Operation: "delete_column",
			ExpectedCells: []string{"工作项目详细分类", "巡检项目", "待填写"}}
		if candidate, _, err := EditParagraphs(t.Context(), client, unsafe, fields, []ParagraphEdit{edit}); err == nil || len(candidate) != 0 {
			t.Fatal("a protected continuation produced an edited DOCX")
		}
		edit = ParagraphEdit{ChapterID: "business", Block: intPointer(0), Row: intPointer(1), Operation: "insert_row_after",
			ExpectedCells: []string{"巡检项目", "每日记录"}, Cells: []string{"新增项目", "新增说明"}}
		result, manifest, err := EditParagraphs(t.Context(), client, unsafe, fields, []ParagraphEdit{edit})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(readDocumentXML(t, result), `w:name="Continuation"`) {
			t.Fatal("unrelated legacy continuation lost its bookmark")
		}
		verifyFill(t, result, manifest, 4)
	})
}
