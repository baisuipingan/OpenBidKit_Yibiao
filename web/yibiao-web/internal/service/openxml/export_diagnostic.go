package openxml

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ExportDiagnostic describes the converter request and result using only
// action-specific options and counts. The repair workspace supplies the export
// format and assembled HTML separately.
type ExportDiagnostic struct {
	Action  string                  `json:"action"`
	JobID   string                  `json:"jobId,omitempty"`
	Stage   string                  `json:"stage,omitempty"`
	Request ExportDiagnosticRequest `json:"request"`
	Result  ExportDiagnosticResult  `json:"result"`
	Files   ExportDiagnosticFiles   `json:"files"`
}

type ExportDiagnosticRequest struct {
	WholeDocument     bool                        `json:"wholeDocument,omitempty"`
	MeasureTOC        bool                        `json:"measureToc,omitempty"`
	HTMLBytes         int                         `json:"htmlBytes,omitempty"`
	BusinessTemplate  bool                        `json:"businessTemplate,omitempty"`
	ChromeAssets      bool                        `json:"chromeAssets,omitempty"`
	WorkspaceFiles    int                         `json:"workspaceFiles,omitempty"`
	StagedJobFiles    int                         `json:"stagedJobFiles,omitempty"`
	ExpectedOutputs   int                         `json:"expectedOutputs,omitempty"`
	InputFileBytes    int64                       `json:"inputFileBytes,omitempty"`
	InputFileTypes    map[string]int              `json:"inputFileTypes,omitempty"`
	OutputFileTypes   map[string]int              `json:"outputFileTypes,omitempty"`
	PageNumbers       int                         `json:"pageNumbers,omitempty"`
	PageRefs          int                         `json:"pageRefs,omitempty"`
	PageNumberFields  []ExportDiagnosticPageField `json:"pageNumberFields,omitempty"`
	PageRefFields     []ExportDiagnosticPageField `json:"pageRefFields,omitempty"`
	TruncatedTOC      bool                        `json:"truncatedTocFields,omitempty"`
	FlattenPageRefs   bool                        `json:"flattenPageRefs,omitempty"`
	FieldValues       int                         `json:"fieldValues,omitempty"`
	RemovedRows       int                         `json:"removedRows,omitempty"`
	MissingInputFiles []string                    `json:"missingInputFiles,omitempty"`
}

type ExportDiagnosticPageField struct {
	Bookmark string `json:"bookmark"`
	Page     string `json:"page"`
}

type ExportDiagnosticFiles struct {
	WorkspaceInputs []string `json:"workspaceInputs,omitempty"`
	JobInputs       []string `json:"jobInputs,omitempty"`
	Outputs         []string `json:"outputs,omitempty"`
	JobID           string   `json:"jobId,omitempty"`
}

type ExportDiagnosticResult struct {
	Received             bool   `json:"received"`
	OK                   bool   `json:"ok"`
	ErrorKind            string `json:"errorKind,omitempty"`
	BlockCount           *int   `json:"blockCount,omitempty"`
	TOCMissingCount      *int   `json:"tocMissingCount,omitempty"`
	PageRefsMissingCount *int   `json:"pageRefsMissingCount,omitempty"`
}

func isExportDiagnosticAction(action string) bool {
	switch action {
	case "render-restricted-html-docx", "fill-toc-page-numbers", "fill-template-fields":
		return true
	default:
		return false
	}
}

func describeExportFailure(action, jobID, stage string, request map[string]any, opts ExecuteOptions, result *Result) *ExportDiagnostic {
	if !isExportDiagnosticAction(action) {
		return nil
	}
	info := ExportDiagnostic{Action: action, JobID: jobID, Stage: stage}
	info.Request.InputFileTypes, info.Request.OutputFileTypes, info.Request.InputFileBytes = exportDiagnosticFileSummary(opts)
	info.Request.MissingInputFiles = exportDiagnosticMissingFiles(opts)
	info.Files = ExportDiagnosticFiles{
		WorkspaceInputs: exportDiagnosticFileNames(opts.Files),
		JobInputs:       exportDiagnosticFileNames(opts.JobFiles),
		Outputs:         exportDiagnosticOutputNames(opts),
		JobID:           jobID,
	}
	switch action {
	case "render-restricted-html-docx":
		info.Request.WholeDocument, _ = request["whole_document"].(bool)
		info.Request.MeasureTOC, _ = request["toc_measure"].(bool)
		html, _ := request["html"].(string)
		info.Request.HTMLBytes = len(html)
		info.Request.BusinessTemplate = request["business_template"] != nil
		info.Request.ChromeAssets = request["chrome_assets"] != nil
		if info.Request.MeasureTOC {
			if toc, ok := resultOutputSection(result, "toc"); ok {
				fields, _ := toc["entries"].([]any)
				info.Request.PageNumbers = len(fields)
				info.Request.PageNumberFields = exportDiagnosticBookmarkFields(fields)
				info.Request.TruncatedTOC = len(fields) > len(info.Request.PageNumberFields)
			}
		}
	case "fill-toc-page-numbers":
		pages, _ := request["page_numbers"].(map[string]string)
		refs, _ := request["page_refs"].(map[string]string)
		info.Request.PageNumbers, info.Request.PageRefs = len(pages), len(refs)
		info.Request.PageNumberFields = exportDiagnosticPageFields(pages)
		info.Request.PageRefFields = exportDiagnosticPageFields(refs)
		info.Request.FlattenPageRefs, _ = request["flatten_page_refs"].(bool)
	case "fill-template-fields":
		values, _ := request["values"].([]map[string]any)
		rows, _ := request["remove_row_field_ids"].([]string)
		info.Request.FieldValues, info.Request.RemovedRows = len(values), len(rows)
	}
	info.Request.WorkspaceFiles = len(opts.Files)
	info.Request.StagedJobFiles = len(opts.JobFiles)
	info.Request.ExpectedOutputs = len(opts.CollectBack) + len(opts.CollectJobFiles)
	if result != nil {
		info.Result.Received, info.Result.OK, info.Result.BlockCount = true, result.OK, result.BlockCount
		if output, ok := resultOutputSection(result, "toc"); ok {
			info.Result.TOCMissingCount = diagnosticCount(output["missingCount"])
		}
		if output, ok := resultOutputSection(result, "pageRefs"); ok {
			info.Result.PageRefsMissingCount = diagnosticCount(output["missingCount"])
		}
		if result.ErrorKind == "environment" {
			info.Result.ErrorKind = result.ErrorKind
		}
	}
	return &info
}

func exportDiagnosticFileSummary(opts ExecuteOptions) (map[string]int, map[string]int, int64) {
	inputTypes := make(map[string]int)
	outputTypes := make(map[string]int)
	var inputBytes int64
	for _, files := range []map[string]string{opts.Files, opts.JobFiles} {
		for name, path := range files {
			inputTypes[exportDiagnosticFileType(name)]++
			if fileInfo, err := os.Stat(path); err == nil && fileInfo.Mode().IsRegular() {
				inputBytes += fileInfo.Size()
			}
		}
	}
	for _, files := range []map[string]string{opts.CollectBack, opts.CollectJobFiles} {
		for name := range files {
			outputTypes[exportDiagnosticFileType(name)]++
		}
	}
	return inputTypes, outputTypes, inputBytes
}

func diagnosticCount(value any) *int {
	count, ok := value.(float64)
	if !ok || count < 0 || count != float64(int(count)) || count > 1000000 {
		return nil
	}
	result := int(count)
	return &result
}

func exportDiagnosticMissingFiles(opts ExecuteOptions) []string {
	missing := make([]string, 0)
	for _, files := range []map[string]string{opts.Files, opts.JobFiles} {
		for name, path := range files {
			if _, err := os.Stat(path); err != nil && diagnosticPathName(name) != "" {
				missing = append(missing, name)
			}
		}
	}
	slices.Sort(missing)
	return slices.Compact(missing)
}

func exportDiagnosticFileType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".docx", ".doc", ".pdf", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg", ".json", ".html", ".htm", ".txt":
		return strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
	default:
		return "other"
	}
}

func exportDiagnosticPageFields(values map[string]string) []ExportDiagnosticPageField {
	bookmarks := make([]string, 0, len(values))
	for bookmark := range values {
		if isGeneratedPageBookmark(bookmark) {
			bookmarks = append(bookmarks, bookmark)
		}
	}
	slices.Sort(bookmarks)
	fields := make([]ExportDiagnosticPageField, 0, min(len(bookmarks), 50))
	for _, bookmark := range bookmarks {
		page := values[bookmark]
		if !allASCIIDigits(page) {
			continue
		}
		fields = append(fields, ExportDiagnosticPageField{Bookmark: bookmark, Page: page})
		if len(fields) == 50 {
			break
		}
	}
	return fields
}

func exportDiagnosticBookmarkFields(values []any) []ExportDiagnosticPageField {
	bookmarks := make([]string, 0, len(values))
	for _, value := range values {
		entry, ok := value.(map[string]any)
		if !ok {
			continue
		}
		bookmark, _ := entry["bookmark"].(string)
		if isGeneratedPageBookmark(bookmark) {
			bookmarks = append(bookmarks, bookmark)
		}
	}
	slices.Sort(bookmarks)
	fields := make([]ExportDiagnosticPageField, 0, min(len(bookmarks), 50))
	for _, bookmark := range bookmarks[:min(len(bookmarks), 50)] {
		fields = append(fields, ExportDiagnosticPageField{Bookmark: bookmark})
	}
	return fields
}

func exportDiagnosticFileNames(files map[string]string) []string {
	names := make([]string, 0, min(len(files), 100))
	for name := range files {
		if diagnosticPathName(name) != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if len(names) > 100 {
		names = names[:100]
	}
	return names
}

func exportDiagnosticOutputNames(opts ExecuteOptions) []string {
	names := make([]string, 0, len(opts.CollectBack)+len(opts.CollectJobFiles))
	for name := range opts.CollectBack {
		if diagnosticPathName(name) != "" {
			names = append(names, name)
		}
	}
	for name := range opts.CollectJobFiles {
		if diagnosticPathName(name) != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func diagnosticPathName(value string) string {
	if value == "" || len(value) > 160 || strings.Contains(value, `\`) || !filepath.IsLocal(filepath.FromSlash(value)) {
		return ""
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return ""
		}
	}
	return value
}

func resultOutputSection(result *Result, section string) (map[string]any, bool) {
	if result == nil {
		return nil, false
	}
	output, ok := result.Output.(map[string]any)
	if !ok {
		return nil, false
	}
	value, ok := output[section].(map[string]any)
	return value, ok
}

func isGeneratedPageBookmark(value string) bool {
	switch {
	case strings.HasPrefix(value, "_Toc"):
		suffix := strings.TrimPrefix(value, "_Toc")
		return len(suffix) <= 80 && allASCIIDigits(suffix)
	case strings.HasPrefix(value, "_YbP"):
		if len(value) < len("_YbPS") || (value[len("_YbP")] != 'S' && value[len("_YbP")] != 'E') {
			return false
		}
		return validHexBookmark(value[len("_YbPS"):])
	default:
		return false
	}
}

func validHexBookmark(value string) bool {
	if len(value) != 32 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func allASCIIDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}
