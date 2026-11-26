package handler

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"testing"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/openxml"
)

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
