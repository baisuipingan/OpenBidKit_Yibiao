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
	"github.com/patrick/yibiao-web/internal/service/imageplan"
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
	var wordRepairs atomic.Int32
	var auditChecks atomic.Int32
	var failAudit atomic.Bool
	var exerciseAuditRepair atomic.Bool
	var auditRepairs atomic.Int32
	var planningRuns atomic.Int32
	var writingPrompt atomic.Value
	var pauseAfterPlanning atomic.Bool
	wordTarget := regexp.MustCompile(`目标约 ([0-9]+) 字`)
	waitingOnModel := make(chan struct{}, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := new(bytes.Buffer)
		_, _ = body.ReadFrom(r.Body)
		if strings.Contains(body.String(), "投标文件的一致性审计专家") {
			auditChecks.Add(1)
			if failAudit.Swap(false) {
				http.Error(w, "audit fixture unavailable", http.StatusServiceUnavailable)
				return
			}
			reply := `{"facts":[],"issues":[]}`
			if exerciseAuditRepair.Load() && strings.Contains(body.String(), "服务期为60天") {
				part := strings.SplitN(body.String(), "### 小节 [", 2)
				if len(part) != 2 {
					http.Error(w, "missing audit section ID", http.StatusBadRequest)
					return
				}
				id := strings.SplitN(part[1], "]", 2)[0]
				reply = fmt.Sprintf(`{"facts":[],"issues":[{"type":"与全局事实冲突","severity":"high","subject":"服务期","description":"服务期不一致","suggestion":"统一为90天","evidence":[{"sectionId":%q,"quote":"服务期为60天"}]}]}`, id)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}}}})
			return
		}
		if strings.Contains(body.String(), "精确替换错误事实") {
			auditRepairs.Add(1)
			reply := `{"edits":[{"issue":1,"before":"服务期为60天","after":"服务期为90天"},{"issue":1,"before":"现场作业流程","after":"替换图注"}]}`
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}}}})
			return
		}
		if strings.Contains(body.String(), "本节可改文字目前") {
			if wordRepairs.Add(1) == 1 {
				waitingOnModel <- struct{}{}
				<-r.Context().Done()
				return
			}
			target := wordTarget.FindStringSubmatch(body.String())
			if len(target) != 2 {
				http.Error(w, "missing word target", http.StatusBadRequest)
				return
			}
			count, _ := strconv.Atoi(target[1])
			reply := "<p>" + strings.Repeat("校", count) + "</p><!-- yibiao:keep-1 -->"
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}}}})
			return
		}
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
	auditSource := source + `<p>服务期为60天。</p><table data-yb-preset="plain"><tbody><tr><th>设备</th><th>数量</th></tr><tr><td>巡检仪</td><td>8台</td></tr></tbody></table>`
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
						callStage := func(url string, prepare bool) (agent.StagePreparation, bool) {
							if url == "" {
								return agent.StagePreparation{}, true
							}
							payload, _ := json.Marshal(map[string]any{"sessionId": parts[1], "taskId": input.TaskID, "stageId": stage.ID, "prepare": prepare})
							req, _ := http.NewRequestWithContext(stageCtx, http.MethodPost, url, bytes.NewReader(payload))
							req.Header.Set("Content-Type", "application/json")
							resp, err := http.DefaultClient.Do(req)
							if err != nil {
								return agent.StagePreparation{}, false
							}
							defer resp.Body.Close()
							var reply struct {
								OK   bool
								Data struct {
									agent.StagePreparation
									Issues []struct{ Message string }
								}
							}
							_ = json.NewDecoder(resp.Body).Decode(&reply)
							return reply.Data.StagePreparation, reply.OK && len(reply.Data.Issues) == 0
						}
						preparation, ok := callStage(stage.PrepareURL, true)
						if !ok {
							result = `{"type":"task_end","status":"error"}`
							break
						}
						if preparation.Skip {
							continue
						}
						if stage.ID == content.PlanningStageID {
							planRaw, _ := os.ReadFile(filepath.Join(state.path, "content-planning-input.json"))
							var planInput struct{ Targets []content.Section }
							_ = json.Unmarshal(planRaw, &planInput)
							if len(planInput.Targets) != 2 {
								t.Error("planning fixture expected two stable targets")
								return
							}
							planningRuns.Add(1)
							planned := fmt.Sprintf(`{"plans":[{"id":%q,"content_plan":{"writing_focus":"按职责记录验收结果","target_words":200,"image_suitability_score":0,"knowledge":{"item_ids":[]},"table":{"needed":false,"purpose":""}}},
								{"id":%q,"content_plan":{"writing_focus":"说明交接对象与流程","target_words":200,"image_suitability_score":7,"knowledge":{"item_ids":[]},"table":{"needed":false,"purpose":""}}}]}`, planInput.Targets[0].NodeID, planInput.Targets[1].NodeID)
							if err := os.WriteFile(filepath.Join(state.path, stage.OutputFile), []byte(planned), 0o600); err != nil {
								t.Error(err)
								return
							}
							if _, ok := callStage(stage.ValidateURL, false); !ok {
								result = `{"type":"task_end","status":"error"}`
								break
							}
							if pauseAfterPlanning.Swap(false) {
								waitingOnModel <- struct{}{}
								<-stageCtx.Done()
								return
							}
							continue
						}
						if stage.ID == "generate-content" {
							prompt := stage.Prompt
							if preparation.Prompt != "" {
								prompt = preparation.Prompt
							}
							writingPrompt.Store(prompt)
							if stage.PrepareURL != "" && !strings.Contains(preparation.Prompt, "按职责记录验收结果") {
								t.Error("validated planning focus was not passed to writing")
							}
							manifestFile := filepath.Join(state.path, content.ManifestFile)
							data, _ := os.ReadFile(manifestFile)
							var manifest content.Manifest
							_ = json.Unmarshal(data, &manifest)
							sample := source
							if exerciseAuditRepair.Load() {
								sample = auditSource
							}
							for index, section := range manifest.Generated {
								if section.Status == "done" {
									continue
								}
								file := filepath.Join(state.path, content.SectionsDir, section.File)
								_ = os.MkdirAll(filepath.Dir(file), 0o700)
								_ = os.WriteFile(file, []byte(sample), 0o600)
								manifest.Generated[index].Status = "done"
							}
							data, _ = json.Marshal(manifest)
							_ = os.WriteFile(manifestFile, data, 0o600)
							continue
						}
						if stage.ID != "layout-checking" && stage.ID != "word-adjusting" && stage.ID != "auditing" && stage.ID != "table-cleaning" {
							continue
						}
						if _, ok := callStage(stage.ValidateURL, false); !ok {
							result = `{"type":"task_end","status":"error"}`
							break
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
	defer func() {
		fakeAgent.CloseClientConnections()
		fakeAgent.Close()
	}()

	tasks := taskrun.NewService(pool, logger)
	agents := agent.NewService(agent.NewClient(fakeAgent.URL, ""), work, logger)
	agents.SetTaskRunRecorder(testContentRunRecorder{tasks})
	runner := content.NewRunner(agents, assets, logger)
	handler := NewContent(runner, plan, cfg, assets, nil)
	handler.SetTaskRunLister(tasks)
	handler.SetLayoutServices(exports, render.NewClient(renderer, os.Getenv("AGENT_INTERNAL_TOKEN")), agents)
	runner.SetOnContentDone(func(ctx context.Context, tenantID, projectID, taskID string, agentErr, saveErr error, _ *content.OriginalRestorationStats) (func(), error) {
		if saveErr != nil {
			t.Error(saveErr)
		}
		status := "success"
		if agentErr == nil {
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
		return func() { handler.MarkDone(taskID, status) }, saveErr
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
	e.POST("/api/technical-plan/save-outline", NewTechnicalPlan(plan, nil).SaveOutlineState)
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
	if ids := <-stages; len(ids) != 2 || ids[0].ID != "generate-content" || ids[1].ID != "auditing" {
		t.Fatalf("disabled layout started unexpected stages %+v", ids)
	}
	waitState("success")
	options(true)
	start := call("/content/generate", `{"force":true}`)
	taskID := start["taskId"].(string)
	if ids := <-stages; len(ids) != 3 || ids[1].ID != "auditing" || !ids[2].SkipPrompt || ids[2].ID != "layout-checking" {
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
		if ids := <-stages; len(ids) != 2 || ids[0].ID != "auditing" || ids[1].ID != "layout-checking" {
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

	// The writing checkpoint should resume in word repair, preserving the original bounds and figure.
	if _, err := plan.SaveGenerationConfigPatch(ctx, tenant, project, map[string]any{
		"contentGenerationOptions": map[string]any{"wordCountRepair": true},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE technical_plan_meta SET outline_word_control_snapshot =
  '{"minimumWords":800,"maximumWords":950}'::jsonb WHERE tenant_id=$1 AND project_id=$2`, tenant, project); err != nil {
		t.Fatal(err)
	}
	wordTask := call("/content/generate", `{"force":true}`)["taskId"].(string)
	if ids := <-stages; len(ids) != 3 || ids[1].ID != "word-adjusting" || !ids[1].SkipPrompt || ids[2].ID != "auditing" {
		t.Fatalf("word repair stages = %+v", ids)
	}
	select {
	case <-waitingOnModel:
	case <-time.After(15 * time.Second):
		t.Fatal("word repair did not reach the model")
	}
	call("/tasks/pause-content-generation", "{}")
	state = waitState("paused")
	if state.Outline[0].Content != normalizedSource || service.SavedContentWordRange(state.ContentGenerationTask).Minimum != 800 {
		t.Fatal("word repair pause lost source or original bounds")
	}
	if _, err := plan.SaveGenerationConfigPatch(ctx, tenant, project, map[string]any{
		"contentGenerationOptions": map[string]any{"wordCountRepair": false},
	}); err != nil {
		t.Fatal(err)
	}
	if result := call("/content/resume", fmt.Sprintf(`{"taskId":%q}`, wordTask)); result["taskId"] != wordTask || result["pendingCount"] != float64(0) {
		t.Fatalf("word-only resume = %+v", result)
	}
	if ids := <-stages; len(ids) != 2 || ids[0].ID != "word-adjusting" || ids[1].ID != "auditing" {
		t.Fatalf("word repair resume stages = %+v", ids)
	}
	state = waitState("success")
	stats = state.ContentGenerationTask["stats"].(map[string]any)["content"].(map[string]any)
	repair, _ := stats["word_repair"].(map[string]any)
	if repair["status"] != "completed" || repair["inRange"] != true || !strings.Contains(state.Outline[0].Content, "<p>校") ||
		strings.Count(state.Outline[0].Content, imageRef) != 1 || wordRepairs.Load() != 2 {
		t.Fatalf("word repair state = %+v, body = %s", repair, state.Outline[0].Content)
	}

	// Keep both stages and their order on an audit-only retry with all writing files present.
	exerciseAuditRepair.Store(true)
	failAudit.Store(true)
	auditTask := call("/content/generate", `{"force":true,"tableRequirement":"none"}`)["taskId"].(string)
	if ids := <-stages; len(ids) != 3 || ids[1].ID != "auditing" || ids[2].ID != "table-cleaning" {
		t.Fatalf("audit and table cleanup stages = %+v", ids)
	}
	state = waitState("error")
	stats = state.ContentGenerationTask["stats"].(map[string]any)["content"].(map[string]any)
	if stats["phase"] != "auditing" || stats["consistency_error"] == "" || !strings.Contains(state.Outline[0].Content, "服务期为60天") {
		t.Fatalf("failed audit did not retain its phase or source: %+v", stats)
	}
	if result := call("/content/resume", fmt.Sprintf(`{"taskId":%q}`, auditTask)); result["taskId"] != auditTask || result["pendingCount"] != float64(0) {
		t.Fatalf("audit resume = %+v", result)
	}
	if ids := <-stages; len(ids) != 2 || ids[0].ID != "auditing" || ids[1].ID != "table-cleaning" {
		t.Fatalf("resume lost a postprocessing stage or regenerated writing: %+v", ids)
	}
	state = waitState("success")
	stats = state.ContentGenerationTask["stats"].(map[string]any)["content"].(map[string]any)
	if stats["consistency_status"] != "completed" || stats["table_cleanup_status"] != "completed" || auditChecks.Load() != 6 || auditRepairs.Load() != 1 {
		t.Fatalf("unexpected completed audit or table cleanup state: %+v, got %d audit calls", stats, auditChecks.Load())
	}
	body := state.Outline[0].Content
	if !strings.Contains(body, "服务期为90天") || strings.Contains(body, "60天") || strings.Contains(body, "<table") ||
		!strings.Contains(body, "巡检仪") || !strings.Contains(body, "8台") ||
		!strings.Contains(body, "现场作业流程") || strings.Count(body, imageRef) != 1 {
		t.Fatalf("audit and table cleanup exported unexpected body: %s", body)
	}

	// A pause after validation restarts the same task and uses the accepted plans and scored image groups.
	second := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO technical_plan_outline_nodes
(node_id, project_id, tenant_id, sort_order, level, title) VALUES ($1,$2,$3,1,1,'工作交接')`, second, project, tenant); err != nil {
		t.Fatal(err)
	}
	handler.EnableContentPlanning()
	pauseAfterPlanning.Store(true)
	taskID = call("/content/generate", `{"force":true,"totalWords":400,"tableRequirement":"none","useSavedImageLayouts":true,"imageQuantityPercent":50,"enabledImageKinds":["htmlImage"]}`)["taskId"].(string)
	if ids := <-stages; len(ids) != 4 || ids[0].ID != content.PlanningStageID || ids[1].ID != "generate-content" {
		t.Fatalf("unexpected writing plan stages: %+v", ids)
	}
	select {
	case <-waitingOnModel:
	case <-time.After(15 * time.Second):
		t.Fatal("writing plan was not validated")
	}
	call("/tasks/pause-content-generation", "{}")
	waitState("paused")
	if result := call("/content/resume", fmt.Sprintf(`{"taskId":%q}`, taskID)); result["taskId"] != taskID || result["pendingCount"] != float64(2) {
		t.Fatalf("resume changed writing plan run: %+v", result)
	}
	<-stages
	state = waitState("success")
	savedPlan, _ := state.ContentGenerationPlans[state.Outline[0].NodeID].(map[string]any)
	details, _ := savedPlan["plan"].(map[string]any)
	secondPlan, _ := state.ContentGenerationPlans[second].(map[string]any)
	secondDetails, _ := secondPlan["plan"].(map[string]any)
	if planningRuns.Load() != 1 || details["writing_focus"] != "按职责记录验收结果" ||
		details["target_words"] != float64(200) || savedPlan["table_requirement"] != "none" || details["image_needed"] != false || secondDetails["image_needed"] != true {
		t.Fatalf("accepted writing plan was not reused: %+v, generated %d times", savedPlan, planningRuns.Load())
	}
	images, err := service.SavedContentImagePlan(state.ContentGenerationTask)
	if err != nil || images == nil || len(images.Plan.Allocations) != 1 || images.Plan.Allocations[0].NodeID != second ||
		images.Plan.Allocations[0].Groups[0].Kind != imageplan.KindHTML {
		t.Fatalf("accepted score-based image plan was not saved: %+v (%v)", images, err)
	}
	assertScoredImagePrompt := func() {
		t.Helper()
		prompt, _ := writingPrompt.Load().(string)
		if !strings.Contains(prompt, "### 工作交接（小节 ID："+second+"）") || strings.Contains(prompt, "### 现场管理（小节 ID：") ||
			!strings.Contains(prompt, "生成方式 `htmlImage`") {
			t.Fatalf("writing did not use the approved image allocation: %s", prompt)
		}
	}
	assertScoredImagePrompt()

	// A subsequent single-section retry still receives its saved accepted image group.
	call("/content/generate", fmt.Sprintf(`{"force":true,"nodeIds":[%q],"useSavedImageLayouts":true,"imageQuantityPercent":20,"enabledImageKinds":["mermaid"]}`, second))
	<-stages
	waitState("success")
	assertScoredImagePrompt()

	call("/technical-plan/save-outline", `{"reason":"replace","outline":[{"title":"替换后的技术章节","content_mode":"ai-generate"}]}`)
	if replaced, err := plan.LoadState(ctx, tenant, project); err != nil || len(replaced.ContentGenerationPlans) != 0 {
		t.Fatalf("replacement retained writing plans for deleted nodes: %v", err)
	}

}
