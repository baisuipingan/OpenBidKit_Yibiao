package businesstemplate

import (
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestDeleteColumnManifest(t *testing.T) {
	const valid = `{"chapter_id":"business","block":1,"op":"delete_column","column":0,"expected_cells":["备注",""]}`
	for _, input := range []string{valid, strings.TrimSuffix(valid, "}") + `,"table_path":[{"row":0,"column":2,"table":0}]}`} {
		var edit ParagraphEdit
		if err := json.Unmarshal([]byte(input), &edit); err != nil || edit.Column == nil || *edit.Column != 0 {
			t.Fatalf("valid column deletion was rejected: %v", err)
		}
	}
	for _, input := range []string{
		strings.Replace(valid, `"column":0,`, "", 1),
		strings.Replace(valid, `"column":0`, `"row":0,"column":0`, 1),
		strings.Replace(valid, `["备注",""]`, `[]`, 1),
	} {
		var edit ParagraphEdit
		if err := json.Unmarshal([]byte(input), &edit); err == nil {
			t.Fatalf("invalid column deletion was accepted: %s", input)
		}
	}
}

func TestInsertColumnManifest(t *testing.T) {
	const valid = `{"chapter_id":"business","block":1,"op":"insert_column_after","column":0,"expected_cells":["项目","甲"],"cells":["编号","A-1"]}`
	for _, input := range []string{valid, strings.TrimSuffix(valid, "}") + `,"table_path":[{"row":0,"column":2,"table":0}]}`} {
		var edit ParagraphEdit
		if err := json.Unmarshal([]byte(input), &edit); err != nil || edit.Column == nil || *edit.Column != 0 {
			t.Fatalf("valid column insertion was rejected: %v", err)
		}
	}
	for _, input := range []string{
		strings.Replace(valid, `"column":0,`, "", 1),
		strings.Replace(valid, `"column":0`, `"row":0,"column":0`, 1),
		strings.Replace(valid, `,"cells":["编号","A-1"]`, "", 1),
		strings.Replace(valid, `"cells":["编号","A-1"]`, `"cells":["编号"]`, 1),
	} {
		var edit ParagraphEdit
		if err := json.Unmarshal([]byte(input), &edit); err == nil {
			t.Fatalf("invalid column insertion was accepted: %s", input)
		}
	}
}

func TestDeleteBusinessTableColumn(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("OPENXML_BINARY is required for the helper integration test")
	}
	client, err := openxml.NewClient(t.Context(), openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	const template = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>表前正文</w:t></w:r></w:p>
<w:tbl><w:tblPr><w:tblW w:w="7200" w:type="dxa"/></w:tblPr><w:tblGrid><w:gridCol w:w="2400"/><w:gridCol w:w="2400"/><w:gridCol w:w="2400"/></w:tblGrid>
<w:tr><w:trPr><w:tblHeader/></w:trPr><w:tc><w:p><w:r><w:t>服务项目</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>适用范围</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>备注</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p><w:r><w:rPr><w:b/></w:rPr><w:t>巡检</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>公共区域</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>内审备注</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p><w:r><w:t>维保</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>机房</w:t></w:r></w:p></w:tc><w:tc><w:p/></w:tc></w:tr>
</w:tbl><w:p><w:r><w:t>表后正文</w:t></w:r></w:p><w:sectPr/></w:body></w:document>`
	base := packageCellEditFixture(t, template)
	fields := FieldSet{Version: fieldsVersion, Chapters: []Chapter{{ID: "business", Title: "服务范围", StartBlock: 0, EndBlock: 3}}}
	edit := ParagraphEdit{ChapterID: "business", Block: intPointer(1), Operation: "delete_column", Column: intPointer(2), ExpectedCells: []string{"备注", "内审备注", ""}}
	output, updated, err := EditParagraphs(t.Context(), client, base, fields, []ParagraphEdit{edit})
	if err != nil {
		t.Fatal(err)
	}
	body := readDocumentXML(t, output)
	if updated.Chapters[0] != fields.Chapters[0] || strings.Count(body, "<w:gridCol ") != 2 ||
		strings.Count(body, "<w:tc>") != 6 || strings.Contains(body, "备注") || !strings.Contains(body, `w:w="4800"`) {
		t.Fatalf("incorrect table or chapter layout after deletion: %s", body)
	}
	for _, preserved := range []string{"表前正文", "服务项目", "适用范围", "巡检", "公共区域", "维保", "机房", "表后正文", "<w:tblHeader", "<w:b "} {
		if !strings.Contains(body, preserved) {
			t.Fatalf("deleted column changed adjacent content or formatting %q", preserved)
		}
	}
	stale := edit
	stale.ExpectedCells = []string{"备注", "过时内容", ""}
	protected := packageCellEditFixture(t, strings.Replace(template, "<w:r><w:t>备注</w:t></w:r>", `<w:bookmarkStart w:id="1" w:name="Keep"/><w:r><w:t>备注</w:t></w:r><w:bookmarkEnd w:id="1"/>`, 1))
	for _, fixture := range []struct {
		base []byte
		edit ParagraphEdit
	}{{base, stale}, {protected, edit}} {
		if changed, _, err := EditParagraphs(t.Context(), client, fixture.base, fields, []ParagraphEdit{fixture.edit}); err == nil || len(changed) != 0 {
			t.Fatalf("stale or protected column produced a candidate: %v", err)
		}
	}
}

func TestInsertBusinessTableColumn(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("OPENXML_BINARY is required for the helper integration test")
	}
	client, err := openxml.NewClient(t.Context(), openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	const template = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:w14="http://schemas.microsoft.com/office/word/2010/wordml"><w:body>
<w:p><w:r><w:t>表前正文</w:t></w:r></w:p>
<w:tbl><w:tblPr><w:tblW w:w="7200" w:type="dxa"/></w:tblPr><w:tblGrid><w:gridCol w:w="2400"/><w:gridCol w:w="2400"/><w:gridCol w:w="2400"/></w:tblGrid>
<w:tr><w:trPr><w:tblHeader/></w:trPr><w:tc><w:p w14:paraId="00000001" w14:textId="00000011"><w:r><w:t>服务项目</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>适用范围</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>备注</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p w14:paraId="00000002" w14:textId="00000012"><w:r><w:rPr><w:b/></w:rPr><w:t>巡检</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>公共区域</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>内审备注</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p w14:paraId="00000003" w14:textId="00000013"><w:r><w:t>维保</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>机房</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>待访谈</w:t></w:r></w:p></w:tc></w:tr>
</w:tbl><w:p><w:r><w:t>表后正文</w:t></w:r></w:p><w:sectPr/></w:body></w:document>`
	base := packageCellEditFixture(t, template)
	fields := FieldSet{Version: fieldsVersion, Chapters: []Chapter{{ID: "business", Title: "服务范围", StartBlock: 0, EndBlock: 3}}}
	edit := ParagraphEdit{ChapterID: "business", Block: intPointer(1), Operation: "insert_column_after", Column: intPointer(0),
		ExpectedCells: []string{"服务项目", "巡检", "维保"}, Cells: []string{"项目名称", "巡检项目", "维保项目"}}
	output, updated, err := EditParagraphs(t.Context(), client, base, fields, []ParagraphEdit{edit})
	if err != nil {
		t.Fatal(err)
	}
	body := readDocumentXML(t, output)
	if updated.Chapters[0] != fields.Chapters[0] || strings.Count(body, "<w:gridCol ") != 4 ||
		strings.Count(body, "<w:tc>") != 12 || !strings.Contains(body, `w:w="9600"`) {
		t.Fatalf("incorrect table grid or width after insertion: %s", body)
	}
	for _, row := range [][]string{
		{"服务项目", "项目名称", "适用范围", "备注"},
		{"巡检", "巡检项目", "公共区域", "内审备注"},
		{"维保", "维保项目", "机房", "待访谈"},
	} {
		last := -1
		for _, text := range row {
			index := strings.Index(body, ">"+text+"</w:t>")
			if index <= last {
				t.Fatalf("row order or inserted content is incorrect for %q: %s", text, body)
			}
			last = index
		}
	}
	if !strings.Contains(body, `<w:rPr><w:b /></w:rPr><w:t xml:space="preserve">巡检项目</w:t>`) ||
		!strings.Contains(body, "表前正文") || !strings.Contains(body, "表后正文") {
		t.Fatalf("inserted column did not retain column formatting or adjacent text: %s", body)
	}
	split := strings.Replace(template, "<w:t>服务项目</w:t>", "<w:t>服务</w:t></w:r><w:r><w:t>项目</w:t>", 1)
	splitBase := packageCellEditFixture(t, split)
	splitOutput, _, err := EditParagraphs(t.Context(), client, splitBase, fields, []ParagraphEdit{edit})
	if err != nil {
		t.Fatal(err)
	}
	splitBody := readDocumentXML(t, splitOutput)
	if !strings.Contains(splitBody, "<w:t>服务</w:t></w:r><w:r><w:t>项目</w:t>") ||
		strings.Count(splitBody, ">项目名称</w:t>") != 1 || strings.Count(splitBody, ">项目</w:t>") != 1 {
		t.Fatalf("split source runs leaked into the cloned column: %s", splitBody)
	}
	if strings.Count(body, `w14:paraId=`) != 3 || strings.Count(body, `w14:textId=`) != 3 {
		t.Fatalf("cloned cells retained duplicate paragraph IDs: %s", body)
	}
	for _, id := range []string{"00000001", "00000002", "00000003", "00000011", "00000012", "00000013"} {
		if strings.Count(body, `="`+id+`"`) != 1 {
			t.Fatalf("paragraph ID %s was duplicated or lost: %s", id, body)
		}
	}

	stale := edit
	stale.ExpectedCells = []string{"服务项目", "过时原文", "维保"}
	short := edit
	short.Cells = []string{"项目名称", "巡检项目"}
	protected := packageCellEditFixture(t, strings.Replace(template, "<w:r><w:t>服务项目</w:t></w:r>", `<w:bookmarkStart w:id="1" w:name="Keep"/><w:r><w:t>服务项目</w:t></w:r><w:bookmarkEnd w:id="1"/>`, 1))
	for _, fixture := range []struct {
		base []byte
		edit ParagraphEdit
	}{{base, stale}, {base, short}, {protected, edit}} {
		if changed, _, err := EditParagraphs(t.Context(), client, fixture.base, fields, []ParagraphEdit{fixture.edit}); err == nil || len(changed) != 0 {
			t.Fatalf("stale, incomplete, or protected column produced a candidate: %v", err)
		}
	}
}

func TestEditComplexBusinessTableGrid(t *testing.T) {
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
<w:p><w:r><w:t>采购清单</w:t></w:r></w:p>
<w:tbl><w:tblPr><w:tblW w:w="8000" w:type="dxa"/></w:tblPr><w:tblGrid><w:gridCol w:w="2000"/><w:gridCol w:w="2000"/><w:gridCol w:w="2000"/><w:gridCol w:w="2000"/></w:tblGrid>
<w:tr><w:trPr><w:tblHeader/></w:trPr>
<w:tc><w:tcPr><w:tcW w:w="4000" w:type="dxa"/><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>服务分组</w:t></w:r></w:p></w:tc>
<w:tc><w:p><w:bookmarkStart w:id="9" w:name="DataColumns" w:colFirst="2" w:colLast="3"/><w:r><w:t>投标人</w:t></w:r><w:bookmarkEnd w:id="9"/></w:p></w:tc>
<w:tc><w:p><w:r><w:t>资料页码</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:tcPr><w:tcW w:w="4000" w:type="dxa"/><w:gridSpan w:val="2"/><w:vMerge w:val="restart"/></w:tcPr><w:p><w:r><w:t>联合服务</w:t></w:r></w:p></w:tc>
<w:tc><w:p><w:sdt><w:sdtPr><w:lock w:val="sdtLocked"/><w:id w:val="159"/><w:tag w:val="yibiao:field:f0001"/><w:text/></w:sdtPr><w:sdtContent><w:r><w:t>待填写</w:t></w:r></w:sdtContent></w:sdt></w:p></w:tc>
<w:tc><w:p><w:fldSimple w:instr="REF DataColumns"><w:r><w:t>投标人</w:t></w:r></w:fldSimple></w:p></w:tc></w:tr>
<w:tr><w:tc><w:tcPr><w:tcW w:w="4000" w:type="dxa"/><w:gridSpan w:val="2"/><w:vMerge/></w:tcPr><w:p/></w:tc>
<w:tc><w:p><w:r><w:t>固定资质</w:t></w:r></w:p></w:tc>
<w:tc><w:p><w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText xml:space="preserve"> PAGEREF DataColumns </w:instrText></w:r><w:r><w:fldChar w:fldCharType="separate"/></w:r><w:r><w:t>1</w:t></w:r><w:r><w:fldChar w:fldCharType="end"/></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p><w:r><w:t>静态项目</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>静态说明</w:t></w:r></w:p></w:tc>
<w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>样板合并格</w:t></w:r></w:p></w:tc></w:tr>
</w:tbl><w:p><w:r><w:t>附件说明</w:t></w:r></w:p><w:sectPr/></w:body></w:document>`
	base := packageCellEditFixture(t, document)
	fields := FieldSet{
		Version:  fieldsVersion,
		Chapters: []Chapter{{ID: "business", Title: "采购清单", StartBlock: 0, EndBlock: 3}},
		Fields:   []Field{{ID: "f0001", Name: "投标人", Kind: "text", TableID: "t1", Row: 2}},
	}
	expected := []string{"服务分组", "联合服务", "", "静态项目"}
	insert := ParagraphEdit{ChapterID: "business", Block: intPointer(1), Column: intPointer(0),
		Operation: "insert_column_after", ExpectedCells: expected, Cells: []string{"", "", "", "新增项目"}}
	output, updated, err := EditParagraphs(ctx, client, base, fields, []ParagraphEdit{insert})
	if err != nil {
		t.Fatal(err)
	}
	body := readDocumentXML(t, output)
	if updated.Fields[0].Row != 2 || updated.Chapters[0] != fields.Chapters[0] ||
		strings.Count(body, "<w:gridCol ") != 5 || strings.Count(body, `<w:gridSpan w:val="3"`) != 3 ||
		strings.Count(body, `<w:tcW w:w="6000" w:type="dxa"`) != 3 ||
		!strings.Contains(body, `<w:tblW w:w="10000" w:type="dxa"`) ||
		!strings.Contains(body, "新增项目") ||
		!strings.Contains(body, `w:colFirst="3" w:colLast="4"`) {
		t.Fatalf("insertion changed the wrong merge, bookmark, or form location: %+v %s", updated, body)
	}
	layout, err := Layout(ctx, client, output, updated)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(layout), `"col_span":3,"row_span":2`) {
		t.Fatalf("preview lost the rectangular merge: %s", layout)
	}

	remove := ParagraphEdit{ChapterID: "business", Block: intPointer(1), Column: intPointer(0),
		Operation: "delete_column", ExpectedCells: expected}
	output, updated, err = EditParagraphs(ctx, client, base, fields, []ParagraphEdit{remove})
	if err != nil {
		t.Fatal(err)
	}
	body = readDocumentXML(t, output)
	if updated.Fields[0].Row != 2 || strings.Count(body, "<w:gridCol ") != 3 ||
		strings.Count(body, "<w:gridSpan ") != 1 || strings.Contains(body, "静态项目") ||
		!strings.Contains(body, `w:colFirst="1" w:colLast="2"`) {
		t.Fatalf("deletion changed the wrong cell or field location: %+v %s", updated, body)
	}
	filled, err := Fill(ctx, client, output, updated, map[string]string{"f0001": "测试投标人"})
	if err != nil {
		t.Fatal(err)
	}
	filledBody := readDocumentXML(t, filled)
	for _, marker := range []string{"联合服务", "静态说明", "测试投标人", `w:name="DataColumns"`, `<w:bookmarkEnd w:id="9"`,
		`w:instr="REF DataColumns"`, " PAGEREF DataColumns ", `<w:vMerge w:val="restart"`, "<w:vMerge />"} {
		if !strings.Contains(filledBody, marker) {
			t.Fatalf("preserved cell, bookmark, or field %q is missing: %s", marker, filledBody)
		}
	}

	insertRow := ParagraphEdit{ChapterID: "business", Block: intPointer(1), Row: intPointer(3),
		Operation: "insert_row_after", ExpectedCells: []string{"静态项目", "静态说明", "样板合并格"},
		Cells: []string{"新增项目", "新增说明", "新增合并格"}}
	output, _, err = EditParagraphs(ctx, client, base, fields, []ParagraphEdit{insertRow})
	if err != nil {
		t.Fatal(err)
	}
	body = readDocumentXML(t, output)
	if strings.Count(body, `<w:gridSpan w:val="2"`) != 5 || !strings.Contains(body, "新增合并格") {
		t.Fatalf("inserted row lost its merged-cell layout: %s", body)
	}

	insert.Cells[0] = "合并格内不能另写"
	unsafe := []ParagraphEdit{
		insert,
		{ChapterID: "business", Block: intPointer(1), Column: intPointer(2),
			Operation: "delete_column", ExpectedCells: []string{"投标人", "待填写", "固定资质", "样板合并格"}},
	}
	for _, edit := range unsafe {
		if candidate, _, err := EditParagraphs(ctx, client, base, fields, []ParagraphEdit{edit}); err == nil || len(candidate) != 0 {
			t.Fatalf("unsafe edit produced a candidate: %+v %v", edit, err)
		}
	}
}
