package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/docparse"
	"github.com/patrick/yibiao-web/internal/service/export"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestPreviewWordPDFUsesSavedExportAndProjectScope(t *testing.T) {
	dsn, helper := os.Getenv("YIBIAO_CONTENT_TEST_DATABASE_URL"), os.Getenv("OPENXML_BINARY")
	if dsn == "" || helper == "" {
		t.Skip("requires disposable PostgreSQL and C# OpenXmlHelper")
	}
	if _, err := docparse.FindLibreOffice(); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("pdfinfo"); err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	if err := db.Migrate(ctx, config.DBConfig{URL: dsn}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tenant string
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug,name) VALUES ($1,'PDF preview fixture') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	newProject := func() string {
		t.Helper()
		var project string
		if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id,name) VALUES ($1,'PDF preview fixture') RETURNING id", tenant).Scan(&project); err != nil {
			t.Fatal(err)
		}
		return project
	}
	project, other := newProject(), newProject()
	local, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.Default()
	assets := artifact.NewService(pool, local, logger)
	word, err := openxml.NewClient(ctx, openxml.Config{Binary: helper, PoolSize: 1}, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer word.Close()
	exports := export.NewService(word, assets, t.TempDir(), logger)
	technicalID := uuid.NewString()
	sections := []export.Section{
		{NodeID: uuid.NewString(), Title: "目录", Level: 1, TOC: true},
		{NodeID: technicalID, Title: "技术保障", Number: "1", Level: 1, Content: openxml.RestrictedBodyPrefix + "<p>确认保存的投标文档正文。</p>"},
		{NodeID: uuid.NewString(), Title: "验收计划", Number: "2", Level: 1, Content: openxml.RestrictedBodyPrefix + "<p>技术保障所在页：{{YBPAGE:" + technicalID + "|text}}。</p>"},
	}
	export.AttachRulePageAnchors(sections, map[string]bool{technicalID: true})

	doc, err := exports.ExportWord(ctx, export.Request{
		TenantID: tenant, ProjectID: project, ProjectName: "分页预览验收", DocumentType: "投标文件",
		Format:   json.RawMessage(`{"heading_level1_page_break_before":true,"page":{"paper_size":"A4","page_number_enabled":true,"page_number_start":7}}`),
		Sections: sections,
	})
	if err != nil {
		t.Fatal(err)
	}
	readDOCX := func() []byte {
		t.Helper()
		file, _, err := assets.GetByID(ctx, tenant, doc.AssetID)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	original := readDOCX()
	if markup := technicalExportBodyXML(t, original); !strings.Contains(markup, "yibiao:toc") || !strings.Contains(markup, `w:start="7"`) ||
		!strings.Contains(markup, "PAGEREF _YbPS") || !strings.Contains(markup, ">第8页</w:t>") {
		t.Fatalf("fixture missing requested Word paging, TOC, or native reference with cached result: %s", markup)
	}

	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, tenant)
			return next(c)
		}
	}, middleware.ProjectScope())
	NewExport(exports, nil, nil).Register(e.Group("/api"))
	preview := func(projectID, assetID string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/export/preview-word-pdf", strings.NewReader(`{"assetId":"`+assetID+`"}`))
		request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		request.Header.Set("X-Project-Id", projectID)
		recorder := httptest.NewRecorder()
		e.ServeHTTP(recorder, request)
		return recorder
	}

	denied := preview(other, doc.AssetID)
	if denied.Code != http.StatusNotFound || !strings.Contains(denied.Body.String(), "NOT_FOUND") {
		t.Fatalf("preview in another project returned %d %s", denied.Code, denied.Body.String())
	}
	got := preview(project, doc.AssetID)
	if got.Code != http.StatusOK || got.Header().Get(echo.HeaderContentType) != "application/pdf" ||
		got.Header().Get(echo.HeaderCacheControl) != "private, no-store" || !bytes.HasPrefix(got.Body.Bytes(), []byte("%PDF-")) {
		t.Fatalf("unexpected preview response status=%d, type=%q, size=%d", got.Code, got.Header().Get(echo.HeaderContentType), got.Body.Len())
	}
	if !bytes.Equal(original, readDOCX()) {
		t.Fatal("PDF preview modified the source Word export")
	}
	pdf := filepath.Join(t.TempDir(), "preview.pdf")
	if err := os.WriteFile(pdf, got.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := exec.CommandContext(ctx, "pdfinfo", pdf).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(info))
	}
	pages := regexp.MustCompile(`(?m)^Pages:[ \t]*([0-9]+)`).FindStringSubmatch(string(info))
	if len(pages) != 2 {
		t.Fatalf("missing page count in %s", info)
	}
	count, err := strconv.Atoi(pages[1])
	if err != nil || count != 3 {
		t.Fatalf("expected TOC and two separate content pages, got %s", pages[1])
	}
	bookmarks, err := exec.CommandContext(ctx, "pdfinfo", "-dests", pdf).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(bookmarks))
	}
	if entries := regexp.MustCompile(`(?im)^\s*[23]\s+.*"(?:_|5f)Toc[^"]+"`).FindAll(bookmarks, -1); len(entries) < 2 {
		t.Fatalf("TOC bookmarks did not survive the preview: %s", bookmarks)
	}
	if refs := regexp.MustCompile(`(?im)^\s*2\s+.*"(?:_|5f)YbP[SE][^"]+"`).FindAll(bookmarks, -1); len(refs) != 2 {
		t.Fatalf("page reference anchors did not survive the preview: %s", bookmarks)
	}
	text, err := exec.CommandContext(ctx, "pdftotext", "-f", "3", "-l", "3", pdf, "-").CombinedOutput()
	if err != nil || !strings.Contains(strings.Join(strings.Fields(string(text)), ""), "技术保障所在页：第8页。") {
		t.Fatalf("preview did not render the cached reference: %v, %s", err, text)
	}
	t.Logf("preview contains %d pages and retains TOC destinations", count)
}
