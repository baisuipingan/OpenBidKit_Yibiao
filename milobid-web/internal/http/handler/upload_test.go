package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/labstack/echo/v4"
	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/upload"
)

func TestUploadOutlastsServerReadTimeout(t *testing.T) {
	svc, err := upload.NewService(t.TempDir(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler
	NewUpload(svc, 1<<20).Register(e.Group("/api"))
	server := httptest.NewUnstartedServer(e)
	server.Config.ReadTimeout = 500 * time.Millisecond
	server.Start()
	defer server.Close()

	// Send headers now, then finish the file after the normal request deadline.
	r, w := io.Pipe()
	defer r.Close()
	form := multipart.NewWriter(w)
	go func() {
		defer w.Close()
		file, err := form.CreateFormFile("file", "招标文件.docx")
		if err != nil {
			return
		}
		time.Sleep(750 * time.Millisecond)
		_, _ = file.Write([]byte("sample"))
		_ = form.Close()
	}()
	client := server.Client()
	client.Timeout = 5 * time.Second
	res, err := client.Post(server.URL+"/api/upload/raw", form.FormDataContentType(), r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var reply struct {
		OK   bool
		Data struct{ Size int64 }
	}
	if err := json.NewDecoder(res.Body).Decode(&reply); err != nil || !reply.OK || reply.Data.Size != 6 {
		t.Fatalf("slow upload: HTTP %d, reply %+v, err %v", res.StatusCode, reply, err)
	}
}

func TestUploadReadErrors(t *testing.T) {
	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler
	NewUpload(nil, 1<<20).Register(e.Group("/api"))
	for _, tc := range []struct {
		name    string
		body    io.Reader
		status  int
		message string
	}{
		{"timeout", iotest.ErrReader(os.ErrDeadlineExceeded), 408, "上传超时"},
		{"missing", strings.NewReader("--test--\r\n"), 400, "缺少 file 字段"},
		{"interrupted", strings.NewReader("--test\r\nContent-Disposition: form-data; name=\"file\"; filename=\"test.docx\"\r\n\r\npartial"), 400, "未能完整读取"},
		{"oversize", iotest.ErrReader(echo.ErrStatusRequestEntityTooLarge), 413, "超过大小限制"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/upload/raw", tc.body)
			req.Header.Set("Content-Type", "multipart/form-data; boundary=test")
			res := httptest.NewRecorder()
			e.ServeHTTP(res, req)
			if res.Code != tc.status || !bytes.Contains(res.Body.Bytes(), []byte(tc.message)) {
				t.Fatalf("HTTP %d: %s", res.Code, res.Body.String())
			}
		})
	}
}
