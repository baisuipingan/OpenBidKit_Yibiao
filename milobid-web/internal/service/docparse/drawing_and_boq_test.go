package docparse

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToMarkdownWithOptionsDrawingVision(t *testing.T) {
	tmpDir := t.TempDir()
	imgPath := filepath.Join(tmpDir, "跨河大桥平面布置图.png")

	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	img.Set(10, 10, color.RGBA{R: 30, G: 60, B: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	called := false
	res, err := ToMarkdownWithOptions(t.Context(), imgPath, Options{
		Vision: func(_ context.Context, prompt, dataURL string) (string, error) {
			called = true
			if !strings.Contains(prompt, "施工图纸") || !strings.HasPrefix(dataURL, "data:image/png;base64,") {
				t.Fatalf("unexpected prompt/dataURL: %q / %q", prompt, dataURL[:min(40, len(dataURL))])
			}
			return "## 1. 图纸基本信息\n- 图名：K1+200 跨河大桥总平面图\n- 环境：北侧有 110kV 高压架空线", nil
		},
	})
	if err != nil {
		t.Fatalf("ToMarkdownWithOptions error: %v", err)
	}
	if !called {
		t.Fatal("expected vision analyzer to be invoked")
	}
	if res.ParserLabel != "vision-drawing" {
		t.Fatalf("ParserLabel = %q, want vision-drawing", res.ParserLabel)
	}
	if !strings.Contains(res.Markdown, "120x80") || !strings.Contains(res.Markdown, "110kV 高压架空线") {
		t.Fatalf("unexpected markdown output:\n%s", res.Markdown)
	}
}

func TestToMarkdownDrawingWebPValidation(t *testing.T) {
	tmpDir := t.TempDir()
	webpPath := filepath.Join(tmpDir, "总平图.webp")
	// Minimal RIFF/WEBP header for http.DetectContentType
	webpStub := []byte("RIFF\x18\x00\x00\x00WEBPVP8 \x0c\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")
	if err := os.WriteFile(webpPath, webpStub, 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := ToMarkdownWithOptions(t.Context(), webpPath, Options{
		Vision: func(_ context.Context, _, dataURL string) (string, error) {
			if !strings.HasPrefix(dataURL, "data:image/webp;base64,") {
				t.Fatalf("expected webp data URL, got %s", dataURL[:min(32, len(dataURL))])
			}
			return "图名：施工总平面图（含临时便道与塔吊位置）", nil
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res.Markdown, "施工总平面图") {
		t.Fatalf("unexpected markdown: %s", res.Markdown)
	}
}

func TestParseCalcWorkbookMultiSheetBOQSummary(t *testing.T) {
	var rowsXML strings.Builder
	for i := 1; i <= 150; i++ {
		fmt.Fprintf(&rowsXML, `<table:table-row>
			<table:table-cell office:value-type="string"><text:p>010101%03d</text:p></table:table-cell>
			<table:table-cell office:value-type="string"><text:p>钻孔灌注桩 C35 混凝土 #%d</text:p></table:table-cell>
			<table:table-cell office:value-type="string"><text:p>桩径1.2m，HRB400钢筋笼，水下C35</text:p></table:table-cell>
			<table:table-cell office:value-type="string"><text:p>m3</text:p></table:table-cell>
			<table:table-cell office:value-type="float" office:value="%d"><text:p>%d</text:p></table:table-cell>
		</table:table-row>`, i, i, i*10, i*10)
	}

	fods := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<office:document xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
                 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"
                 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0">
  <office:body>
    <office:spreadsheet>
      <table:table table:name="分部分项工程量清单">
        <table:table-row>
          <table:table-cell office:value-type="string"><text:p>项目编码</text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>项目名称</text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>项目特征</text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>计量单位</text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>工程量</text:p></table:table-cell>
        </table:table-row>
        <table:table-row>
          <table:table-cell office:value-type="string"><text:p></text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>一、桩基工程</text:p></table:table-cell>
        </table:table-row>
        %s
      </table:table>
      <table:table table:name="主要材料设备表">
        <table:table-row>
          <table:table-cell office:value-type="string"><text:p>序号</text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>材料名称</text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>规格型号</text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>单位</text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>数量</text:p></table:table-cell>
        </table:table-row>
        <table:table-row>
          <table:table-cell office:value-type="string"><text:p>1</text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>带肋钢筋</text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>HRB400E</text:p></table:table-cell>
          <table:table-cell office:value-type="string"><text:p>t</text:p></table:table-cell>
          <table:table-cell office:value-type="float" office:value="580"><text:p>580</text:p></table:table-cell>
        </table:table-row>
      </table:table>
    </office:spreadsheet>
  </office:body>
</office:document>`, rowsXML.String())

	summaryMD, fullMD, err := parseCalcWorkbookWithSummary(t.Context(), "跨河大桥工程量清单.xlsx", strings.NewReader(fods))
	if err != nil {
		t.Fatalf("parseCalcWorkbookWithSummary error: %v", err)
	}
	if !strings.Contains(summaryMD, "## 工程量清单工作表目录") ||
		!strings.Contains(summaryMD, "分部分项工程量清单") ||
		!strings.Contains(summaryMD, "主要材料设备表") ||
		!strings.Contains(summaryMD, "C35") ||
		!strings.Contains(summaryMD, "HRB400") {
		t.Fatalf("unexpected summary markdown:\n%s", summaryMD)
	}
	if fullMD == "" || !strings.Contains(fullMD, "#150") {
		t.Fatalf("expected full markdown archive for 150+ rows, got len=%d", len(fullMD))
	}
	if len(summaryMD) >= len(fullMD) {
		t.Fatalf("expected compressed summary (%d bytes) to be smaller than full table (%d bytes)", len(summaryMD), len(fullMD))
	}
}
