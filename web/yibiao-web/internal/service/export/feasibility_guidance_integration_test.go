package export

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestFeasibilityImageGuidanceExportsEditableWordTable(t *testing.T) {
	const draft = "前文讨论工艺流程。\n\n> 📸 **【插图指引】：工艺 <流程> 示意图**\n> *说明：插入更新后的流程图 & 标明入口。*\n\n后文讨论参数。\n\n> 普通引用\n\n| 指标 | 内容 |\n| --- | --- |\n| 产能 | 【待补充】 |"
	service := NewService(nil, nil, t.TempDir(), slog.Default())
	chapters := []Section{
		{NodeID: "process", Title: "工艺流程", Level: 1, Content: draft},
		{NodeID: "source", Title: "编制依据", Level: 1, Content: "编制依据正文。\n\n> 📸 **【插图指引】：仅一行引用**"},
	}
	html, stats, err := service.buildSectionHTML(chapters, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Tables != 2 || strings.Count(html, "data-yb-feasibility-image-guidance") != 1 ||
		!strings.Contains(html, "工艺 &lt;流程&gt; 示意图") || !strings.Contains(html, "流程图 &amp; 标明入口") {
		t.Fatalf("invalid feasibility HTML or statistics: %+v\n%s", stats, html)
	}
	assertTextOrder(t, html, "前文讨论工艺流程", "data-yb-feasibility-image-guidance", "后文讨论参数", "普通引用", "仅一行引用")
	technical, _, err := service.buildHTML(chapters)
	if err != nil || strings.Contains(technical, "data-yb-feasibility-image-guidance") {
		t.Fatalf("technical export recognized feasibility markup: %v\n%s", err, technical)
	}

	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("requires C# OpenXmlHelper for Word validation")
	}
	word, err := openxml.NewClient(t.Context(), openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer word.Close()
	service.openxml = word
	for _, fixture := range []struct {
		name   string
		format json.RawMessage
	}{
		{name: "default"},
		{name: "chapter frames", format: json.RawMessage(`{"heading_border":{"enabled":true},"page":{"margin_left_cm":3,"margin_right_cm":3}}`)},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			request := Request{Sections: chapters, Format: fixture.format, Feasibility: &FeasibilityReport{ProjectName: "合成可研项目"}}
			data, _, _, err := service.exportFormatted(t.Context(), request, html, stats, false)
			if err != nil {
				t.Fatal(err)
			}
			archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatal(err)
			}
			file, err := archive.Open("word/document.xml")
			if err != nil {
				t.Fatal(err)
			}
			document, err := io.ReadAll(file)
			file.Close()
			if err != nil {
				t.Fatal(err)
			}
			output := string(document)
			if strings.Count(output, `w:fill="F0F6FF"`) != 1 {
				t.Fatalf("expected one illustration table, got %s", output)
			}
			boxStart := strings.LastIndex(output[:strings.Index(output, `w:fill="F0F6FF"`)], "<w:tbl>")
			if boxStart < 0 {
				t.Fatalf("guidance background is outside a Word table")
			}
			boxEnd := strings.Index(output[boxStart:], "</w:tbl>")
			if boxEnd < 0 {
				t.Fatal("guidance table has no closing tag")
			}
			box := output[boxStart : boxStart+boxEnd]
			if strings.Contains(box, "📸") {
				t.Fatal("the guidance table contains a glyph unavailable to the PDF renderer")
			}
			if strings.Count(box, "<w:tr>") != 1 || strings.Count(box, "<w:tc>") != 1 || !strings.Contains(box, "<w:cantSplit") ||
				!strings.Contains(box, `w:w="5000" w:type="pct"`) || !strings.Contains(box, `w:color="1A5F7A"`) ||
				!strings.Contains(box, `w:color="C7DCEA"`) || strings.Count(box, "<w:p>") != 2 {
				t.Fatalf("guidance is not an editable single-cell table: %s", box)
			}
			assertTextOrder(t, output, "前文讨论工艺流程", "【插图指引】：工艺 &lt;流程&gt; 示意图", "规格建议：横版 16:9", "插入更新后的流程图 &amp; 标明入口", "后文讨论参数")
		})
	}
}

func assertTextOrder(t *testing.T, output string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		_, remaining, found := strings.Cut(output, fragment)
		if !found {
			t.Fatalf("fragment %q absent or out of order in %s", fragment, output)
		}
		output = remaining
	}
}
