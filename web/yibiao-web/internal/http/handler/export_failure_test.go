package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/export"
	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestDocumentExportFailureRetainsOrderedPreflightIssues(t *testing.T) {
	const privateBody = "SYNTHETIC-PRIVATE-BODY"
	sections := []export.Section{
		{NodeID: "table", Number: "2", Level: 1, Title: "泵站", Content: openxml.RestrictedBodyPrefix +
			`<table data-yb-preset="` + privateBody + `"><tr><td>` + privateBody + `</td></tr></table>`},
		{NodeID: "valid", Number: "3", Level: 1, Title: "工程措施", Content: "合成段落"},
		{NodeID: "figure", Number: "4", Level: 1, Title: "排水", BaseStyle: true, Content: openxml.RestrictedBodyPrefix +
			`<figure data-yb-size="wide"><figcaption>` + privateBody + `</figcaption></figure>`},
	}
	want := []export.SectionBodyIssue{
		{SectionID: "table", Number: "2", Title: "泵站", Problem: "正文表格样式不受支持"},
		{SectionID: "figure", Number: "4", Title: "排水", Problem: "正文 figure 须包含一张图片及至多一条图注"},
	}
	for _, scope := range []struct {
		name   string
		aiOnly bool
	}{{"full", false}, {"ai-only", true}} {
		t.Run(scope.name, func(t *testing.T) {
			_, err := new(export.Service).ExportWord(t.Context(), export.Request{Sections: sections, AIOnlyFormat: scope.aiOnly})
			if !errors.Is(err, export.ErrInvalidSectionBody) {
				t.Fatalf("invalid chapters passed preflight: %v", err)
			}
			failure := documentExportFailure(err, nil, scope.name)
			files := make(map[string][]byte)
			if err := addDocumentExportFailureFiles(files, failure); err != nil {
				t.Fatal(err)
			}
			metadata := files[exportFailureMetadataFile]
			var saved service.DocumentExportFailure
			if err := json.Unmarshal(metadata, &saved); err != nil {
				t.Fatal(err)
			}
			if saved.Phase != "inspect" || saved.SectionID != want[0].SectionID || !reflect.DeepEqual(saved.SectionIssues, want) {
				t.Fatalf("incorrect repair snapshot: %s", metadata)
			}
			label := saved.Message
			first, second := strings.Index(label, "2 泵站"), strings.Index(label, "4 排水")
			if !strings.Contains(label, "2 个正文格式无效的小节") || first < 0 || second <= first {
				t.Fatalf("incorrect export error label: %q", label)
			}
			if len(files) != 1 || bytes.Contains(metadata, []byte(privateBody)) {
				t.Fatalf("preflight persisted source markup: %s", metadata)
			}
		})
	}
}

func TestReplaceDocumentExportFailureFilesDropsPriorOptionalEvidence(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	first := service.DocumentExportFailure{
		ID: "saved-failure", Phase: "convert", Format: json.RawMessage(`{"page":{"page_number_start":21}}`),
		Markup: "<p>previous document</p>", Helper: &service.ExportHelperFailure{
			Action: "render-restricted-html-docx", Diagnostic: &openxml.ExportDiagnostic{Action: "render-restricted-html-docx"},
		},
	}
	if err := replaceDocumentExportFailureFiles(root, first); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{exportFailureHTMLFile, exportFailureHelperFile} {
		if _, err := root.Stat(name); err != nil {
			t.Fatal(err)
		}
	}

	next := service.DocumentExportFailure{ID: first.ID, Phase: "inspect", Format: first.Format}
	if err := replaceDocumentExportFailureFiles(root, next); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{exportFailureHTMLFile, exportFailureHelperFile} {
		if _, err := root.Stat(name); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("old diagnostic %s remains: %v", name, err)
		}
	}
	data, err := root.ReadFile(exportFailureMetadataFile)
	if err != nil {
		t.Fatal(err)
	}
	var saved service.DocumentExportFailure
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.ID != first.ID || saved.Phase != "inspect" || string(saved.Format) == "" {
		t.Fatalf("wrong replacement metadata: %+v", saved)
	}
}
