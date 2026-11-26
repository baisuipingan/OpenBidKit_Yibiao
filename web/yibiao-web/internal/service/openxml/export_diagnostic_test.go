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
	result := &Result{
		Error: "failure at /private/temp/staged-file.docx", ErrorKind: "environment", Output: "/private/output.docx",
		Raw: json.RawMessage(`{"path":"/private/result.json","secret":"private-credential"}`),
	}
	opts := ExecuteOptions{
		Files:           map[string]string{"template.docx": "/private/input.docx"},
		JobFiles:        map[string]string{"asset.png": "/private/image.png"},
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
	if info.Action != "render-restricted-html-docx" || !info.Request.BusinessTemplate ||
		info.Request.StagedJobFiles != 1 || info.Request.WorkspaceFiles != 1 || info.Request.ExpectedOutputs != 1 ||
		info.Request.HTMLBytes == 0 || !info.Result.Received || info.Result.OK || info.Result.ErrorKind != "environment" {
		t.Fatalf("incorrect converter diagnostic: %+v", info)
	}
	if info := describeExportFailure("unapproved", "test-job", "result", request, opts, result); info != nil {
		t.Fatalf("unexpected diagnostic for unrelated action: %+v", info)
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
