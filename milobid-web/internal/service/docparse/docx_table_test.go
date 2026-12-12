package docparse

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDocxNestedTableKeepsCellContentAndImages(t *testing.T) {
	const word = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	paragraph := func(text, imageID string) string {
		drawing := ""
		if imageID != "" {
			drawing = `<w:r><w:drawing><a:blip r:embed="` + imageID + `"/></w:drawing></w:r>`
		}
		return `<w:p><w:r><w:t>` + text + `</w:t></w:r>` + drawing + `</w:p>`
	}
	row := func(left, right string) string {
		return `<w:tr><w:tc>` + left + `</w:tc><w:tc>` + right + `</w:tc></w:tr>`
	}
	table := func(rows string) string { return `<w:tbl>` + rows + `</w:tbl>` }
	innermost := table(row(paragraph("第三层", ""), paragraph("第三层右格", "")))
	inner := table(row(paragraph("内层甲 <w:br/> &amp; &lt;原文&gt;", "rId2")+innermost+`<w:p/>`, paragraph("内层乙", "")))
	outer := table(row(paragraph("内表之前", "rId1")+inner+paragraph("内表之后", "rId3"), paragraph("外表右格", "")) +
		row(paragraph("外表下一行", ""), paragraph("外表末格", "")))
	ordinary := table(row(paragraph("普通甲", ""), paragraph("普通乙", "")) + row(paragraph("甲值 &quot;示例&quot;", ""), paragraph("乙值", "")))
	body := paragraph("正文开始", "") + outer + paragraph("表间正文", "") + ordinary + paragraph("正文结束", "") + `<w:sectPr/>`
	document := fmt.Sprintf(`<w:document xmlns:w="%s" xmlns:a="%s" xmlns:r="%s"><w:body>%s</w:body></w:document>`,
		word, wordDrawing, wordRelationships, body)
	path := filepath.Join(t.TempDir(), "nested.docx")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	write := func(name string, data []byte) {
		t.Helper()
		member, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	write("word/document.xml", []byte(document))
	var rels strings.Builder
	rels.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	var references []string
	for index := 1; index <= 3; index++ {
		picture := image.NewRGBA(image.Rect(0, 0, 1, 1))
		picture.Set(0, 0, color.RGBA{R: uint8(index), A: 255})
		var data bytes.Buffer
		if err := png.Encode(&data, picture); err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("media/image%d.png", index)
		target, part := name, "word/"+name
		switch index {
		case 2:
			target, part = "/"+name, name
		case 3:
			target, part = "../"+name, name
		}
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="%s/image" Target="%s"/>`, index, wordRelationships, target)
		write(part, data.Bytes())
		references = append(references, fmt.Sprintf("original-images/%x.png", sha256.Sum256(data.Bytes())))
	}
	rels.WriteString("</Relationships>")
	write("word/_rels/document.xml.rels", []byte(rels.String()))
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	parsed, images, err := ToMarkdownWithImages(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	imageTag := func(reference string) string { return `<img src="` + reference + `" alt="原方案图片">` }
	wantNested := `<table><tbody><tr><td><p>内表之前` + imageTag(references[0]) + `</p>` +
		`<table><tbody><tr><td><p>内层甲 <br> &amp; &lt;原文&gt;` + imageTag(references[1]) + `</p>` +
		`<table><tbody><tr><td><p>第三层</p></td><td><p>第三层右格</p></td></tr></tbody></table>` +
		`</td><td><p>内层乙</p></td></tr></tbody></table><p>内表之后` + imageTag(references[2]) + `</p>` +
		`</td><td><p>外表右格</p></td></tr><tr><td><p>外表下一行</p></td><td><p>外表末格</p></td></tr></tbody></table>`
	wantMarkdown := "正文开始\n\n" + wantNested + "\n\n表间正文\n\n| 普通甲 | 普通乙 |\n| --- | --- |\n| 甲值 \"示例\" | 乙值 |\n| --- | --- |\n\n正文结束\n"
	if parsed.Markdown != wantMarkdown {
		t.Fatalf("nested or ordinary table output changed:\n%s\nwant:\n%s", parsed.Markdown, wantMarkdown)
	}
	wantBlocks := []WordBlockLines{{Lines: []int{0}}, {Lines: []int{2}}, {Lines: []int{4}},
		{Lines: []int{6, 7, 8, 9}, TableRows: [][]int{{6}, {8}}}, {Lines: []int{11}}, {}}
	if !reflect.DeepEqual(parsed.WordBlocks, wantBlocks) {
		t.Fatalf("Word block coordinates changed: got %+v, want %+v", parsed.WordBlocks, wantBlocks)
	}
	if len(images) != 3 {
		t.Fatalf("got %d images, want three", len(images))
	}
	for index, img := range images {
		if img.Reference != references[index] || img.MIME != "image/png" ||
			img.Reference != fmt.Sprintf("original-images/%x.png", sha256.Sum256(img.Data)) {
			t.Fatalf("image %d lost content, order, or MIME type", index)
		}
	}

	textOnly, err := ToMarkdown(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range references {
		wantMarkdown = strings.ReplaceAll(wantMarkdown, imageTag(ref), "")
	}
	if textOnly.Markdown != wantMarkdown || !reflect.DeepEqual(textOnly.WordBlocks, wantBlocks) {
		t.Fatalf("plain parse changed table content or Word coordinates: %+v", textOnly)
	}
}

func TestDocxTextBoxTableDoesNotClaimTopLevelRowMapping(t *testing.T) {
	const document = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		`<w:p><w:r><w:t>框前</w:t><w:pict><w:txbxContent><w:tbl><w:tr><w:tc>` +
		`<w:p><w:r><w:t>框内表格</w:t></w:r></w:p>` +
		`</w:tc></w:tr></w:tbl></w:txbxContent></w:pict><w:t>框后</w:t></w:r></w:p>` +
		`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>普通表格</w:t></w:r></w:p></w:tc></w:tr></w:tbl>` +
		`<w:sectPr/></w:body></w:document>`
	markdown, blocks, err := convertDocumentXMLWithImages(t.Context(), strings.NewReader(document), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "框前\n\n| 框内表格 |\n| --- |\n\n框后\n\n| 普通表格 |\n| --- |\n"
	wantBlocks := []WordBlockLines{{Lines: []int{0, 2, 3, 5}}, {Lines: []int{7, 8}, TableRows: [][]int{{7}}}, {}}
	if markdown != want || !reflect.DeepEqual(blocks, wantBlocks) {
		t.Fatalf("text-box table split its containing paragraph block or claimed a physical row map: %+v\n%s", blocks, markdown)
	}
}
