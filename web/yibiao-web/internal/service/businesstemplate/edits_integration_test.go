package businesstemplate

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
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

func TestEditBusinessOuterTableRows(t *testing.T) {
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

	fields := FieldSet{
		Version:  fieldsVersion,
		Chapters: []Chapter{{ID: "business", Title: "商务人员表", StartBlock: 0, EndBlock: 1}},
		Fields:   []Field{{ID: "f0001", Name: "人员姓名", Kind: "text", TableID: "t0", Row: 3}},
	}
	base := packageCellEditFixture(t, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="2400"/><w:gridCol w:w="1200"/><w:gridCol w:w="1200"/></w:tblGrid>
<w:tr><w:trPr><w:tblHeader/></w:trPr><w:tc><w:p><w:r><w:t>人员类别</w:t></w:r></w:p></w:tc><w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>职责</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:trPr><w:cantSplit/></w:trPr><w:tc><w:p><w:r><w:rPr><w:b/></w:rPr><w:t>样板人员</w:t></w:r></w:p></w:tc><w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>项目负责人</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p><w:r><w:t>原有人员</w:t></w:r></w:p></w:tc><w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:sdt><w:sdtPr><w:lock w:val="sdtLocked"/><w:id w:val="159"/><w:tag w:val="yibiao:field:f0001"/><w:text/></w:sdtPr><w:sdtContent><w:r><w:t>待填写</w:t></w:r></w:sdtContent></w:sdt></w:p></w:tc></w:tr>
</w:tbl><w:sectPr/></w:body></w:document>`)
	block := 0
	expected := []string{"样板人员", "项目负责人"}
	insert := ParagraphEdit{ChapterID: "business", Block: &block, Operation: "insert_row_after",
		Row: intPointer(1), ExpectedCells: expected, Cells: []string{"新增人员", "质量负责人"}}
	added, updated, err := EditParagraphs(ctx, client, base, fields, []ParagraphEdit{insert})
	if err != nil {
		t.Fatal(err)
	}
	body := readDocumentXML(t, added)
	if updated.Chapters[0] != fields.Chapters[0] || updated.Fields[0].Row != 4 ||
		strings.Count(body, "<w:tr>") != 4 || strings.Count(body, "新增人员") != 1 ||
		strings.Count(body, "质量负责人") != 1 ||
		strings.Index(body, "样板人员") > strings.Index(body, "新增人员") ||
		strings.Index(body, "新增人员") > strings.Index(body, "原有人员") ||
		!strings.Contains(body, "<w:cantSplit") ||
		!strings.Contains(body, `<w:rPr><w:b /></w:rPr><w:t xml:space="preserve">新增人员</w:t>`) {
		t.Fatalf("insert did not preserve the source row formatting and downstream field position: %+v %s", updated, body)
	}
	filled, err := Fill(ctx, client, added, updated, map[string]string{"f0001": "陈工"})
	if err != nil {
		t.Fatal(err)
	}
	if body := readDocumentXML(t, filled); !strings.Contains(body, "陈工") ||
		strings.Index(body, "新增人员") > strings.Index(body, "陈工") {
		t.Fatalf("following form field no longer maps to its original row after insertion: %s", body)
	}

	remove := ParagraphEdit{ChapterID: "business", Block: &block, Operation: "delete_row", Row: intPointer(1), ExpectedCells: expected}
	removed, updated, err := EditParagraphs(ctx, client, base, fields, []ParagraphEdit{remove})
	if err != nil {
		t.Fatal(err)
	}
	body = readDocumentXML(t, removed)
	if updated.Fields[0].Row != 2 || strings.Count(body, "<w:tr>") != 2 ||
		strings.Contains(body, "样板人员") || !strings.Contains(body, "yibiao:field:f0001") ||
		!strings.Contains(body, "<w:tblHeader />") {
		t.Fatalf("delete removed the wrong row or shifted the field metadata incorrectly: %+v %s", updated, body)
	}
	filled, err = Fill(ctx, client, removed, updated, map[string]string{"f0001": "陈工"})
	if err != nil || !strings.Contains(readDocumentXML(t, filled), "陈工") {
		t.Fatalf("following form field could not refill after deletion: %v", err)
	}

	for _, edit := range []ParagraphEdit{
		{ChapterID: "business", Block: &block, Operation: "delete_row", Row: intPointer(0),
			ExpectedCells: []string{"人员类别", "职责"}},
		{ChapterID: "business", Block: &block, Operation: "delete_row", Row: intPointer(2),
			ExpectedCells: []string{"原有人员", "待填写"}},
		{ChapterID: "business", Block: &block, Operation: "delete_row", Row: intPointer(1),
			ExpectedCells: []string{"过期样板", "项目负责人"}},
	} {
		if result, _, err := EditParagraphs(ctx, client, base, fields, []ParagraphEdit{edit}); len(result) != 0 || err == nil {
			t.Fatalf("protected or stale row unexpectedly produced a candidate: err=%v", err)
		}
	}
}

func intPointer(value int) *int { return &value }

func TestEditBusinessNestedTableStaticCells(t *testing.T) {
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
		Chapters: []Chapter{{ID: chapterID, Title: "商务附件", StartBlock: 0, EndBlock: 1}},
		Fields:   []Field{{ID: "f0001", Name: "联系人", Kind: "text", TableID: "t1", Row: 1}},
	}
	base := nestedCellEditFixture(t)
	step := func(row, column, table int) NestedTablePathStep {
		return NestedTablePathStep{Row: &row, Column: &column, Table: &table}
	}
	update := func(row, column int, expected, replacement string, path ...NestedTablePathStep) ParagraphEdit {
		block := 0
		return ParagraphEdit{ChapterID: chapterID, Block: &block, Operation: "replace_cell", Row: &row, Column: &column,
			TablePath: path, Expected: expected, Text: replacement}
	}
	second := update(0, 1, "相同原文", "仅修改第二张内表", step(0, 0, 1))
	deep := update(0, 1, "相同原文", "仅修改最深层内表", step(0, 0, 1), step(0, 0, 0))
	edited, updated, err := EditParagraphs(ctx, client, base, fields, []ParagraphEdit{second, deep})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Chapters[0] != fields.Chapters[0] || updated.Fields[0].Row != fields.Fields[0].Row || updated.Fields[0].TableID != fields.Fields[0].TableID {
		t.Fatalf("cell edits shifted chapter or field coordinates: %+v", updated)
	}
	body := readDocumentXML(t, edited)
	for _, text := range []string{"yibiao:field:f0001", "sdtLocked", ">待填写</w:t>", `w:name="ProtectedNested"`, `<w:bookmarkEnd w:id="27"`, "<w:b />"} {
		if !strings.Contains(body, text) {
			t.Fatalf("nested cell edits lost %q: %s", text, body)
		}
	}
	type cell struct {
		Text   string `xml:"p>r>t"`
		Tables []struct {
			Cells []cell `xml:"tr>tc"`
		} `xml:"tbl"`
	}
	var output struct {
		Cells []cell `xml:"body>tbl>tr>tc"`
	}
	if err := xml.Unmarshal([]byte(body), &output); err != nil {
		t.Fatal(err)
	}
	outer := output.Cells
	if len(outer) != 3 || len(outer[0].Tables) != 2 || len(outer[2].Tables) != 1 {
		t.Fatalf("unexpected outer or nested table structure: %s", body)
	}
	firstCells, secondCells := outer[0].Tables[0].Cells, outer[0].Tables[1].Cells
	if len(firstCells) != 3 || len(secondCells) != 2 || len(secondCells[0].Tables) != 1 {
		t.Fatalf("unexpected inner table structure: %s", body)
	}
	deepCells, protectedCells := secondCells[0].Tables[0].Cells, outer[2].Tables[0].Cells
	if len(deepCells) != 2 || len(protectedCells) != 2 || outer[1].Text != "相同原文" || firstCells[1].Text != "相同原文" ||
		secondCells[1].Text != second.Text || deepCells[1].Text != deep.Text || protectedCells[1].Text != "相同原文" {
		t.Fatalf("edits did not resolve to the selected nested cells: %s", body)
	}

	for _, scenario := range []struct {
		name  string
		edits []ParagraphEdit
		error string
	}{
		{"duplicate target", []ParagraphEdit{second, second}, "同一单元格"},
		{"wrong child table ordinal", []ParagraphEdit{update(0, 1, "相同原文", "替换", step(0, 0, 2))}, "找不到内表路径"},
		{"protected parent range", []ParagraphEdit{second, update(0, 1, "相同原文", "替换", step(0, 2, 0))}, "该内表处于字段或书签范围内"},
		{"protected inner field", []ParagraphEdit{update(0, 2, "待填写", "替换", step(0, 0, 0))}, "不能包含字段"},
		{"stale target text", []ParagraphEdit{update(0, 1, "旧版本内容", "替换", step(0, 0, 1))}, "expected"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			output, _, err := EditParagraphs(ctx, client, base, fields, scenario.edits)
			if err == nil || !strings.Contains(err.Error(), scenario.error) || len(output) != 0 {
				t.Fatalf("edit should return no candidate and %q, got %v", scenario.error, err)
			}
		})
	}
}

func TestParagraphEditNestedTablePathJSON(t *testing.T) {
	const single = `{"chapter_id":"business","block":0,"op":"replace_cell","row":0,"column":1,"expected":"原文","text":"改文"`
	const step = `{"row":0,"column":0,"table":1}`
	for _, manifest := range []string{single + `}`, single + `,"table_path":[` + step + `]}`} {
		var edit ParagraphEdit
		if err := json.Unmarshal([]byte(manifest), &edit); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(edit)
		if err != nil {
			t.Fatal(err)
		}
		wantPath := strings.Contains(manifest, `"table_path"`)
		gotPath := bytes.Contains(encoded, []byte(`"table_path":[`+step+`]`))
		if gotPath != wantPath || (!wantPath && bytes.Contains(encoded, []byte(`"table_path"`))) {
			t.Fatalf("valid edit changed path on round trip: %s", encoded)
		}
	}
	for _, path := range []string{
		`,"table_path":null`, `,"table_path":[]`, `,"table_path":[null]`, `,"table_path":{}`, `,"table_path":[{}]`,
		`,"table_path":[{"row":0,"column":0}]`, `,"table_path":[{"row":-1,"column":0,"table":0}]`,
		`,"table_path":[{"row":0,"column":0,"table":0,"ordinal":1}]`, `,"tablePath":[` + step + `]`,
	} {
		var edit ParagraphEdit
		if err := json.Unmarshal([]byte(single+path+`}`), &edit); err == nil {
			t.Fatalf("invalid path decoded without an error: %s", path)
		}
	}
	for _, manifest := range []string{
		strings.Replace(single, `"op":"replace_cell"`, `"op":"delete"`, 1) + `,"table_path":[` + step + `]}`,
		strings.Replace(single, `"row":0,`, "", 1) + `,"table_path":[` + step + `]}`,
		`{"chapter_id":"business","block":0,"op":"delete_row","row":1,"column":0,"expected_cells":["原文"],"table_path":[` + step + `]}`,
		`{"chapter_id":"business","block":0,"op":"delete_row","row":1,"table_path":[` + step + `]}`,
	} {
		var edit ParagraphEdit
		if err := json.Unmarshal([]byte(manifest), &edit); err == nil {
			t.Fatalf("unexpectedly decoded an invalid nested edit: %s", manifest)
		}
	}
}

func TestEditBusinessNestedTableRows(t *testing.T) {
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
	const chapter = "business"
	const sourceRow = "样板甲"
	fields := FieldSet{Version: fieldsVersion,
		Chapters: []Chapter{{ID: chapter, Title: "商务附件", StartBlock: 0, EndBlock: 1}},
		Fields: []Field{
			{ID: "original", Name: "目标联系人", Kind: "text", TableID: "t-target", Row: 3},
			{ID: "sibling", Name: "相邻联系人", Kind: "text", TableID: "t-sibling", Row: 3},
		},
	}
	const grid = `<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="2400"/><w:gridCol w:w="2400"/></w:tblGrid>`
	cell := func(text string) string {
		return `<w:tc><w:p><w:r><w:rPr><w:b/></w:rPr><w:t>` + text + `</w:t></w:r></w:p></w:tc>`
	}
	fieldCell := func(id string, wordID int) string {
		return fmt.Sprintf(`<w:tc><w:p><w:sdt><w:sdtPr><w:alias w:val="姓名"/><w:lock w:val="sdtLocked"/><w:id w:val="%d"/><w:tag w:val="yibiao:field:%s"/><w:text/></w:sdtPr><w:sdtContent><w:r><w:t>待填写</w:t></w:r></w:sdtContent></w:sdt></w:p></w:tc>`, wordID, id)
	}
	row := func(left, right string) string { return `<w:tr>` + left + right + `</w:tr>` }
	common := row(cell("表头甲"), cell("表头乙")) + row(cell(sourceRow), cell("样板乙"))
	inner := func(id string, wordID int) string {
		return grid + common + row(cell("固定说明"), fieldCell(id, wordID)) + `</w:tbl>`
	}
	container := grid + row(`<w:tc>`+inner("original", 101)+`<w:p/></w:tc>`, cell("中层相邻")) + `</w:tbl>`
	protected := `<w:tc><w:p><w:bookmarkStart w:id="29" w:name="ReadOnlyTable"/></w:p>` + grid + common + `</w:tbl><w:p><w:bookmarkEnd w:id="29"/></w:p></w:tc>`
	base := packageCellEditFixture(t, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`+
		grid+row(`<w:tc>`+inner("sibling", 102)+`<w:p/>`+container+`<w:p/></w:tc>`, protected)+
		`</w:tbl><w:sectPr/></w:body></w:document>`)
	const path = `[{"row":0,"column":0,"table":1},{"row":0,"column":0,"table":0}]`
	decode := func(op string, index int, path, expected, cells string) ParagraphEdit {
		t.Helper()
		var edit ParagraphEdit
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"chapter_id":%q,"block":0,"op":%q,"row":%d,"table_path":%s,"expected_cells":%s%s}`, chapter, op, index, path, expected, cells)), &edit); err != nil {
			t.Fatal(err)
		}
		return edit
	}
	insert := decode("insert_row_after", 1, path, `["样板甲","样板乙"]`, `,"cells":["新增甲","新增乙"]`)
	edited, updated, err := EditParagraphs(ctx, client, base, fields, []ParagraphEdit{insert})
	if err != nil {
		t.Fatal(err)
	}
	want := fields.Fields[0]
	want.Row++
	if updated.Chapters[0] != fields.Chapters[0] || updated.Fields[0].Row != want.Row || updated.Fields[0].ID != want.ID ||
		updated.Fields[0].TableID != want.TableID || updated.Fields[1].Row != fields.Fields[1].Row {
		t.Fatalf("insert shifted unrelated coordinates or lost the target field: %+v", updated)
	}
	body := readDocumentXML(t, edited)
	for _, marker := range []string{"yibiao:field:original", "yibiao:field:sibling", "ReadOnlyTable", `<w:bookmarkEnd w:id="29"`, "sdtLocked", "<w:b />", "中层相邻"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("inner insertion lost %q: %s", marker, body)
		}
	}
	if strings.Count(body, "<w:tr>") != 11 || strings.Count(body, "新增甲") != 1 || strings.Count(body, sourceRow) != 3 ||
		strings.Index(body, "yibiao:field:sibling") >= strings.Index(body, "新增甲") || strings.Index(body, "新增甲") >= strings.Index(body, "yibiao:field:original") {
		t.Fatalf("wrong inner table or row edited: %s", body)
	}
	filled, err := Fill(ctx, client, edited, updated, map[string]string{"original": "内表新联系人", "sibling": "相邻联系人"})
	if err != nil {
		t.Fatal(err)
	}
	if body := readDocumentXML(t, filled); !strings.Contains(body, "内表新联系人") || !strings.Contains(body, "相邻联系人") {
		t.Fatalf("refill lost preserved field IDs: %s", body)
	}
	t.Log("inserted into a two-hop table, shifted only the later nested field, and refilled both fields by their original IDs")

	remove := decode("delete_row", 1, path, `["样板甲","样板乙"]`, "")
	deleted, changed, err := EditParagraphs(ctx, client, base, fields, []ParagraphEdit{remove})
	if err != nil {
		t.Fatal(err)
	}
	if body := readDocumentXML(t, deleted); changed.Fields[0].Row != 2 || changed.Fields[1].Row != 3 ||
		changed.Chapters[0] != fields.Chapters[0] || strings.Count(body, sourceRow) != 2 || strings.Count(body, "<w:tr>") != 9 ||
		!strings.Contains(body, "yibiao:field:original") {
		t.Fatalf("deletion did not remove only the inner target and shift its next field: %+v %s", changed, body)
	}
	t.Log("deleted the selected inner row while preserving sibling rows and chapter offsets")
	for _, item := range []struct {
		name, error string
		edits       []ParagraphEdit
	}{
		{"stale source", "expected_cells", []ParagraphEdit{decode("delete_row", 1, path, `["其他甲","样板乙"]`, "")}},
		{"protected ancestor", "书签范围", []ParagraphEdit{decode("delete_row", 1, `[{"row":0,"column":1,"table":0}]`, `["样板甲","样板乙"]`, "")}},
		{"header", "保留表头", []ParagraphEdit{decode("delete_row", 0, path, `["表头甲","表头乙"]`, "")}},
		{"field row", "不能包含字段", []ParagraphEdit{decode("delete_row", 2, path, `["固定说明","待填写"]`, "")}},
		{"same outer block", "只能单独提交", []ParagraphEdit{insert, remove}},
	} {
		t.Run(item.name, func(t *testing.T) {
			if data, _, err := EditParagraphs(ctx, client, base, fields, item.edits); len(data) != 0 || err == nil || !strings.Contains(err.Error(), item.error) {
				t.Fatalf("invalid edit should return no candidate and %q, got %v", item.error, err)
			}
		})
	}
	for _, item := range []struct {
		name string
		edit func(*Field)
	}{
		{"stale coordinate", func(field *Field) { field.Row++ }},
		{"repeat item", func(field *Field) { field.Entry = true }},
		{"rule field", func(field *Field) { field.FillBy = "rule" }},
	} {
		t.Run(item.name, func(t *testing.T) {
			staleFields := fields
			staleFields.Fields = append([]Field(nil), fields.Fields...)
			item.edit(&staleFields.Fields[0])
			if data, _, err := EditParagraphs(ctx, client, base, staleFields, []ParagraphEdit{insert}); len(data) != 0 || err == nil || !strings.Contains(err.Error(), "原行号或分组无法确认") {
				t.Fatalf("unverifiable field metadata returned a candidate: %v", err)
			}
		})
	}
}

func nestedCellEditFixture(t *testing.T) []byte {
	t.Helper()
	const opening = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`
	const same = `<w:tc><w:p><w:r><w:rPr><w:b/></w:rPr><w:t>相同原文</w:t></w:r></w:p></w:tc>`
	const tableTwo = `<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="1000"/><w:gridCol w:w="1000"/></w:tblGrid><w:tr>`
	const tableThree = `<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="2000"/><w:gridCol w:w="2000"/><w:gridCol w:w="2000"/></w:tblGrid><w:tr>`
	const tableEnd = `</w:tr></w:tbl>`
	const field = `<w:tc><w:p><w:sdt><w:sdtPr><w:lock w:val="sdtLocked"/><w:id w:val="159"/><w:tag w:val="yibiao:field:f0001"/><w:text/></w:sdtPr><w:sdtContent><w:r><w:t>待填写</w:t></w:r></w:sdtContent></w:sdt></w:p></w:tc>`
	const deep = tableTwo + `<w:tc><w:p><w:r><w:t>第三层</w:t></w:r></w:p></w:tc>` + same + tableEnd
	const first = tableThree + `<w:tc><w:p><w:r><w:t>第一张内表</w:t></w:r></w:p></w:tc>` + same + field + tableEnd
	const second = tableTwo + `<w:tc>` + deep + `<w:p/></w:tc>` + same + tableEnd
	const protected = `<w:tc><w:p><w:bookmarkStart w:id="27" w:name="ProtectedNested"/></w:p>` + tableTwo + `<w:tc><w:p/></w:tc>` + same + tableEnd + `<w:p><w:bookmarkEnd w:id="27"/></w:p></w:tc>`
	return packageCellEditFixture(t, opening+tableThree+`<w:tc>`+first+`<w:p><w:r><w:t>表格间段落</w:t></w:r></w:p>`+second+`<w:p/></w:tc>`+same+protected+tableEnd+`<w:sectPr/></w:body></w:document>`)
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
	return packageCellEditFixture(t, doc)
}

func packageCellEditFixture(t *testing.T, doc string) []byte {
	t.Helper()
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
