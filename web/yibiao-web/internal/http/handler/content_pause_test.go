package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/secret"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/taskrun"
	"github.com/patrick/yibiao-web/internal/service/workspace"
)

type testContentRunRecorder struct{ *taskrun.Service }

func (a testContentRunRecorder) Create(ctx context.Context, req agent.TaskRunCreate) error {
	return a.Service.Create(ctx, taskrun.CreateParams(req))
}

func TestContentPauseAndResume(t *testing.T) {
	t.Run("restricted HTML", func(t *testing.T) { testContentPauseAndResume(t, false) })
	t.Run("existing Markdown workspace", func(t *testing.T) { testContentPauseAndResume(t, true) })
}

func testContentPauseAndResume(t *testing.T, legacy bool) {
	dsn := os.Getenv("YIBIAO_CONTENT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set YIBIAO_CONTENT_TEST_DATABASE_URL to a disposable PostgreSQL database")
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
	var tenant, project string
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug, name) VALUES ($1, 'pause test') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id, name) VALUES ($1, 'pause test') RETURNING id", tenant).Scan(&project); err != nil {
		t.Fatal(err)
	}
	log := slog.Default()
	backend, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, backend, log)
	plan := service.NewTechnicalPlanService(pool, assets, log)
	source := filepath.Join(t.TempDir(), "招标.md")
	if err := os.WriteFile(source, []byte("# 招标正文"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.ImportTender(ctx, tenant, project, "", []string{source}); err != nil {
		t.Fatal(err)
	}
	first, second := uuid.NewString(), uuid.NewString()
	for i, node := range []string{first, second} {
		if _, err := pool.Exec(ctx, "INSERT INTO technical_plan_outline_nodes (node_id, project_id, tenant_id, sort_order, level, title) VALUES ($1,$2,$3,$4,1,$5)",
			node, project, tenant, i, "第"+fmt.Sprint(i+1)+"章"); err != nil {
			t.Fatal(err)
		}
	}
	cfg := settings.NewService(pool, secret.PlainCipher{}, "", log)
	if err := cfg.SaveText(ctx, tenant, settings.SaveTextRequest{
		BaseURL: "https://example.com/v1", Model: "test", APIKey: "synthetic-key",
	}); err != nil {
		t.Fatal(err)
	}
	workspaces, err := workspace.NewManager(t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	var lock sync.Mutex
	var workdir, resumePrompt string
	sessions, runs, pauses := 0, 0, 0
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/events") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"ready\"}\n\n")
			w.(http.Flusher).Flush()
			<-req.Context().Done()
			return
		}
		lock.Lock()
		defer lock.Unlock()
		w.Header().Set("Content-Type", "application/json")
		out := map[string]any{}
		switch {
		case req.URL.Path == "/sessions":
			var input agent.CreateSessionRequest
			if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			if sessions == 0 {
				workdir = input.WorkspaceDir
			} else if input.WorkspaceDir != workdir {
				t.Errorf("resumed with new workspace %q", input.WorkspaceDir)
			}
			sessions++
			out["sessionId"] = fmt.Sprint(sessions)
		case strings.HasSuffix(req.URL.Path, "/run"):
			var input agent.RunRequest
			if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			runs++
			resumePrompt = input.Stages[0].Prompt
		case strings.HasSuffix(req.URL.Path, "/cancel"):
			if req.URL.Query().Get("wait") != "1" {
				t.Error("pause did not request settled cancellation")
			}
			pauses++
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": out})
	}))
	defer sidecar.Close()
	runSvc := taskrun.NewService(pool, log)
	agentSvc := agent.NewService(agent.NewClient(sidecar.URL, ""), workspaces, log)
	agentSvc.SetTaskRunRecorder(testContentRunRecorder{runSvc})
	handler := NewContent(content.NewRunner(agentSvc, assets, log), plan, cfg, assets, nil)
	handler.SetTaskRunLister(runSvc)
	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, tenant)
			c.Set(middleware.CtxProject, project)
			return next(c)
		}
	})
	handler.Register(e.Group("/api"))
	call := func(path, body string) map[string]any {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api"+path, strings.NewReader(body))
		request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		response := httptest.NewRecorder()
		e.ServeHTTP(response, request)
		var envelope struct {
			OK   bool
			Data map[string]any
		}
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil || !envelope.OK {
			t.Fatalf("%s returned %d %s", path, response.Code, response.Body)
		}
		return envelope.Data
	}
	started := call("/content/generate", "{}")
	taskID, _ := started["taskId"].(string)
	lock.Lock()
	dir := workdir
	lock.Unlock()
	manifestPath := filepath.Join(dir, content.ManifestFile)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest content.Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.BodyFormat != content.BodyFormatHTML || filepath.Ext(manifest.Generated[0].File) != ".html" {
		t.Fatalf("new task has unexpected manifest: %+v", manifest)
	}
	if legacy {
		manifest.BodyFormat = ""
		for i := range manifest.Generated {
			// Preserve the filename from the old workspace even if the title changes.
			manifest.Generated[i].File = fmt.Sprintf("saved-chapter-%d.md", i)
		}
		raw, _ = json.Marshal(manifest)
		if err := os.WriteFile(manifestPath, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Pause before the first section is written, then resume the same workspace.
	if paused := call("/tasks/pause-content-generation", "{}"); paused["status"] != "paused" {
		t.Fatalf("pause before any output returned %+v", paused)
	}
	if resumed := call("/content/generate", "{\"resume\":true}"); resumed["taskId"] != taskID || resumed["completedCount"] != float64(0) {
		t.Fatalf("resume before any output returned %+v", resumed)
	}

	body := strings.Repeat("完整第一章正文。", 600)
	secondBody := "第二章完整正文"
	if !legacy {
		body = "<p>" + body + "</p><table><tr><td>起点</td><td>终点</td></tr></table><p>表格后的正文</p>"
		secondBody = "<p>" + secondBody + "</p>"
	}
	expectedBody, expectedSecondBody := body, secondBody
	if !legacy {
		expectedBody, err = openxml.EncodeRestrictedBody(body)
		if err != nil {
			t.Fatal(err)
		}
		expectedSecondBody, err = openxml.EncodeRestrictedBody(secondBody)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, content.SectionsDir), 0700); err != nil {
		t.Fatal(err)
	}
	written := filepath.Join(dir, content.SectionsDir, manifest.Generated[0].File)
	if err := os.WriteFile(written, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	manifest.Generated[0].Status = "done"
	raw, _ = json.Marshal(manifest)
	if err := os.WriteFile(manifestPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if paused := call("/tasks/pause-content-generation", "{}"); paused["status"] != "paused" {
		t.Fatalf("pause returned %+v", paused)
	}
	state, err := plan.LoadState(ctx, tenant, project)
	if err != nil || state.ContentGenerationTask["status"] != "paused" || state.Outline[0].Content != expectedBody {
		t.Fatalf("paused checkpoint omitted complete section, err = %v", err)
	}
	if resumed := call("/content/generate", "{\"resume\":true}"); resumed["taskId"] != taskID || resumed["completedCount"] != float64(1) || resumed["pendingCount"] != float64(1) {
		t.Fatalf("resume after one chapter returned %+v", resumed)
	}
	run, err := runSvc.Get(ctx, taskID)
	if err != nil || run.Status != taskrun.StatusRunning || run.WorkspaceDir != dir || run.FinishedAt != nil {
		t.Fatalf("resumed task record = %+v, %v", run, err)
	}
	contents, err := os.ReadFile(written)
	if err != nil || string(contents) != body {
		t.Fatalf("completed chapter changed after resume, err = %v", err)
	}
	lock.Lock()
	if runs != 3 || pauses != 2 || strings.Count(resumePrompt, first) != 1 ||
		!strings.Contains(resumePrompt, "sections/"+manifest.Generated[1].File) ||
		strings.Contains(resumePrompt, "sections/"+manifest.Generated[0].File) ||
		strings.Contains(resumePrompt, "受限 HTML 正文") == legacy {
		t.Errorf("resume did not retain the workspace format, pending file, and completed node")
	}
	lock.Unlock()
	if err := os.WriteFile(filepath.Join(dir, content.SectionsDir, manifest.Generated[1].File), []byte(secondBody), 0600); err != nil {
		t.Fatal(err)
	}
	manifest.Generated[1].Status = "done"
	raw, _ = json.Marshal(manifest)
	if err := os.WriteFile(manifestPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	call("/tasks/pause-content-generation", "{}")
	if finished := call("/tasks/resume-content-generation", fmt.Sprintf("{\"taskId\":%q}", taskID)); finished["status"] != "already-complete" {
		t.Fatalf("resume after all chapters were written returned %+v", finished)
	}
	state, err = plan.LoadState(ctx, tenant, project)
	if err != nil || state.ContentGenerationTask["status"] != "success" ||
		state.Outline[0].Content != expectedBody || state.Outline[1].Content != expectedSecondBody {
		t.Fatalf("checkpoint failed to retain both complete chapters, err = %v", err)
	}
}
