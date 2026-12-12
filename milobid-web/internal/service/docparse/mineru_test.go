package docparse

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMinerUDesktopProtocols(t *testing.T) {
	for _, provider := range []string{MinerUAgentParser, MinerUAccurateParser} {
		t.Run(provider, func(t *testing.T) {
			accurate := provider == MinerUAccurateParser
			const fileName, token, input = "招标原件.pdf", "fixture-token", "fake PDF bytes"
			const markdown = "# 给定正文\n\n![图](<https://example.com/image a.png> \"说明\")\n<img src=\"local.png\">\n\n| 字段 | 数值 |"
			archive := testMinerUZip(t, map[string]string{"alternate.md": "不得选中", "nested/FULL.md": markdown})
			var requested, uploaded, polled, downloaded atomic.Int32
			dataID := ""
			var fixture *httptest.Server
			fixture = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				expect := http.MethodGet
				auth := ""
				switch r.URL.Path {
				case agentCreatePath, accurateCreatePath:
					expect = http.MethodPost
				case "/signed-upload":
					expect = http.MethodPut
				}
				if accurate && (r.URL.Path == accurateCreatePath || r.URL.Path == accuratePollPath+"batch-1") {
					auth = "Bearer " + token
				}
				if r.Method != expect || r.Header.Get("Authorization") != auth {
					t.Errorf("%v method/authentication mismatch", r.URL.Path)
				}
				reply := func(data any) {
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
				}
				switch r.URL.Path {
				case agentCreatePath, accurateCreatePath:
					requested.Add(1)
					var body struct {
						FileName string `json:"file_name"`
						IsOCR    bool   `json:"is_ocr"`
						Language string `json:"language"`
						Table    bool   `json:"enable_table"`
						Formula  bool   `json:"enable_formula"`
						Model    string `json:"model_version"`
						Files    []struct {
							Name  string `json:"name"`
							ID    string `json:"data_id"`
							IsOCR bool   `json:"is_ocr"`
						} `json:"files"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil ||
						body.Language != "ch" || !body.Table || !body.Formula || r.Header.Get("Content-Type") != "application/json" {
						t.Errorf("unexpected metadata: %+v, %v", body, err)
					}
					uploadURL := fixture.URL + "/signed-upload?fixture=signature"
					if accurate {
						if r.URL.Path != accurateCreatePath || len(body.Files) != 1 || body.Model != "vlm" {
							t.Errorf("unexpected accurate metadata: %+v", body)
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						dataID = body.Files[0].ID
						if body.Files[0].Name != fileName || !body.Files[0].IsOCR || dataID == "" {
							t.Errorf("unexpected accurate file request: %+v", body.Files[0])
						}
						reply(map[string]any{"batch_id": "batch-1", "file_urls": []string{uploadURL}})
					} else {
						if r.URL.Path != agentCreatePath || body.FileName != fileName || !body.IsOCR || body.Model != "" {
							t.Errorf("unexpected agent metadata: %+v", body)
						}
						reply(map[string]any{"task_id": "task-1", "file_url": uploadURL})
					}
				case "/signed-upload":
					uploaded.Add(1)
					payload, err := io.ReadAll(r.Body)
					if err != nil || string(payload) != input || r.ContentLength != int64(len(input)) ||
						r.Header.Get("Content-Type") != "" || r.URL.Query().Get("fixture") != "signature" {
						t.Errorf("unexpected binary upload: %q, %v", payload, err)
					}
					w.WriteHeader(http.StatusNoContent)
				case agentPollPath + "task-1", accuratePollPath + "batch-1":
					state := "processing"
					if polled.Add(1) >= 2 {
						state = "done"
					}
					if accurate {
						reply(map[string]any{"extract_result": []map[string]string{
							{"file_name": "unrelated.pdf", "data_id": "other", "state": "failed"},
							{"file_name": fileName, "data_id": dataID, "state": state, "full_zip_url": fixture.URL + "/result"},
						}})
					} else {
						reply(map[string]any{"state": state, "markdown_url": fixture.URL + "/result"})
					}
				case "/result":
					downloaded.Add(1)
					if accurate {
						_, _ = w.Write(archive)
					} else {
						_, _ = io.WriteString(w, markdown)
					}
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer fixture.Close()
			file := filepath.Join(t.TempDir(), fileName)
			if err := os.WriteFile(file, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			parser := minerUParser{client: fixture.Client(), baseURL: fixture.URL, pollInterval: time.Millisecond}
			result, err := parser.parse(context.Background(), provider, file, token)
			want := "# 给定正文\n\n| 字段 | 数值 |"
			if err != nil || result.Markdown != want || result.ParserLabel != minerULabel(provider) {
				t.Fatalf("result %+v, %v", result, err)
			}
			if requested.Load() != 1 || uploaded.Load() != 1 || polled.Load() != 2 || downloaded.Load() != 1 {
				t.Fatalf("wrong request counts: create %d upload %d poll %d download %d", requested.Load(), uploaded.Load(), polled.Load(), downloaded.Load())
			}
		})
	}
}

func TestMinerUFailuresAndExtensionFallback(t *testing.T) {
	for _, tc := range []struct {
		provider, name, want string
	}{
		{MinerUAgentParser, "扫描.PDF", MinerUAgentParser},
		{MinerUAccurateParser, "演示.pptx", MinerUAccurateParser},
		{MinerUAgentParser, "导图.jpg", MinerUAgentParser},
		{MinerUAccurateParser, "导图.html", MinerUAccurateParser},
		{MinerUAgentParser, "导图.html", ""},
		{MinerUAccurateParser, "附件.xls", LocalParser},
		{MinerUAgentParser, "旧稿.wps", LocalParser},
		{MinerUAgentParser, "文本.markdown", LocalParser},
		{"mineru", "旧配置.docx", MinerUAccurateParser},
		{"", "未配置.docx", LocalParser},
	} {
		got, err := ParserForFile(tc.provider, tc.name)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s/%s = %q, %v", tc.provider, tc.name, got, err)
		}
	}

	var requests atomic.Int32
	fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "private error or signed URL")
	}))
	defer fixture.Close()
	p := minerUParser{client: fixture.Client(), baseURL: fixture.URL, pollInterval: time.Millisecond}
	if _, err := p.parse(context.Background(), MinerUAccurateParser, "doc.pdf", ""); err == nil || !strings.Contains(err.Error(), "Token") || requests.Load() != 0 {
		t.Fatalf("unconfigured accurate parser contacted provider: %v", err)
	}
	if _, err := p.parse(context.Background(), MinerUAgentParser, "doc.pdf", ""); err == nil ||
		!strings.Contains(err.Error(), "HTTP 403") || strings.Contains(err.Error(), "private error") || requests.Load() != 1 {
		t.Fatalf("authorization failure was not safely reported: %v", err)
	}
	if _, err := p.transferRequest(context.Background(), http.MethodGet, "http://example.com/secret", nil); err == nil {
		t.Fatal("accepted an insecure signed download")
	}

	if _, err := minerUMarkdownFromZip([]byte("invalid ZIP")); err == nil {
		t.Fatal("accepted an invalid ZIP")
	}
	data, err := minerUMarkdownFromZip(testMinerUZip(t, map[string]string{"alternate.md": "备用 Markdown"}))
	if err != nil || string(data) != "备用 Markdown" {
		t.Fatalf("ZIP should fall back to another Markdown file: %q, %v", data, err)
	}
}

func TestMinerUPollFailureAndCancellation(t *testing.T) {
	for _, state := range []string{"failed", "processing"} {
		fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]string{
				"state": state, "err_msg": "must not surface arbitrary response",
			}})
		}))
		ctx, cancel := context.WithTimeout(context.Background(), 125*time.Millisecond)
		p := minerUParser{client: fixture.Client(), baseURL: fixture.URL}
		_, err := p.poll(ctx, agentPollPath+"task", "", "x.pdf", "", time.Second)
		cancel()
		fixture.Close()
		if state == "failed" && (err == nil || err.Error() != "服务报告解析失败") {
			t.Errorf("failed task: %v", err)
		}
		if state == "processing" && (err == nil || !strings.Contains(err.Error(), "超时")) {
			t.Errorf("canceled polling: %v", err)
		}
	}
}

func testMinerUZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for name, data := range entries {
		file, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
