package openxml

// ExportDiagnostic describes the converter request and result using only
// action-specific options and counts. The repair workspace supplies the export
// format and assembled HTML separately.
type ExportDiagnostic struct {
	Action  string                  `json:"action"`
	JobID   string                  `json:"jobId,omitempty"`
	Stage   string                  `json:"stage,omitempty"`
	Request ExportDiagnosticRequest `json:"request"`
	Result  ExportDiagnosticResult  `json:"result"`
}

type ExportDiagnosticRequest struct {
	WholeDocument    bool `json:"wholeDocument,omitempty"`
	MeasureTOC       bool `json:"measureToc,omitempty"`
	HTMLBytes        int  `json:"htmlBytes,omitempty"`
	BusinessTemplate bool `json:"businessTemplate,omitempty"`
	ChromeAssets     bool `json:"chromeAssets,omitempty"`
	WorkspaceFiles   int  `json:"workspaceFiles,omitempty"`
	StagedJobFiles   int  `json:"stagedJobFiles,omitempty"`
	ExpectedOutputs  int  `json:"expectedOutputs,omitempty"`
	PageNumbers      int  `json:"pageNumbers,omitempty"`
	PageRefs         int  `json:"pageRefs,omitempty"`
	FlattenPageRefs  bool `json:"flattenPageRefs,omitempty"`
	FieldValues      int  `json:"fieldValues,omitempty"`
	RemovedRows      int  `json:"removedRows,omitempty"`
}

type ExportDiagnosticResult struct {
	Received   bool   `json:"received"`
	OK         bool   `json:"ok"`
	ErrorKind  string `json:"errorKind,omitempty"`
	BlockCount *int   `json:"blockCount,omitempty"`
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
	switch action {
	case "render-restricted-html-docx":
		info.Request.WholeDocument, _ = request["whole_document"].(bool)
		info.Request.MeasureTOC, _ = request["toc_measure"].(bool)
		html, _ := request["html"].(string)
		info.Request.HTMLBytes = len(html)
		info.Request.BusinessTemplate = request["business_template"] != nil
		info.Request.ChromeAssets = request["chrome_assets"] != nil
	case "fill-toc-page-numbers":
		pages, _ := request["page_numbers"].(map[string]string)
		refs, _ := request["page_refs"].(map[string]string)
		info.Request.PageNumbers, info.Request.PageRefs = len(pages), len(refs)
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
		if result.ErrorKind == "environment" {
			info.Result.ErrorKind = result.ErrorKind
		}
	}
	return &info
}
