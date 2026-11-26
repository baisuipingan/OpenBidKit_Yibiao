package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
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
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/export"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/render"
	"github.com/patrick/yibiao-web/internal/service/secret"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/taskrun"
	"github.com/patrick/yibiao-web/internal/service/workspace"
	"github.com/patrick/yibiao-web/internal/store"
)

func TestContentLayoutPauseAndRetry(t *testing.T) {
	dsn, binary, renderer := os.Getenv("YIBIAO_CONTENT_TEST_DATABASE_URL"), os.Getenv("OPENXML_BINARY"), os.Getenv("YIBIAO_LAYOUT_TEST_RENDERER_URL")
	if dsn == "" || binary == "" || renderer == "" {
		t.Skip("requires disposable PostgreSQL, C# OpenXmlHelper, and a render sidecar")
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
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug, name) VALUES ($1,'layout test') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM tenants WHERE id=$1", tenant)
	if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id,name) VALUES ($1,'layout test') RETURNING id", tenant).Scan(&project); err != nil {
		t.Fatal(err)
	}
	logger := slog.Default()
	fs, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, fs, logger)
	plan := service.NewTechnicalPlanService(pool, assets, logger)
	tender := filepath.Join(t.TempDir(), "tender.md")
	if err := os.WriteFile(tender, []byte("# 招标正文"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.ImportTender(ctx, tenant, project, "", []string{tender}); err != nil {
		t.Fatal(err)
	}
	const imageRef = "assets/layout-test.png"
	var pngBytes bytes.Buffer
	fixture := image.NewPaletted(image.Rect(0, 0, 600, 1000), color.Palette{color.RGBA{R: 130, G: 30, B: 220, A: 255}})
	if err := png.Encode(&pngBytes, fixture); err != nil {
		t.Fatal(err)
	}
	if _, err := assets.Put(ctx, artifact.PutRequest{Scope: storage.Scope{TenantID: tenant, ProjectID: project},
		Name: imageRef, Kind: artifact.KindImage, MimeType: "image/png", Size: int64(pngBytes.Len()), Content: &pngBytes}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO technical_plan_outline_nodes
(node_id, project_id, tenant_id, sort_order, level, title) VALUES ($1,$2,$3,0,1,'现场管理')`, uuid.New(), project, tenant); err != nil {
		t.Fatal(err)
	}
	queries := store.New(pool)
	template, err := queries.CreateExportTemplate(ctx, store.CreateExportTemplateParams{
		TenantID: uuid.MustParse(tenant), Name: "Fixture",
		Config: []byte(`{"page":{"paper":"A4","margin_top_cm":2.5,"margin_bottom_cm":2.5,"margin_left_cm":2.5,"margin_right_cm":2.5},"body":{"font_cn":"PingFang SC","size_pt":14,"line_rule":"exact","line_pt":25}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	options := func(enabled bool) {
		t.Helper()
		if _, err := plan.SaveGenerationConfigPatch(ctx, tenant, project, map[string]any{
			"exportTemplateId": template.ID.String(), "contentGenerationOptions": map[string]any{"layoutCheck": enabled},
		}); err != nil {
			t.Fatal(err)
		}
	}
	word, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer word.Close()
	exports := NewExport(export.NewService(word, assets, t.TempDir(), logger), plan, queries)
	var completions atomic.Int32
	waitingOnModel := make(chan struct{}, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := new(bytes.Buffer)
		_, _ = body.ReadFrom(r.Body)
		switch completions.Add(1) {
		case 1:
			waitingOnModel <- struct{}{}
			<-r.Context().Done()
			return
		case 2:
			http.Error(w, "fixture unavailable", http.StatusServiceUnavailable)
			return
		}
		matches := regexp.MustCompile(`补写字数[：:]([0-9]+)～([0-9]+) 字`).FindStringSubmatch(body.String())
		if len(matches) != 3 || !strings.Contains(body.String(), "现场作业流程") {
			t.Errorf("missing format repair input %s", body)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		min, _ := strconv.Atoi(matches[1])
		paragraph := strings.Repeat("复", min)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": paragraph}}}})
	}))
	defer model.Close()

	cfg := settings.NewService(pool, secret.PlainCipher{}, "", logger)
	if err := cfg.SaveText(ctx, tenant, settings.SaveTextRequest{BaseURL: model.URL + "/v1", Model: "fixture", APIKey: "synthetic-key"}); err != nil {
		t.Fatal(err)
	}
	work, err := workspace.NewManager(t.TempDir(), logger)
	if err != nil {
		t.Fatal(err)
	}
	const sourceParagraph = "施工组织按工作面划分并核对作业条件。班组根据任务清单逐项检查材料和工序，现场发现的异常记录在交接表中。进场复核结束后，项目组汇总现场情况并更新作业顺序。完工前按部位检查并归档交接记录。"
	source := strings.Repeat("<p>"+sourceParagraph+"</p>", 7) + `<figure data-yb-size="tall"><img data-yb-asset-ref="` + imageRef + `"/><figcaption>现场作业流程</figcaption></figure>`
	normalizedSource, err := openxml.EncodeRestrictedBody(source)
	if err != nil {
		t.Fatal(err)
	}
	type session struct {
		path   string
		stream chan string
		cancel context.CancelFunc
		done   chan struct{}
	}
	var mu sync.Mutex
	sessions := map[string]*session{}
	stages := make(chan []agent.Stage, 5)
	fakeAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) == 1 && r.Method == http.MethodPost {
			var request agent.CreateSessionRequest
			_ = json.NewDecoder(r.Body).Decode(&request)
			id := uuid.NewString()
			mu.Lock()
			sessions[id] = &session{path: request.WorkspaceDir, stream: make(chan string, 3), done: make(chan struct{})}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]string{"sessionId": id}})
			return
		}
		if len(parts) < 2 {
			return
		}
		mu.Lock()
		state := sessions[parts[1]]
		mu.Unlock()
		if len(parts) == 3 {
			switch parts[2] {
			case "events":
				w.Header().Set("Content-Type", "text/event-stream")
				w.(http.Flusher).Flush()
				select {
				case message := <-state.stream:
					fmt.Fprintf(w, "data: %s\n\n", message)
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				case <-r.Context().Done():
				}
				return
			case "run":
				var input agent.RunRequest
				_ = json.NewDecoder(r.Body).Decode(&input)
				stageCtx, cancel := context.WithCancel(ctx)
				mu.Lock()
				state.cancel = cancel
				mu.Unlock()
				stages <- input.Stages
				go func() {
					defer close(state.done)
					defer cancel()
					result := `{"type":"task_end","status":"success"}`
					for _, stage := range input.Stages {
						if stage.ID == "generate-content" {
							manifestFile := filepath.Join(state.path, content.ManifestFile)
							data, _ := os.ReadFile(manifestFile)
							var manifest content.Manifest
							_ = json.Unmarshal(data, &manifest)
							file := filepath.Join(state.path, content.SectionsDir, manifest.Generated[0].File)
							_ = os.MkdirAll(filepath.Dir(file), 0o700)
							_ = os.WriteFile(file, []byte(source), 0o600)
							manifest.Generated[0].Status = "done"
							data, _ = json.Marshal(manifest)
							_ = os.WriteFile(manifestFile, data, 0o600)
							continue
						}
						if stage.ID != "layout-checking" {
							continue
						}
						payload, _ := json.Marshal(map[string]string{"sessionId": parts[1], "taskId": input.TaskID, "stageId": stage.ID})
						req, _ := http.NewRequestWithContext(stageCtx, http.MethodPost, stage.ValidateURL, bytes.NewReader(payload))
						req.Header.Set("Content-Type", "application/json")
						resp, err := http.DefaultClient.Do(req)
						if err != nil {
							return
						}
						var reply struct {
							OK   bool
							Data struct{ Issues []struct{ Message string } }
						}
						_ = json.NewDecoder(resp.Body).Decode(&reply)
						_ = resp.Body.Close()
						if !reply.OK || len(reply.Data.Issues) != 0 {
							result = `{"type":"task_end","status":"error"}`
						}
					}
					state.stream <- result
				}()
			case "cancel":
				mu.Lock()
				cancel := state.cancel
				mu.Unlock()
				cancel()
				<-state.done
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	}))
	defer fakeAgent.Close()

	tasks := taskrun.NewService(pool, logger)
	agents := agent.NewService(agent.NewClient(fakeAgent.URL, ""), work, logger)
	agents.SetTaskRunRecorder(testContentRunRecorder{tasks})
	runner := content.NewRunner(agents, assets, logger)
	handler := NewContent(runner, plan, cfg, assets, nil)
	handler.SetTaskRunLister(tasks)
	handler.SetLayoutServices(exports, render.NewClient(renderer, os.Getenv("AGENT_INTERNAL_TOKEN")), agents)
	runner.SetOnContentDone(func(ctx context.Context, tenantID, projectID, taskID string, succeeded bool, _ *content.OriginalRestorationStats) {
		status := "success"
		if succeeded {
			if _, err := plan.SyncContentFromArtifacts(ctx, tenantID, projectID, taskID, assets, logger); err != nil {
				t.Error(err)
			}
		} else {
			status = "error"
			if _, err := plan.SyncPartialContentFromArtifacts(ctx, tenantID, projectID, taskID, assets, logger); err != nil {
				t.Error(err)
			}
			if err := plan.PersistContentGenerationFailed(ctx, tenantID, projectID, taskID, "格式自检测试失败"); err != nil {
				t.Error(err)
			}
		}
		handler.MarkDone(taskID, status)
	})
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
	RegisterAgentStageValidation(e, agents, "")
	server := httptest.NewServer(e)
	defer server.Close()
	agents.SetStageCallbackURL(server.URL + AgentStageValidationPath)
	call := func(path, body string) map[string]any {
		t.Helper()
		response, err := http.Post(server.URL+"/api"+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var reply struct {
			OK    bool
			Data  map[string]any
			Error any
		}
		if err := json.NewDecoder(response.Body).Decode(&reply); err != nil || !reply.OK {
			t.Fatalf("%s returned %+v (%v)", path, reply, err)
		}
		return reply.Data
	}
	waitState := func(status string) *service.PlanState {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
			state, err := plan.LoadState(ctx, tenant, project)
			if err != nil {
				t.Fatal(err)
			}
			if state.ContentGenerationTask["status"] == status && state.ContentGenerationTask["task_id"] != nil {
				return state
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("正文未到达 %s", status)
		return nil
	}

	options(false)
	call("/content/generate", "{}")
	if ids := <-stages; len(ids) != 1 || ids[0].ID != "generate-content" {
		t.Fatalf("disabled layout started unexpected stages %+v", ids)
	}
	waitState("success")
	options(true)
	start := call("/content/generate", `{"force":true}`)
	taskID := start["taskId"].(string)
	if ids := <-stages; len(ids) != 2 || !ids[1].SkipPrompt || ids[1].ID != "layout-checking" {
		t.Fatalf("layout configured unexpected stages %+v", ids)
	}
	select {
	case <-waitingOnModel:
	case <-time.After(20 * time.Second):
		t.Fatal("format gap was not passed to the text model")
	}
	if paused := call("/tasks/pause-content-generation", "{}"); paused["status"] != "paused" {
		t.Fatalf("pause returned %+v", paused)
	}
	state := waitState("paused")
	if state.Outline[0].Content != normalizedSource || state.ContentGenerationTask["layout_enabled"] != true {
		t.Fatal("pause did not preserve original chapters or layout configuration")
	}
	resume := func() {
		t.Helper()
		if resumed := call("/content/resume", fmt.Sprintf(`{"taskId":%q}`, taskID)); resumed["pendingCount"] != float64(0) || resumed["taskId"] != taskID {
			t.Fatalf("layout-only resume %+v", resumed)
		}
		if ids := <-stages; len(ids) != 1 || ids[0].ID != "layout-checking" {
			t.Fatalf("layout resume unnecessarily regenerated content %+v", ids)
		}
	}
	options(false) // A saved run keeps the start-time layout setting.
	resume()
	state = waitState("error")
	stats := state.ContentGenerationTask["stats"].(map[string]any)["content"].(map[string]any)
	if state.Outline[0].Content != normalizedSource || stats["layout_error"] == "" {
		t.Fatalf("failed repair lost source content or error report: %+v", stats)
	}
	resume()
	state = waitState("success")
	stats = state.ContentGenerationTask["stats"].(map[string]any)["content"].(map[string]any)
	if stats["layout_status"] != "completed" || stats["layout_completed"] != float64(1) ||
		strings.Count(state.Outline[0].Content, "现场作业流程") != 1 ||
		strings.Count(state.Outline[0].Content, sourceParagraph) != 7 ||
		strings.Count(state.Outline[0].Content, "<p>复") != 1 || !strings.Contains(state.Outline[0].Content, imageRef) {
		t.Fatalf("unexpected repaired document stats %+v, body %s", stats, state.Outline[0].Content)
	}
}
