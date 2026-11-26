package handler

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/export"
	"github.com/patrick/yibiao-web/internal/service/openxml"
)

const (
	exportFailureMetadataFile = "export-failure.json"
	exportFailureHelperFile   = "export-failure-helper.json"
	exportFailureHTMLFile     = "export-failure-assembled.html"
)

func documentExportFailure(err error, format json.RawMessage, scope string) service.DocumentExportFailure {
	if len(format) == 0 {
		format = json.RawMessage("{}")
	}
	snapshot := service.DocumentExportFailure{Message: err.Error(), Scope: scope, Format: format, Phase: "prepare"}
	var invalidBody *export.InvalidSectionBodyError
	if errors.As(err, &invalidBody) {
		snapshot.SectionID = invalidBody.Issues[0].SectionID
		snapshot.SectionIssues = invalidBody.Issues
	}
	var exportFailure *export.Failure
	if errors.As(err, &exportFailure) {
		snapshot.Phase, snapshot.Markup = exportFailure.Phase, exportFailure.HTML
	}
	var helperFailure *openxml.ActionError
	if errors.As(err, &helperFailure) {
		snapshot.Helper = &service.ExportHelperFailure{
			Action: helperFailure.Action, Kind: helperFailure.Kind, Diagnostic: helperFailure.Diagnostic,
		}
	}
	return snapshot
}

func addDocumentExportFailureFiles(files map[string][]byte, failure service.DocumentExportFailure) error {
	if failure.Helper != nil && failure.Helper.Diagnostic != nil {
		helper := *failure.Helper
		data, err := json.MarshalIndent(helper.Diagnostic, "", "  ")
		if err != nil {
			return err
		}
		files[exportFailureHelperFile] = data
		helper.Diagnostic = nil
		failure.Helper = &helper
	}
	metadata, err := json.MarshalIndent(failure, "", "  ")
	if err != nil {
		return err
	}
	files[exportFailureMetadataFile] = metadata
	if failure.Markup != "" {
		files[exportFailureHTMLFile] = []byte(failure.Markup)
	}
	return nil
}

func replaceDocumentExportFailureFiles(root *os.Root, failure service.DocumentExportFailure) error {
	files := make(map[string][]byte, 3)
	if err := addDocumentExportFailureFiles(files, failure); err != nil {
		return err
	}
	// The validator updates these files before returning to the model. Remove
	// every previous file first so missing optional files never look current.
	for _, name := range []string{exportFailureMetadataFile, exportFailureHelperFile, exportFailureHTMLFile} {
		if err := root.RemoveAll(name); err != nil {
			return err
		}
	}
	for _, name := range []string{exportFailureHelperFile, exportFailureHTMLFile, exportFailureMetadataFile} {
		if data, ok := files[name]; ok {
			if err := root.WriteFile(name, data, 0o600); err != nil {
				return err
			}
		}
	}
	return nil
}
