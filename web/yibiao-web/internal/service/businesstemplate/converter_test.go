package businesstemplate

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestTemplateConverterWithOpenXMLHelper(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("OPENXML_BINARY is required for the helper integration test")
	}
	ctx := context.Background()
	client, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 2}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	sourcePath := filepath.Join(t.TempDir(), "招标原件.docx")
	if err := os.WriteFile(sourcePath, businessTenderFixture(t, "商务响应表", "其他章节"), 0o600); err != nil {
		t.Fatal(err)
	}
	extracted, chapters, err := Extract(ctx, client, sourcePath, []Chapter{
		{ID: "response-node", Title: "商务响应章节", SourceTitle: "商务响应表", AutoFill: true},
		{ID: "other-node", Title: "其他章节", StartBlock: 2, EndBlock: 4},
	})
	if err != nil {
		t.Fatal(err)
	}
	base, fields, err := Prepare(ctx, client, extracted, chapters)
	if err != nil {
		t.Fatal(err)
	}
	var projectField Field
	for _, field := range fields.Fields {
		if strings.Contains(field.Name, "项目名称") {
			projectField = field
			break
		}
	}
	if projectField.ID == "" || projectField.Kind != "text" || projectField.FillBy != "manual" {
		t.Fatalf("missing editable project name field in %#v", fields.Fields)
	}
	layout, err := Layout(ctx, client, base, fields)
	if err != nil {
		t.Fatal(err)
	}
	var layoutView struct {
		Size   float64 `json:"base_size"`
		Blocks []struct {
			Index    int `json:"index"`
			Segments []struct {
				FieldID string `json:"field_id"`
			} `json:"segments"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal(layout, &layoutView); err != nil {
		t.Fatal(err)
	}
	response := fields.Chapters[0]
	foundControl := false
	for _, block := range layoutView.Blocks {
		for _, segment := range block.Segments {
			if segment.FieldID == projectField.ID && block.Index >= response.StartBlock && block.Index < response.EndBlock {
				foundControl = true
			}
		}
	}
	if layoutView.Size <= 0 || !foundControl {
		t.Fatalf("review layout did not expose the chapter text field: %s", layout)
	}

	var previous string
	for _, value := range []string{"第一版合成项目", "第二版合成项目"} {
		filled, err := Fill(ctx, client, base, fields, map[string]string{projectField.ID: value})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(readDocumentXML(t, filled), "其他章节独有标记") {
			t.Fatal("filling lost another chapter from the complete template")
		}
		preview, err := Preview(ctx, client, filled, response)
		if err != nil {
			t.Fatal(err)
		}
		xml := readDocumentXML(t, preview)
		if !strings.Contains(xml, value) || strings.Contains(xml, "其他章节独有标记") ||
			(previous != "" && strings.Contains(xml, previous)) {
			t.Fatalf("unexpected selected chapter XML for %q: %s", value, xml)
		}
		previous = value
	}
}

func TestTemplateExtractsChaptersAcrossSources(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("OPENXML_BINARY is required for the helper integration test")
	}
	ctx := context.Background()
	client, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	folder := t.TempDir()
	first := filepath.Join(folder, "第一份招标原件.docx")
	second := filepath.Join(folder, "第二份招标原件.docx")
	if err := os.WriteFile(first, businessTenderFixture(t, "资格响应", "第一份无关章节"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, businessTenderFixture(t, "第二份无关章节", "服务承诺函"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, ranges, err := ExtractSources(ctx, client, []WordSource{{Path: first}, {Path: second}}, []Chapter{
		{ID: "response", Title: "资格响应"}, {ID: "letter", Title: "服务承诺函"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ranges) != 2 || ranges[0].StartBlock >= ranges[1].StartBlock {
		t.Fatalf("unexpected output ranges: %#v", ranges)
	}
	xml := readDocumentXML(t, data)
	if !strings.Contains(xml, "资格响应") || !strings.Contains(xml, "服务承诺函") || strings.Contains(xml, "无关章节") {
		t.Fatalf("unexpected merged chapters: %s", xml)
	}
}

func TestTemplateExtractsOnlyAllowedWordBlocks(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("OPENXML_BINARY is required for the helper integration test")
	}
	ctx := context.Background()
	client, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	file := filepath.Join(t.TempDir(), "同一份招标书.docx")
	if err := os.WriteFile(file, businessTenderFixture(t, "商务响应表", "商务响应表"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, _, err := ExtractSources(ctx, client, []WordSource{{Path: file, ExcludedBlocks: []int{0, 1}}}, []Chapter{
		{ID: "selected-lot-response", Title: "商务响应表"},
	})
	if err != nil {
		t.Fatal(err)
	}
	xml := readDocumentXML(t, data)
	if !strings.Contains(xml, "其他章节独有标记") || strings.Contains(xml, "项目名称") {
		t.Fatalf("unexpected selected lot: %s", xml)
	}
}

func TestTemplateListsAndExtractsExactWordBlocks(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("OPENXML_BINARY is required for the helper integration test")
	}
	ctx := t.Context()
	client, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	const title = "资格审查表"
	makeSource := func(id, detail string, excluded []int) WordSource {
		t.Helper()
		filename := filepath.Join(t.TempDir(), "同名招标文件.docx")
		doc := businessTenderFixtureWithDetails(t, title, "后一张表", detail, false)
		if err := os.WriteFile(filename, doc, 0o600); err != nil {
			t.Fatal(err)
		}
		return WordSource{SourceID: id, FileName: filepath.Base(filename), ContentHash: "hash-" + id, Path: filename, ExcludedBlocks: excluded}
	}
	first := makeSource("first", "其他标段唯一标记", []int{0, 1})
	second := makeSource("second", "所选标段唯一标记", []int{2, 3})
	sources := []WordSource{first, second}
	listed, err := ListWordBlocks(ctx, client, sources)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || listed[0].SourceID != first.SourceID || listed[1].SourceID != second.SourceID ||
		listed[1].ContentHash != second.ContentHash || listed[0].FileName != listed[1].FileName {
		t.Fatalf("unexpected listed source identities: %+v", listed)
	}
	blocks := listed[1].Blocks
	if len(blocks) != 5 || blocks[0].Index != 0 || blocks[0].Text != title || blocks[0].Heading ||
		blocks[0].Excluded || blocks[1].Text != "所选标段唯一标记" || !blocks[2].Excluded || !blocks[4].SectionBreak {
		t.Fatalf("unexpected original block projection: %+v", blocks)
	}
	anchor := &SourceRange{SourceID: listed[1].SourceID, ContentHash: listed[1].ContentHash, StartBlock: 0, EndBlock: 2}
	chapter := Chapter{ID: "qualification", Title: "改名后的资格表", SourceRange: anchor}
	data, ranges, err := ExtractSources(ctx, client, sources, []Chapter{chapter})
	if err != nil {
		t.Fatal(err)
	}
	xml := readDocumentXML(t, data)
	if len(ranges) != 1 || !strings.Contains(xml, "所选标段唯一标记") ||
		strings.Contains(xml, "其他标段唯一标记") || strings.Contains(xml, "后一张表") {
		t.Fatalf("unexpected Word chapter: %+v, %s", ranges, xml)
	}
	anchor.ContentHash = "stale"
	if _, _, err := ExtractSources(ctx, client, sources, []Chapter{chapter}); err == nil || !strings.Contains(err.Error(), "原件已变更") {
		t.Fatalf("expected stale revision to fail, got %v", err)
	}
	anchor.ContentHash = second.ContentHash
	anchor.StartBlock, anchor.EndBlock = 2, 4
	if _, _, err := ExtractSources(ctx, client, sources, []Chapter{chapter}); err == nil || !strings.Contains(err.Error(), "所选标段") {
		t.Fatalf("expected other lot to fail, got %v", err)
	}
}

func businessTenderFixture(t *testing.T, firstTitle, secondTitle string) []byte {
	t.Helper()
	return businessTenderFixtureWithDetails(t, firstTitle, secondTitle, "项目名称：________", true)
}

func businessTenderFixtureWithDetails(t *testing.T, firstTitle, secondTitle, detail string, styled bool) []byte {
	t.Helper()
	const wp = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	firstStyle := ""
	if styled {
		firstStyle = `<w:pPr><w:pStyle w:val="Heading1"/></w:pPr>`
	}
	parts := map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>
</Types>`,
		"_rels/.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`,
		"word/_rels/document.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
</Relationships>`,
		"word/styles.xml": `<w:styles xmlns:w="` + wp + `">
<w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:pPr><w:outlineLvl w:val="0"/></w:pPr></w:style>
</w:styles>`,
		"word/document.xml": `<w:document xmlns:w="` + wp + `"><w:body>
<w:p>` + firstStyle + `<w:r><w:t>` + firstTitle + `</w:t></w:r></w:p>
<w:p><w:r><w:t>` + detail + `</w:t></w:r></w:p>
<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>` + secondTitle + `</w:t></w:r></w:p>
<w:p><w:r><w:t>其他章节独有标记</w:t></w:r></w:p>
<w:sectPr/></w:body></w:document>`,
	}
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for name, contents := range parts {
		part, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(part, contents); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func readDocumentXML(t *testing.T, docx []byte) string {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(docx), int64(len(docx)))
	if err != nil {
		t.Fatal(err)
	}
	body, err := reader.Open("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
