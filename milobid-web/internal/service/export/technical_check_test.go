package export

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
	"testing"
)

func TestTechnicalCheckActualPackage(t *testing.T) {
	var data, img bytes.Buffer
	pic := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	pic.Set(0, 0, color.NRGBA{255, 0, 0, 180})
	if err := png.Encode(&img, pic); err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(&data)
	for part, body := range map[string]string{
		"word/document.xml":            `<w:document xmlns:w="urn:test"><w:p><w:r><w:color w:val="ff0000" w:themeColor="accent1"/><w:t>测试有限</w:t></w:r><w:r><w:t>公司</w:t></w:r></w:p></w:document>`,
		"word/media/pic.png":           img.String(),
		"media/image.png":              img.String(),
		"docProps/core.xml":            `<root xmlns:dc="urn:dc"><dc:creator>标书作者</dc:creator></root>`,
		"word/comments.xml":            `<w:comments xmlns:w="urn:test"><w:comment/></w:comments>`,
		"word/_rels/document.xml.rels": "unchanged",
	} {
		writer, e := z.Create(part)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = io.WriteString(writer, body); e != nil {
			t.Fatal(e)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	original, _, _, e := checkTechnicalDOCX(t.Context(), data.Bytes(), TechnicalCheck{})
	if e != nil || !bytes.Equal(original, data.Bytes()) {
		t.Fatal("open mode rewrote source")
	}
	out, w, _, e := checkTechnicalDOCX(t.Context(), data.Bytes(), TechnicalCheck{Blind: true, Monochrome: true})
	if e != nil || len(w) != 2 {
		t.Fatalf("inspection %v %v", w, e)
	}
	reader, e := zip.NewReader(bytes.NewReader(out), int64(len(out)))
	if e != nil {
		t.Fatal(e)
	}
	if len(reader.File) != 6 {
		t.Fatal("package lost parts")
	}
	for _, p := range reader.File {
		r, e := p.Open()
		if e != nil {
			t.Fatal(e)
		}
		content, e := io.ReadAll(r)
		r.Close()
		if e != nil {
			t.Fatal(e)
		}
		switch p.Name {
		case "word/document.xml":
			if strings.Contains(string(content), "ff0000") || strings.Contains(string(content), "themeColor") || !strings.Contains(string(content), "4C4C4C") {
				t.Fatal(string(content))
			}
		case "docProps/core.xml":
			if strings.Contains(string(content), "标书作者") {
				t.Fatal("metadata retained")
			}
		case "word/media/pic.png", "media/image.png":
			im, e := png.Decode(bytes.NewReader(content))
			if e != nil {
				t.Fatal(e)
			}
			red, green, blue, a := im.At(0, 0).RGBA()
			if red != green || red != blue || a != 180*257 {
				t.Fatal("color or alpha incorrect")
			}
		case "word/_rels/document.xml.rels":
			if string(content) != "unchanged" {
				t.Fatal("relationship altered")
			}
		}
	}
}
