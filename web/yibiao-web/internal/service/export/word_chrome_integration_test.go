package export

import (
	"archive/zip"
	"bytes"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/render"
)

func TestDecorativeWordChromeInPreviewAndExport(t *testing.T) {
	binary, renderer := os.Getenv("OPENXML_BINARY"), os.Getenv("YIBIAO_LAYOUT_TEST_RENDERER_URL")
	if binary == "" || renderer == "" {
		t.Skip("requires C# OpenXmlHelper and a Chromium render sidecar")
	}
	ctx := t.Context()
	logger := slog.Default()
	word, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer word.Close()
	service := NewService(word, nil, t.TempDir(), logger)
	service.SetWordChromeRenderer(render.NewClient(renderer, os.Getenv("AGENT_INTERNAL_TOKEN")))
	format := []byte(`{"page":{"header_footer_style":"band","header_enabled":true,"header_text":"项目验收页眉","header_badge_text":"验收","footer_enabled":true,"footer_text":"项目验收页脚","page_number_enabled":true,"page_number_style":"number","page_number_start":9,"margin_top_cm":1,"margin_bottom_cm":1}}`)
	const body = "<h1>测试小节</h1><p>已套用 Word 样式。</p>"

	t.Run("preview", func(t *testing.T) {
		preview, err := service.PreviewTemplate(ctx, body, format)
		if err != nil {
			t.Fatal(err)
		}
		assertDecorativeChrome(t, preview.Bytes)
	})
	t.Run("whole document", func(t *testing.T) {
		file, _, _, err := service.exportFormatted(ctx, Request{Format: format}, body, HTMLStats{}, false)
		if err != nil {
			t.Fatal(err)
		}
		assertDecorativeChrome(t, file)
	})
	t.Run("technical sections only", func(t *testing.T) {
		sections := []Section{
			{Title: "商务前置页", Level: 1, BaseStyle: true, BasePage: true},
			{Title: "技术小节", Level: 1, Content: openxml.RestrictedBodyPrefix + "<p>正文</p>"},
		}
		html, stats, err := service.buildBusinessHTML(sections, nil)
		if err != nil {
			t.Fatal(err)
		}
		file, _, _, err := service.exportFormatted(ctx, Request{Format: format, AIOnlyFormat: true}, html, stats, false)
		if err != nil {
			t.Fatal(err)
		}
		assertDecorativeChrome(t, file)
		document := collectChromeParts(t, file)["word/document.xml"]
		if strings.Count(document, "<w:sectPr") != 2 || !strings.Contains(document, `w:val="nextPage"`) {
			t.Fatalf("expected a separate technical page range: %s", document)
		}
	})
}

func assertDecorativeChrome(t *testing.T, file []byte) {
	t.Helper()
	parts := collectChromeParts(t, file)
	var hasHeader, hasFooter bool
	for name, xml := range parts {
		if strings.HasPrefix(name, "word/header") && strings.Contains(xml, "项目验收页眉") &&
			strings.Contains(xml, "验收") && strings.Contains(xml, "<wp:anchor") && strings.Contains(xml, "<a:blip") {
			hasHeader = true
		}
		if strings.HasPrefix(name, "word/footer") && strings.Contains(xml, "项目验收页脚") &&
			strings.Contains(xml, "<wp:anchor") && strings.Contains(xml, "<a:blip") && strings.Contains(xml, "PAGE") {
			hasFooter = true
		}
	}
	if !hasHeader || !hasFooter {
		t.Fatalf("expected header and footer with image decorations, editable text and PAGE field")
	}
	if !strings.Contains(parts["word/document.xml"], `w:start="9"`) {
		t.Fatal("requested page start was not preserved")
	}
}

func collectChromeParts(t *testing.T, file []byte) map[string]string {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	parts := make(map[string]string)
	for _, entry := range archive.File {
		if !strings.HasSuffix(entry.Name, ".xml") {
			continue
		}
		reader, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		parts[entry.Name] = string(raw)
	}
	return parts
}
