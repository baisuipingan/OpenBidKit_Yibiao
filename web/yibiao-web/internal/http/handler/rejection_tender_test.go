package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/upload"
	"github.com/patrick/yibiao-web/internal/store"
)

type rejectionRouteFixture struct {
	tenant, project, user uuid.UUID
	pool                  *pgxpool.Pool
	app                   *echo.Echo
	handler               *Rejection
}

func newRejectionRouteFixture(t *testing.T) rejectionRouteFixture {
	t.Helper()
	dsn := os.Getenv("YIBIAO_REJECTION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set YIBIAO_REJECTION_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	ctx := t.Context()
	if err := db.Migrate(ctx, config.DBConfig{URL: dsn}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := rejectionRouteFixture{tenant: uuid.New(), project: uuid.New(), user: uuid.New(), pool: pool, app: echo.New()}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM tenants WHERE id = $1", f.tenant); err != nil {
			t.Error(err)
		}
	})
	f.exec(t, "INSERT INTO tenants (id, slug, name) VALUES ($1, $2, 'Rejection Fixture')", f.tenant, f.tenant.String())
	f.exec(t, "INSERT INTO users (id, tenant_id, email, password_hash) VALUES ($1, $2, $3, 'unused')", f.user, f.tenant, f.user.String()+"@example.test")
	f.exec(t, "INSERT INTO projects (id, tenant_id, name) VALUES ($1, $2, 'Rejection Fixture')", f.project, f.tenant)
	uploads, err := upload.NewService(t.TempDir(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	fs, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plan := service.NewTechnicalPlanService(pool, artifact.NewService(pool, fs, slog.Default()), slog.Default())
	f.handler = NewRejection(pool, nil, uploads, nil, plan)
	f.app.HTTPErrorHandler = httpx.ErrorHandler
	api := f.app.Group("", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, f.tenant.String())
			c.Set(middleware.CtxUserID, f.user.String())
			c.Set(middleware.CtxProject, f.project.String())
			return next(c)
		}
	})
	f.handler.Register(api)
	NewUpload(uploads, 1<<20).Register(api)
	return f
}

func (f rejectionRouteFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (f rejectionRouteFixture) upload(t *testing.T, name, content string) string {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	field, err := writer.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := field.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/upload/raw", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	out := httptest.NewRecorder()
	f.app.ServeHTTP(out, req)
	var res struct {
		OK   bool
		Data struct{ PseudoPath string }
	}
	if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &res) != nil || !res.OK {
		t.Fatalf("upload failed: %d %s", out.Code, out.Body.String())
	}
	return res.Data.PseudoPath
}

func (f rejectionRouteFixture) post(t *testing.T, path, body string, code int, data any) {
	t.Helper()
	req := httptest.NewRequest("POST", "/rejection-check/"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	f.app.ServeHTTP(out, req)
	if out.Code != code {
		t.Fatalf("%s returned %d, want %d: %s", path, out.Code, code, out.Body.String())
	}
	if code == 200 {
		res := struct {
			OK   bool
			Data any
		}{Data: data}
		if err := json.Unmarshal(out.Body.Bytes(), &res); err != nil || !res.OK {
			t.Fatalf("%s failed: %s", path, out.Body.String())
		}
	}
}

func (f rejectionRouteFixture) importDocs(t *testing.T, role string, wantStatus int, paths ...string) bool {
	t.Helper()
	raw, err := json.Marshal(importDocumentRequest{Role: role, FilePaths: paths})
	if err != nil {
		t.Fatal(err)
	}
	var res struct{ Success bool }
	f.post(t, "import-document", string(raw), wantStatus, &res)
	return res.Success
}

func (f rejectionRouteFixture) removeTender(t *testing.T, id string) {
	t.Helper()
	raw, err := json.Marshal(removeDocumentRequest{Role: "tender", DocumentID: id})
	if err != nil {
		t.Fatal(err)
	}
	f.post(t, "remove-document", string(raw), 200, nil)
}

func (f rejectionRouteFixture) state(t *testing.T) rejectionWorkspace {
	t.Helper()
	var state rejectionWorkspace
	f.post(t, "load-state", "{}", 200, &state)
	return state
}

func TestRejectionTenderSourcesThroughRoutes(t *testing.T) {
	f := newRejectionRouteFixture(t)
	tenderName, legacyBody := "原始招标.txt", "历史招标正文"
	legacyPath := f.handler.legacyRejectionCachePath(f.tenant, f.project, "tender", tenderName)
	if err := writeRejectionMarkdown(legacyPath, legacyBody); err != nil {
		t.Fatal(err)
	}
	checkID := uuid.New()
	f.exec(t, `INSERT INTO rejection_checks (id, tenant_id, project_id, tender_file_name, tender_source, invalid_items, extraction_status, extraction_signature)
VALUES ($1, $2, $3, $4, 'upload', '原废标条款', 'success', $5)`, checkID, f.tenant, f.project, tenderName,
		createTenderSignature(rejectionDocView{ID: legacyRejectionTenderID, FileName: tenderName, Source: "upload", Content: legacyBody}))
	before := f.state(t)
	if len(before.TenderDocuments) != 1 || before.TenderDocument == nil || before.TenderDocument.Content != legacyBody ||
		before.InvalidBidAndRejectionItems == nil || before.InvalidBidAndRejectionItems.Status != "success" {
		t.Fatalf("legacy workspace did not load: %+v", before)
	}

	if !f.importDocs(t, "bid", 200, f.upload(t, "投标.txt", "合成投标正文")) {
		t.Fatal("bid import failed")
	}
	f.exec(t, "INSERT INTO rejection_runs (check_id, kind, status) VALUES ($1, 'rejection', 'success')", checkID)
	f.exec(t, "INSERT INTO rejection_findings (check_id, title) VALUES ($1, '旧发现')", checkID)
	extraA := f.upload(t, "补遗.txt", "第一份补遗")
	extraB := f.upload(t, "补遗.txt", "第二份补遗")
	if !f.importDocs(t, "tender", 200, extraA, extraA, extraB) {
		t.Fatal("tender append failed")
	}
	appended := f.state(t)
	docs := appended.TenderDocuments
	if len(docs) != 3 || docs[0].ID != before.TenderDocuments[0].ID || docs[1].ID == docs[2].ID ||
		docs[1].FileName != docs[2].FileName || appended.TenderDocument.Content != "历史招标正文\n\n第一份补遗\n\n第二份补遗" ||
		appended.TenderDocument.ID == docs[1].ID || appended.InvalidBidAndRejectionItems != nil || len(appended.BidDocuments) != 1 {
		t.Fatalf("incorrect appended workspace: %+v", appended)
	}
	var remaining int
	if err := f.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM rejection_runs WHERE check_id=$1) +
(SELECT count(*) FROM rejection_findings WHERE check_id=$1)`, checkID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("old results were not invalidated: %d, %v", remaining, err)
	}

	if f.importDocs(t, "tender", 200, extraA) {
		t.Fatal("duplicate upload was reported as a new source")
	}
	f.removeTender(t, "this-id-does-not-exist")
	if got := f.state(t); !reflect.DeepEqual(got, appended) {
		t.Fatalf("duplicate upload or unknown removal changed workspace: %+v", got)
	}
	f.removeTender(t, docs[1].ID)
	reduced := f.state(t)
	if got := reduced.TenderDocuments; len(got) != 2 || got[1].ID != docs[2].ID ||
		reduced.TenderDocument.Content != "历史招标正文\n\n第二份补遗" {
		t.Fatalf("removing one source changed other sources: %+v", reduced)
	}
	f.removeTender(t, "")
	if got := f.state(t); got.TenderDocument != nil || len(got.TenderDocuments) != 0 || len(got.BidDocuments) != 1 {
		t.Fatalf("clearing tender sources changed bid files: %+v", got)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("legacy cache was not cleaned: %v", err)
	}
	f.post(t, "clear", "{}", 200, nil)
	if got := f.state(t); got.TenderDocument != nil || len(got.BidDocuments) != 0 {
		t.Fatalf("clearing workspace did not remove all documents: %+v", got)
	}
}

func TestRejectionTenderWriteFailurePreservesCurrentManifest(t *testing.T) {
	f := newRejectionRouteFixture(t)
	first := f.upload(t, "招标.txt", "第一份招标")
	f.importDocs(t, "tender", 200, first)
	before := f.state(t)
	sourceDir := filepath.Dir(f.handler.tenderSourcePath(
		store.RejectionCheck{TenantID: f.tenant, ProjectID: f.project}, rejectionTenderSource{ID: before.TenderDocuments[0].ID}))
	second := f.upload(t, "补遗.txt", "第二份招标")

	// Reject the metadata update after the new source file has already been staged.
	f.exec(t, `ALTER TABLE rejection_checks ADD CONSTRAINT rejection_fixture_reject_update
CHECK (tenant_id <> '`+f.tenant.String()+`'::uuid OR tender_file_name <> '2 份招标文件')`)
	t.Cleanup(func() {
		if _, err := f.pool.Exec(context.Background(), "ALTER TABLE rejection_checks DROP CONSTRAINT IF EXISTS rejection_fixture_reject_update"); err != nil {
			t.Error(err)
		}
	})
	f.importDocs(t, "tender", 500, second)
	files, err := os.ReadDir(sourceDir)
	if err != nil || len(files) != 1 {
		t.Fatalf("uncommitted source file was retained: %v, %v", files, err)
	}
	if got := f.state(t); !reflect.DeepEqual(got, before) {
		t.Fatalf("failed metadata update changed the workspace: %+v", got)
	}
	f.exec(t, "ALTER TABLE rejection_checks DROP CONSTRAINT rejection_fixture_reject_update")

	if !f.importDocs(t, "tender", 200, second) || len(f.state(t).TenderDocuments) != 2 {
		t.Fatal("retry did not append the new source")
	}
}

func TestRejectionTenderReusesScopedTechnicalPlanAndSourceFiles(t *testing.T) {
	f := newRejectionRouteFixture(t)
	paths := make([]string, 0, 2)
	for _, file := range []rejectionDocumentSelection{{"第一标段.txt", "第一标段正文"}, {"第二标段.txt", "第二标段正文"}} {
		reference := f.upload(t, file.name, file.markdown)
		path, err := f.handler.uploads.Resolve(upload.Owner{TenantID: f.tenant.String(), UserID: f.user.String()}, reference)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	tenant, project, user := f.tenant.String(), f.project.String(), f.user.String()
	ctx := t.Context()
	plan := f.handler.planSvc
	if _, err := plan.ImportTender(ctx, tenant, project, user, paths); err != nil {
		t.Fatal(err)
	}
	const scopedBody = "第一标段的有效条款"
	if err := plan.SaveTenderWorkingMarkdown(ctx, tenant, project, user, storage.HashBytes([]byte("第一标段正文\n\n第二标段正文")),
		"lot-1", "第一标段", scopedBody); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE technical_plan_meta SET extra = extra ||
'{"bidAnalysisTasks":{"discardedBids":{"status":"success","content":"第一标段废标规则"}}}'::jsonb
WHERE tenant_id=$1 AND project_id=$2`, f.tenant, f.project)

	f.importDocs(t, "tender", 200, f.upload(t, "本地招标.txt", "当前招标正文"))
	before := f.state(t)
	check := store.RejectionCheck{TenantID: f.tenant, ProjectID: f.project}
	sourceDir := filepath.Dir(f.handler.tenderSourcePath(check, rejectionTenderSource{ID: before.TenderDocuments[0].ID}))
	scopedDir := filepath.Dir(f.handler.scopedTenderPath(check, uuid.New()))
	if err := os.WriteFile(scopedDir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	const reuseRequest = `{"role":"tender","source":"technical-plan"}`
	f.post(t, "import-document", reuseRequest, 500, nil)
	files, err := os.ReadDir(sourceDir)
	if err != nil || len(files) != 1 {
		t.Fatalf("uncommitted source files were retained after a file write failed: %v, %v", files, err)
	}
	if got := f.state(t); !reflect.DeepEqual(got, before) {
		t.Fatalf("failed technical plan import changed the workspace: %+v", got)
	}
	if err := os.Remove(scopedDir); err != nil {
		t.Fatal(err)
	}

	f.post(t, "import-document", reuseRequest, 200, nil)
	imported := f.state(t)
	docs, extraction := imported.TenderDocuments, imported.InvalidBidAndRejectionItems
	if len(docs) != 2 || docs[0].Content != "第一标段正文" || docs[1].Content != "第二标段正文" ||
		docs[0].Source != "technical-plan" || imported.TenderDocument.Content != scopedBody ||
		extraction == nil || extraction.Source != "technical-plan" || extraction.Content != "第一标段废标规则" ||
		extraction.TenderSignature != createTenderSignature(*imported.TenderDocument) {
		t.Fatalf("technical plan reuse links or aggregate are inconsistent: %+v", imported)
	}

	f.removeTender(t, docs[0].ID)
	reduced := f.state(t)
	if len(reduced.TenderDocuments) != 1 || reduced.TenderDocuments[0].ID != docs[1].ID ||
		reduced.TenderDocument.Content != "第二标段正文" || reduced.InvalidBidAndRejectionItems != nil {
		t.Fatalf("removal retained an obsolete technical-plan scope or extraction: %+v", reduced)
	}
	if scopedFiles, err := os.ReadDir(scopedDir); err != nil || len(scopedFiles) != 0 {
		t.Fatalf("unused scoped aggregate was retained: %v, %v", scopedFiles, err)
	}
}
