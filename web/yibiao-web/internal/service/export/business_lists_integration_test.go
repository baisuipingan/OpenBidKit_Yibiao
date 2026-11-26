package export

import (
	"archive/zip"
	"bytes"
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestBusinessExportPrunesIdleListRowsAndRepeatEntries(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("requires C# OpenXmlHelper")
	}
	ctx := t.Context()
	client, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	const chapterID = "business-list"
	svc := NewService(client, nil, t.TempDir(), slog.Default())
	base := businessExportListFixture(t)
	chapters := []businesstemplate.Chapter{{ID: chapterID, Title: "商务清单", StartBlock: 0, EndBlock: 5}}
	sections := []Section{{NodeID: chapterID, Title: "商务清单", Business: true, Level: 1}}
	markup, _, err := svc.buildBusinessHTML(sections, chapters)
	if err != nil {
		t.Fatal(err)
	}
	out, _, _, err := svc.exportFormatted(ctx, Request{BusinessTemplate: &BusinessTemplate{
		Document: base, Chapters: chapters, IdleListFieldIDs: []string{"idle-row", "protected-cell", "idle-entry"},
	}}, markup, HTMLStats{}, false)
	if err != nil {
		t.Fatal(err)
	}
	file, err := zip.NewReader(bytes.NewReader(out), int64(len(out)))
	if err != nil {
		t.Fatal(err)
	}
	part, err := fs.ReadFile(file, "word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	body := string(part)
	for _, text := range []string{"十一号条目", "已登记条目", "已确认人员", "【待填写：岗位】", `<w:gridSpan w:val="2"`} {
		if !strings.Contains(body, text) {
			t.Fatalf("removed expected Word content %q: %s", text, body)
		}
	}
	for _, text := range []string{"十三号条目", "【待填写：备用人员】", "【待填写：备用分组】", "【待填写：备用条目】", "_YbR", "_YbD"} {
		if strings.Contains(body, text) {
			t.Fatalf("export kept idle content %q: %s", text, body)
		}
	}
	if strings.Count(body, "<w:tr>") != 2 {
		t.Fatalf("expected the confirmed row plus the preserved, blank merged row: %s", body)
	}
}

func TestBusinessExtractionOmitsOnlyApprovedTenderFormNumber(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("requires C# OpenXmlHelper")
	}
	ctx := t.Context()
	client, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	const document = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>授权书</w:t></w:r></w:p>
<w:p><w:r><w:t>投标人名称：____</w:t><w:br w:type="page"/><w:t>附件4</w:t></w:r></w:p>
<w:p><w:r><w:t>我方承诺遵守招标文件。</w:t></w:r></w:p>
<w:p><w:r><w:t>附件5</w:t></w:r></w:p>
<w:p><w:r><w:t>附件5为必须随投标提交的证明材料。</w:t></w:r></w:p>
<w:sectPr/></w:body></w:document>`
	original := packageBusinessExportFixture(t, document)
	source := filepath.Join(t.TempDir(), "招标原件.docx")
	if err := os.WriteFile(source, original, 0o600); err != nil {
		t.Fatal(err)
	}
	chapters := []businesstemplate.Chapter{{ID: "authorization", Title: "授权书", StartBlock: 0, EndBlock: 5, AutoFill: true}}
	extracted, chapters, err := businesstemplate.Extract(ctx, client, source, chapters)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(client, nil, t.TempDir(), slog.Default())
	for _, tc := range []struct {
		name     string
		response string
		omit     bool
	}{
		{name: "approved", response: `{"positions":[],"removals":[{"at":"b1","text":"附件4"}]}`, omit: true},
		{name: "no approval", response: `{"positions":[],"removals":[]}`},
		{name: "unlisted text", response: `{"positions":[],"removals":[{"at":"b1","text":"附件4"},{"at":"b2","text":"我方承诺遵守招标文件。"}]}`},
		{name: "wrong locator", response: `{"positions":[],"removals":[{"at":"b3","text":"附件4"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wasAsked := false
			classify := func(_ context.Context, prompt string) (string, error) {
				if strings.Contains(prompt, "商务模版中的择一填写项") {
					wasAsked = true
					if !strings.Contains(prompt, `{"at":"b1","text":"附件4",`) || !strings.Contains(prompt, `{"at":"b3","text":"附件5",`) {
						t.Fatalf("scanner omitted the format candidates: %s", prompt)
					}
					return tc.response, nil
				}
				return `{"repeats":[]}`, nil
			}
			base, fields, err := businesstemplate.PrepareWithRulePositions(ctx, client, extracted, chapters, classify)
			if err != nil {
				t.Fatal(err)
			}
			if !wasAsked || len(fields.Fields) != 1 {
				t.Fatalf("expected classification and one bidder field, got %t, %+v", wasAsked, fields.Fields)
			}
			const bidder = "园区巡检服务公司"
			filled, err := businesstemplate.Fill(ctx, client, base, fields, map[string]string{fields.Fields[0].ID: bidder})
			if err != nil {
				t.Fatal(err)
			}
			assertDocument := func(output []byte, keepFormNumber bool) {
				t.Helper()
				archive, err := zip.NewReader(bytes.NewReader(output), int64(len(output)))
				if err != nil {
					t.Fatal(err)
				}
				part, err := fs.ReadFile(archive, "word/document.xml")
				if err != nil {
					t.Fatal(err)
				}
				body := string(part)
				if strings.Contains(body, "附件4") != keepFormNumber || strings.Count(body, "附件5") != 2 ||
					!strings.Contains(body, "我方承诺遵守招标文件。") || !strings.Contains(body, bidder) || !strings.Contains(body, `<w:br w:type="page"`) {
					t.Fatalf("unexpected form number, bidder text or page break: %s", body)
				}
			}
			assertDocument(filled, true)
			preview, err := businesstemplate.Preview(ctx, client, filled, fields.Chapters[0])
			if err != nil {
				t.Fatal(err)
			}
			assertDocument(preview, !tc.omit)
			sections := []Section{{NodeID: "authorization", Title: "授权书", Business: true, Level: 1}}
			markup, stats, err := svc.buildBusinessHTML(sections, fields.Chapters)
			if err != nil {
				t.Fatal(err)
			}
			doc, _, _, err := svc.exportFormatted(ctx, Request{BusinessTemplate: &BusinessTemplate{
				Document: filled, Chapters: fields.Chapters,
			}}, markup, stats, false)
			if err != nil {
				t.Fatal(err)
			}
			assertDocument(doc, !tc.omit)
		})
	}
	saved, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(saved, original) {
		t.Fatalf("the original tender file changed: %v", err)
	}
}

func businessExportListFixture(t *testing.T) []byte {
	t.Helper()
	field := func(id, label, value string) string {
		return `<w:sdt><w:sdtPr><w:alias w:val="` + label + `"/><w:tag w:val="yibiao:field:` + id + `"/><w:text/></w:sdtPr><w:sdtContent><w:r><w:t>` + value + `</w:t></w:r></w:sdtContent></w:sdt>`
	}
	const start = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>商务清单</w:t></w:r></w:p>`
	table := `<w:tbl><w:tblPr/><w:tblGrid><w:gridCol w:w="2400"/><w:gridCol w:w="2400"/></w:tblGrid>` +
		`<w:tr><w:tc><w:p>` + field("live-row", "姓名", "已确认人员") + `</w:p></w:tc><w:tc><w:p>` + field("live-pending", "岗位", "【待填写：岗位】") + `</w:p></w:tc></w:tr>` +
		`<w:tr><w:tc><w:p><w:r><w:t>12</w:t></w:r></w:p></w:tc><w:tc><w:p>` + field("idle-row", "备用人员", "【待填写：备用人员】") + `</w:p></w:tc></w:tr>` +
		`<w:tr><w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p>` + field("protected-cell", "备用分组", "【待填写：备用分组】") + `</w:p></w:tc></w:tr></w:tbl>`
	entries := `<w:p><w:bookmarkStart w:id="30" w:name="_YbR1_1"/><w:r><w:t>十一号条目</w:t></w:r>` + field("live-entry", "条目说明", "已登记条目") + `<w:bookmarkEnd w:id="30"/></w:p>` +
		`<w:p><w:bookmarkStart w:id="31" w:name="_YbR1_2"/><w:r><w:t>十三号条目</w:t></w:r>` + field("idle-entry", "备用条目", "【待填写：备用条目】") + `<w:bookmarkEnd w:id="31"/></w:p>`
	return packageBusinessExportFixture(t, start+table+entries+`<w:p/><w:sectPr/></w:body></w:document>`)
}

func packageBusinessExportFixture(t *testing.T, document string) []byte {
	t.Helper()
	parts := fstest.MapFS{
		"[Content_Types].xml": {Data: []byte(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`)},
		"_rels/.rels":         {Data: []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`)},
		"word/document.xml":   {Data: []byte(document)},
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
