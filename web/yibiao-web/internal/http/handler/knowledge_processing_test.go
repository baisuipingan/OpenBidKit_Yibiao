package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/docparse"
	"github.com/patrick/yibiao-web/internal/service/knowledge"
	"github.com/patrick/yibiao-web/internal/service/secret"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/upload"
	"github.com/patrick/yibiao-web/internal/service/workspace"
	"github.com/patrick/yibiao-web/internal/store"
)

func TestKnowledgeProcessingLifecycle(t *testing.T) {
	dsn := os.Getenv("YIBIAO_CONTENT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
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
	var tenant uuid.UUID
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug,name) VALUES ($1,'knowledge fixture') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM tenants WHERE id=$1", tenant)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	backend, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, backend, logger)
	library := knowledge.New(pool, assets, t.TempDir(), logger)
	configs := settings.NewService(pool, secret.PlainCipher{}, "", logger)
	manager, err := workspace.NewManager(t.TempDir(), logger)
	if err != nil {
		t.Fatal(err)
	}
	const markdown = "## 混凝土养护\n\n浇筑完成后用保湿材料覆盖并持续养护七天。每日记录温度、湿度和测量结果。"
	var calls atomic.Int32
	var rejected atomic.Bool
	rejected.Store(true)
	parseStarted := make(chan struct{}, 1)
	unblock := make(chan struct{})
	library.SetDocumentParser(func(ctx context.Context, tenantID, path string) (*docparse.Result, error) {
		calls.Add(1)
		raw, err := os.ReadFile(path)
		if err != nil || string(raw) != markdown || tenantID != tenant.String() || filepath.Ext(path) != ".md" {
			t.Errorf("unexpected retained original: %v %s", err, path)
			return nil, errors.New("invalid fixture")
		}
		if rejected.Swap(false) {
			close(parseStarted)
			select {
			case <-unblock:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return nil, errors.New("fixture parser temporarily unavailable")
		}
		return &docparse.Result{Markdown: string(raw), ParserLabel: "夹具解析器"}, nil
	})
	var extracted atomic.Int32
	var sessions sync.Map
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/events") {
			id := strings.Split(req.URL.Path, "/")[2]
			dir, _ := sessions.Load(id)
			if dir == nil {
				t.Error("missing fixture session")
				return
			}
			raw := []byte(`[{"id":"k1","title":"混凝土养护","resume":"持续保湿","content":"浇筑后保湿养护七天并每日测量。","sourceBlockIds":["R000001"]}]`)
			if err := os.WriteFile(filepath.Join(dir.(string), knowledge.ExtractOutputFile), raw, 0o600); err != nil {
				t.Error(err)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"ready\"}\n\ndata: {\"type\":\"task_end\",\"status\":\"success\"}\n\n")
			w.(http.Flusher).Flush()
			return
		}
		data := map[string]any{}
		if req.URL.Path == "/sessions" && req.Method == http.MethodPost {
			var input agent.CreateSessionRequest
			if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			id := uuid.NewString()
			sessions.Store(id, input.WorkspaceDir)
			data["sessionId"] = id
			extracted.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data})
	}))
	defer sidecar.Close()
	extractor := knowledge.NewExtractor(store.New(pool), agent.NewService(agent.NewClient(sidecar.URL, ""), manager, logger), logger)
	inbox, err := upload.NewService(t.TempDir(), logger)
	if err != nil {
		t.Fatal(err)
	}
	h := NewKnowledge(pool, library, extractor, configs, inbox)
	q := store.New(pool)
	folder, err := q.CreateKnowledgeFolder(ctx, store.CreateKnowledgeFolderParams{TenantID: tenant, Name: "复用素材"})
	if err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, tenant.String())
			return next(c)
		}
	})
	h.Register(e.Group("/api"))
	NewUpload(inbox, 1<<20).Register(e.Group("/api"))
	post := func(path string, payload any) *httptest.ResponseRecorder {
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/knowledge-base/"+path, bytes.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		out := httptest.NewRecorder()
		e.ServeHTTP(out, req)
		return out
	}
	register := func() uuid.UUID {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		file, err := writer.CreateFormFile("file", "企业巡检.md")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, markdown); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/upload/raw", &body)
		req.Header.Set(echo.HeaderContentType, writer.FormDataContentType())
		result := httptest.NewRecorder()
		e.ServeHTTP(result, req)
		var uploaded struct {
			Data struct{ PseudoPath string }
		}
		if err := json.Unmarshal(result.Body.Bytes(), &uploaded); err != nil || uploaded.Data.PseudoPath == "" {
			t.Fatalf("file upload failed: %d %s", result.Code, result.Body)
		}
		result = post("upload-documents", map[string]any{"folderId": folder.FolderID, "filePaths": []string{uploaded.Data.PseudoPath}})
		var registered struct {
			Data struct{ Documents []documentView }
		}
		if err := json.Unmarshal(result.Body.Bytes(), &registered); err != nil ||
			len(registered.Data.Documents) != 1 || registered.Data.Documents[0].Status != knowledge.StatusPending {
			t.Fatalf("registration failed: %d %s", result.Code, result.Body)
		}
		return uuid.MustParse(registered.Data.Documents[0].ID)
	}
	waitFor := func(id uuid.UUID, status string) store.KnowledgeDocument {
		t.Helper()
		var last store.KnowledgeDocument
		for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
			last, err = q.GetKnowledgeDocument(ctx, store.GetKnowledgeDocumentParams{TenantID: tenant, DocumentID: id})
			if err != nil {
				t.Fatal(err)
			}
			_, running := h.active.Load(id)
			if last.Status == status && !running {
				return last
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("want %s, got %s (%s)", status, last.Status, last.Error.String)
		return last
	}
	first := register()
	select {
	case <-parseStarted:
	case <-time.After(4 * time.Second):
		t.Fatal("parser did not start")
	}
	if duplicate := post("retry-document", map[string]string{"documentId": first.String()}); duplicate.Code != http.StatusConflict {
		t.Fatalf("duplicate processing accepted: %d %s", duplicate.Code, duplicate.Body)
	}
	close(unblock)
	failed := waitFor(first, knowledge.StatusError)
	if failed.SourceAssetID == nil || failed.MarkdownAssetID != nil || failed.ProjectID != nil {
		t.Fatal("failed record did not retain the original with tenant scope")
	}
	// The same persisted state is left when a process stops mid-parse.
	if _, err := pool.Exec(ctx, "UPDATE knowledge_documents SET status='parsing', error=NULL WHERE document_id=$1", first); err != nil {
		t.Fatal(err)
	}
	if recovered := post("list", nil); !strings.Contains(recovered.Body.String(), "文档解析已中断，可重试") {
		t.Fatalf("interrupted record did not present as retryable: %s", recovered.Body)
	}
	req := map[string]string{"documentId": first.String()}
	if result := post("retry-document", req); result.Code != http.StatusOK {
		t.Fatalf("retry failed: %d %s", result.Code, result.Body)
	}
	pending := waitFor(first, knowledge.StatusAwaitingExtraction)
	if pending.SourceAssetID == nil || *pending.SourceAssetID != *failed.SourceAssetID || pending.MarkdownAssetID == nil || calls.Load() != 2 {
		t.Fatalf("original not reused on retry, calls=%d", calls.Load())
	}
	if extracted.Load() != 0 {
		t.Fatal("model invoked before configuration")
	}
	if err := configs.SaveText(ctx, tenant.String(), settings.SaveTextRequest{BaseURL: sidecar.URL + "/v1", Model: "fixture", APIKey: "local-fixture"}); err != nil {
		t.Fatal(err)
	}
	if result := post("retry-document", req); result.Code != http.StatusOK {
		t.Fatalf("manual extraction failed: %d %s", result.Code, result.Body)
	}
	one := waitFor(first, knowledge.StatusReady)
	if one.ItemCount != 1 || calls.Load() != 2 {
		t.Fatalf("manual extraction reparsed the source or lost items: %+v", one)
	}
	second := register()
	two := waitFor(second, knowledge.StatusReady)
	if two.ItemCount != 1 || extracted.Load() != 2 || calls.Load() != 3 {
		t.Fatalf("automatic extraction repeated a stage: parse=%d extract=%d items=%d", calls.Load(), extracted.Load(), two.ItemCount)
	}
}
