package export

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestWordFirstPageDifferentAppliesToFirstTemplatePageGroup(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("requires C# OpenXmlHelper")
	}
	word, err := openxml.NewClient(t.Context(), openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer word.Close()
	service := NewService(word, nil, t.TempDir(), slog.Default())
	const base = `<section data-yb-export-page-template="false"><p>人工内容</p></section>`
	const styled = `<section data-yb-export-template="true" data-yb-export-page-template="true"><h1>技术正文</h1><p>施工方案</p></section>`
	tests := []struct {
		name      string
		html      string
		twoColumn bool
		first     int
		disabled  bool
		report    bool
	}{
		{name: "whole document", html: styled, first: 0},
		{name: "first styled group after manual pages", html: base + styled + base + styled, first: 1},
		{name: "no styled group", html: base, first: -1},
		{name: "disabled", html: styled, disabled: true, first: -1},
		{name: "landscape and two columns", html: base + styled, twoColumn: true, first: 1},
		{name: "feasibility cover", html: styled, first: 0, report: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			page := map[string]any{
				"header_enabled": true, "header_text": "HEADER", "footer_enabled": true, "footer_text": "FOOTER",
				"page_number_enabled": true, "page_number_start": 7, "first_page_different": !test.disabled,
			}
			if test.twoColumn {
				page["orientation"], page["two_column"] = "landscape", true
			}
			format, err := json.Marshal(map[string]any{"page": page})
			if err != nil {
				t.Fatal(err)
			}
			req := Request{Format: format, AIOnlyFormat: true}
			if test.report {
				req.Feasibility = &FeasibilityReport{IncludeCover: true, ProjectName: "可研样例"}
			}
			content, _, _, err := service.exportFormatted(t.Context(), req, test.html, HTMLStats{}, false)
			if err != nil {
				t.Fatal(err)
			}
			sections := firstPageTestSections(t, content)
			if len(sections) == 0 || test.first >= len(sections) {
				t.Fatalf("missing expected section %d: %+v", test.first, sections)
			}
			for index, sec := range sections {
				if (sec.TitlePage != nil) != (index == test.first) {
					t.Fatalf("section %d first-page setting = %v, want section %d", index, sec.TitlePage != nil, test.first)
				}
				if index == test.first && (!hasFirstPageReference(sec.Headers) || !hasFirstPageReference(sec.Footers)) {
					t.Fatalf("section %d has no independent first-page header and footer", index)
				}
				if index == 0 && (sec.PageNumber == nil || sec.PageNumber.Start != 7) {
					t.Fatalf("document page numbering must still start at 7: %+v", sec.PageNumber)
				}
				if index != 0 && sec.PageNumber != nil {
					t.Fatalf("section %d restarts document page numbering", index)
				}
			}
		})
	}
}

type firstPageTestReference struct {
	Type string `xml:"type,attr"`
}

type firstPageTestSection struct {
	TitlePage  *struct{}                `xml:"titlePg"`
	Headers    []firstPageTestReference `xml:"headerReference"`
	Footers    []firstPageTestReference `xml:"footerReference"`
	PageNumber *struct {
		Start int `xml:"start,attr"`
	} `xml:"pgNumType"`
}

func hasFirstPageReference(references []firstPageTestReference) bool {
	for _, reference := range references {
		if reference.Type == "first" {
			return true
		}
	}
	return false
}

func firstPageTestSections(t *testing.T, data []byte) []firstPageTestSection {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	file, err := archive.Open("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoder := xml.NewDecoder(file)
	var sections []firstPageTestSection
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return sections
		}
		if err != nil {
			t.Fatal(err)
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "sectPr" {
			var section firstPageTestSection
			if err := decoder.DecodeElement(&section, &start); err != nil {
				t.Fatal(err)
			}
			sections = append(sections, section)
		}
	}
}
