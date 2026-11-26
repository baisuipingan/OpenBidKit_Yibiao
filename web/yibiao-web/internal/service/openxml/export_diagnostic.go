package openxml

// ExportDiagnostic describes the converter request and result using only
// action-specific options and counts. The repair workspace supplies the export
// format and assembled HTML separately.
type ExportDiagnostic struct {
	Action  string                  `json:"action"`
	Request ExportDiagnosticRequest `json:"request"`
	Result  ExportDiagnosticResult  `json:"result"`
}

type ExportDiagnosticRequest struct {
	WholeDocument    bool `json:"wholeDocument,omitempty"`
	MeasureTOC       bool `json:"measureToc,omitempty"`
	HTMLBytes        int  `json:"htmlBytes,omitempty"`
	BusinessTemplate bool `json:"businessTemplate,omitempty"`
	StagedJobFiles   int  `json:"stagedJobFiles,omitempty"`
	PageNumbers      int  `json:"pageNumbers,omitempty"`
	PageRefs         int  `json:"pageRefs,omitempty"`
	FieldValues      int  `json:"fieldValues,omitempty"`
	RemovedRows      int  `json:"removedRows,omitempty"`
}

type ExportDiagnosticResult struct {
	OK         bool   `json:"ok"`
	ErrorKind  string `json:"errorKind,omitempty"`
	BlockCount *int   `json:"blockCount,omitempty"`
}

func describeExportFailure(action string, request map[string]any, files map[string]string, result *Result) *ExportDiagnostic {
	info := ExportDiagnostic{Action: action}
	switch action {
	case "render-restricted-html-docx":
		info.Request.WholeDocument, _ = request["whole_document"].(bool)
		info.Request.MeasureTOC, _ = request["toc_measure"].(bool)
		html, _ := request["html"].(string)
		info.Request.HTMLBytes = len(html)
		info.Request.BusinessTemplate = request["business_template"] != nil
		info.Request.StagedJobFiles = len(files)
	case "fill-toc-page-numbers":
		pages, _ := request["page_numbers"].(map[string]string)
		refs, _ := request["page_refs"].(map[string]string)
		info.Request.PageNumbers, info.Request.PageRefs = len(pages), len(refs)
	case "fill-template-fields":
		values, _ := request["values"].([]map[string]any)
		rows, _ := request["remove_row_field_ids"].([]string)
		info.Request.FieldValues, info.Request.RemovedRows = len(values), len(rows)
	default:
		return nil
	}
	info.Result.OK, info.Result.BlockCount = result.OK, result.BlockCount
	if result.ErrorKind == "environment" {
		info.Result.ErrorKind = result.ErrorKind
	}
	return &info
}
