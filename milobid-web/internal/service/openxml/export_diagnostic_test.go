package openxml

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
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
	tocEntries := make([]any, 55)
	for i := range tocEntries {
		tocEntries[i] = map[string]any{"bookmark": fmt.Sprintf("_Toc%d", 900-i), "afterToc": i%2 == 1}
	}
	result := &Result{
		Error: "failure at /private/temp/staged-file.docx", ErrorKind: "environment",
		Output: map[string]any{
			"toc":      map[string]any{"entries": tocEntries},
			"pageRefs": map[string]any{"missingCount": float64(2)},
		},
		Raw: json.RawMessage(`{"path":"/private/result.json","secret":"private-credential"}`),
	}
	opts := ExecuteOptions{
		Files: map[string]string{
			"template.docx":  "/private/input.docx",
			"../secret.docx": "/private/must-not-be-copied.docx",
		},
		JobFiles:        map[string]string{"assets/figure.png": "/private/image.png"},
		CollectJobFiles: map[string]string{"document.docx": "/private/output.docx"},
	}
	info := describeExportFailure("render-restricted-html-docx", "test-job", "result", request, opts, result)
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private") {
		t.Fatalf("converter diagnostic includes data outside its allowlist: %s", raw)
	}
	if info.Action != "render-restricted-html-docx" || !info.Request.BusinessTemplate || !info.Request.MeasureTOC ||
		info.Request.StagedJobFiles != 1 || info.Request.WorkspaceFiles != 2 || info.Request.ExpectedOutputs != 1 ||
		info.Request.HTMLBytes == 0 || info.Request.PageNumbers != 55 || !info.Request.TruncatedTOC ||
		len(info.Request.PageNumberFields) != 50 || info.Request.PageNumberFields[0].Bookmark != "_Toc846" ||
		!info.Result.Received || info.Result.OK || info.Result.ErrorKind != "environment" ||
		info.Result.PageRefsMissingCount == nil || *info.Result.PageRefsMissingCount != 2 ||
		!reflect.DeepEqual(info.Files.WorkspaceInputs, []string{"template.docx"}) ||
		!reflect.DeepEqual(info.Files.JobInputs, []string{"assets/figure.png"}) ||
		!reflect.DeepEqual(info.Files.Outputs, []string{"document.docx"}) {
		t.Fatalf("incorrect converter diagnostic: %+v", info)
	}

	pageRequest := map[string]any{
		"page_numbers":      map[string]string{"_Toc20": "4", "external-bookmark": "9", "_Toc10": "no-page"},
		"page_refs":         map[string]string{"_YbPS00112233445566778899aabbccddeeff": "3", "_YbPEffeeddccbbaa99887766554433221100": "7", "_YbP18": "6", "caller-bookmark": "7"},
		"flatten_page_refs": true,
	}
	pageInfo := describeExportFailure("fill-toc-page-numbers", "pages-job", "result", pageRequest, ExecuteOptions{}, result)
	if !reflect.DeepEqual(pageInfo.Request.PageNumberFields, []ExportDiagnosticPageField{{Bookmark: "_Toc20", Page: "4"}}) ||
		!reflect.DeepEqual(pageInfo.Request.PageRefFields, []ExportDiagnosticPageField{
			{Bookmark: "_YbPEffeeddccbbaa99887766554433221100", Page: "7"},
			{Bookmark: "_YbPS00112233445566778899aabbccddeeff", Page: "3"},
		}) {
		t.Fatalf("page diagnostics included a non-generated bookmark or non-numeric page: %+v", pageInfo.Request)
	}

	if info := describeExportFailure("unapproved", "test-job", "result", request, opts, result); info != nil {
		t.Fatalf("unexpected diagnostic for unrelated action: %+v", info)
	}
}

func TestExportDiagnosticFileTypesAndMissingInputs(t *testing.T) {
	root := t.TempDir()
	good := filepath.Join(root, "source.docx")
	if err := os.WriteFile(good, []byte("synthetic docx bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	info := describeExportFailure("fill-toc-page-numbers", "test-job", "prepare", map[string]any{}, ExecuteOptions{
		JobFiles: map[string]string{"source.docx": good, "missing.png": filepath.Join(root, "missing.png")},
	}, nil)
	if info.Request.InputFileBytes != int64(len("synthetic docx bytes")) ||
		info.Request.InputFileTypes["docx"] != 1 || info.Request.InputFileTypes["png"] != 1 ||
		!reflect.DeepEqual(info.Request.MissingInputFiles, []string{"missing.png"}) {
		t.Fatalf("incorrect staged input diagnostics: %+v", info.Request)
	}
}

func TestExportJobDiagnosticSurvivesCleanup(t *testing.T) {
	for _, item := range []struct {
		name, result, stage string
		respond, ok         bool
		workspaceOutput     bool
	}{
		{name: "timeout", stage: "timeout"},
		{name: "missing result", respond: true, stage: "result"},
		{name: "invalid result", respond: true, result: "{", stage: "result"},
		{name: "inconsistent success", respond: true, ok: true, result: `{"ok":false}`, stage: "result"},
		{name: "missing output", respond: true, ok: true, result: `{"ok":true}`, stage: "output"},
		{name: "missing workspace output", respond: true, ok: true, result: `{"ok":true}`, stage: "output", workspaceOutput: true},
		{name: "explicit failure", respond: true, result: `{"ok":false,"error":"fixture failure"}`, stage: "result"},
	} {
		t.Run(item.name, func(t *testing.T) {
			workdir := t.TempDir()
			in, send := io.Pipe()
			recv, out := io.Pipe()
			defer recv.Close()
			defer send.Close()
			mockDone := make(chan error, 1)
			go func() {
				defer in.Close()
				line, err := bufio.NewReader(in).ReadBytes('\n')
				if err != nil {
					mockDone <- err
					return
				}
				var signal struct{ Job string }
				if err := json.Unmarshal(line, &signal); err != nil {
					mockDone <- err
					return
				}
				if item.result != "" {
					path := filepath.Join(workdir, "openxml-jobs", signal.Job, "result.json")
					if err := os.WriteFile(path, []byte(item.result), 0o600); err != nil {
						mockDone <- err
						return
					}
				}
				if item.respond {
					_, err = fmt.Fprintf(out, "{\"v\":1,\"type\":\"done\",\"job\":%q,\"ok\":%t}\n", signal.Job, item.ok)
				}
				mockDone <- err
			}()
			defer out.Close()
			worker := &helperProc{stdin: send, stdout: bufio.NewReader(recv), workdir: workdir}
			request := map[string]any{"action": "fill-toc-page-numbers", "flatten_page_refs": true}
			output := map[string]string{"output.docx": filepath.Join(workdir, "collected.docx")}
			opts := ExecuteOptions{CollectJobFiles: output}
			if item.workspaceOutput {
				opts = ExecuteOptions{CollectBack: output}
			}
			_, err := worker.execute(t.Context(), "fill-toc-page-numbers", request, 100*time.Millisecond, opts, slog.Default())
			if mockErr := <-mockDone; mockErr != nil {
				t.Fatal(mockErr)
			}
			var actionErr *ActionError
			if !errors.As(err, &actionErr) || actionErr.Diagnostic == nil {
				t.Fatalf("missing converter failure: %v", err)
			}
			diag := actionErr.Diagnostic
			if diag.Action != "fill-toc-page-numbers" || diag.Stage != item.stage || diag.JobID == "" ||
				!diag.Request.FlattenPageRefs || diag.Request.ExpectedOutputs != 1 ||
				diag.Result.Received != (item.result != "" && item.result != "{") || diag.Result.OK != (item.result == `{"ok":true}`) {
				t.Fatalf("incorrect conversion evidence: %+v", diag)
			}
			if item.stage == "timeout" && !errors.Is(err, ErrJobTimeout) {
				t.Fatalf("lost original timeout: %v", err)
			}
			jobs, err := os.ReadDir(filepath.Join(workdir, "openxml-jobs"))
			if err != nil || len(jobs) != 0 {
				t.Fatalf("temporary converter job was retained: %v %v", jobs, err)
			}
		})
	}
}
