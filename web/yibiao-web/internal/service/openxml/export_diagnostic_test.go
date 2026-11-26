package openxml

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExportDiagnosticAllowlist(t *testing.T) {
	request := map[string]any{
		"html":              "<p>private document body</p>",
		"whole_document":    true,
		"toc_measure":       true,
		"business_template": map[string]any{"input": "/private/template.docx"},
		"export_format":     map[string]any{"api_key": "private-credential"},
		"output":            "/private/output.docx",
	}
	result := &Result{
		Error: "failure at /private/temp/staged-file.docx", ErrorKind: "environment", Output: "/private/output.docx",
		Raw: json.RawMessage(`{"path":"/private/result.json","secret":"private-credential"}`),
	}
	info := describeExportFailure("render-restricted-html-docx", request, map[string]string{"asset.png": "/private/image.png"}, result)
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private") {
		t.Fatalf("converter diagnostic includes data outside its allowlist: %s", raw)
	}
	if info.Action != "render-restricted-html-docx" || !info.Request.BusinessTemplate ||
		info.Request.StagedJobFiles != 1 || info.Request.HTMLBytes == 0 || info.Result.OK || info.Result.ErrorKind != "environment" {
		t.Fatalf("incorrect converter diagnostic: %+v", info)
	}
	if info := describeExportFailure("unapproved", request, nil, result); info != nil {
		t.Fatalf("unexpected diagnostic for unrelated action: %+v", info)
	}
}
