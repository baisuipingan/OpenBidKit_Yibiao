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
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/agent/consistency"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/imageplan"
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
	t.Run("restricted HTML", func(t *testing.T) { testContentPauseAndResume(t, false, false, false) })
	t.Run("existing Markdown workspace", func(t *testing.T) { testContentPauseAndResume(t, true, false, false) })
	t.Run("targeted chapter retry", func(t *testing.T) { testContentPauseAndResume(t, false, true, false) })
	t.Run("replace completed chapter", func(t *testing.T) { testContentPauseAndResume(t, false, true, true) })
}

func TestContentSaveFailureKeepsRestorationAndRetryPhase(t *testing.T) {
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
	tenant, project, taskID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, "INSERT INTO tenants (id, slug, name) VALUES ($1,$2,'save fixture')", tenant, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO projects (id, tenant_id, name) VALUES ($1,$2,'save fixture')", project, tenant); err != nil {
		t.Fatal(err)
	}
	plan := service.NewTechnicalPlanService(pool, nil, slog.Default())
	if _, err := plan.PersistContentGenerationStartWithLayout(ctx, tenant, project, taskID, nil, false, service.TargetedContentGeneration{}, nil, service.ContentWordRange{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.PersistContentRestorationProgress(ctx, tenant, project, taskID, false); err != nil {
		t.Fatal(err)
	}
	if err := plan.PersistContentGenerationFailed(ctx, tenant, project, taskID, "原方案还原失败"); err != nil {
		t.Fatal(err)
	}
	assertPhase := func(expected string) {
		t.Helper()
		var phase string
		err := pool.QueryRow(ctx, "SELECT extra #>> '{contentGenerationTask,stats,content,phase}' FROM technical_plan_meta WHERE project_id=$1", project).Scan(&phase)
		if err != nil || phase != expected {
			t.Fatalf("failure phase = %q, want %q, error = %v", phase, expected, err)
		}
	}
	assertPhase("restoring")
	if err := plan.PersistContentSaveFailed(ctx, tenant, project, taskID, "正文保存失败"); err != nil {
		t.Fatal(err)
	}
	assertPhase("saving")

	if _, err := plan.PersistContentGenerationStartWithLayout(ctx, tenant, project, taskID, nil, false, service.TargetedContentGeneration{}, nil, service.ContentWordRange{}, nil); err != nil {
		t.Fatal(err)
	}
	progress := content.ConsistencyAuditProgress{
		Status: "completed", Remaining: []string{"工期不一致"},
		IssueDetails: []consistency.Issue{{Severity: consistency.SeverityHigh, Description: "工期不一致"}},
	}
	if _, err := plan.PersistContentAuditProgress(ctx, tenant, project, taskID, progress, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.PersistContentSaving(ctx, tenant, project, taskID); err != nil {
		t.Fatal(err)
	}
	assertPhase("saving")
	if err := plan.PersistContentGenerationSuccess(ctx, tenant, project, taskID, map[string]any{}, 1); err != nil {
		t.Fatal(err)
	}
	var status, severity string
	err = pool.QueryRow(ctx, `SELECT extra #>> '{contentGenerationTask,status}',
		extra #>> '{contentGenerationTask,stats,content,consistency_issue_details,0,severity}'
		FROM technical_plan_meta WHERE project_id=$1`, project).Scan(&status, &severity)
	if err != nil || status != "success" || severity != consistency.SeverityHigh {
		t.Fatalf("completed audit status = %q, severity = %q, error = %v", status, severity, err)
	}
}

func testContentPauseAndResume(t *testing.T, legacy, targeted, replaceExisting bool) {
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
		if _, err := pool.Exec(ctx, "INSERT INTO technical_plan_outline_nodes (node_id, project_id, tenant_id, sort_order, level, title, description) VALUES ($1,$2,$3,$4,1,$5,'说明施工组织架构与实施计划')",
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
	var workdir, latestPrompt string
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
			latestPrompt = input.Stages[0].Prompt
		case strings.HasSuffix(req.URL.Path, "/cancel"):
			if req.URL.Query().Get("wait") != "1" {
				t.Error("pause did not request settled cancellation")
			}
			pauses++
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": out})
	}))
	defer func() {
		sidecar.CloseClientConnections()
		sidecar.Close()
	}()
	runSvc := taskrun.NewService(pool, log)
	agentSvc := agent.NewService(agent.NewClient(sidecar.URL, ""), workspaces, log)
	agentSvc.SetTaskRunRecorder(testContentRunRecorder{runSvc})
	// This sidecar fixture owns completion and does not execute stage callbacks.
	agentSvc.SetStageCallbackURL(sidecar.URL + AgentStageValidationPath)
	bus := events.NewBus()
	handler := NewContent(content.NewRunner(agentSvc, assets, log), plan, cfg, assets, bus)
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
	e.POST("/api/technical-plan/save-content-generation-options", NewTechnicalPlan(plan, nil).SaveContentGenerationOptions)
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
	const htmlImageTypes = "工序带宽图、分阶段对比图"
	// Keep the existing Markdown case as the control with HTML illustrations disabled.
	imageKind := "htmlImage"
	if legacy {
		imageKind = "mermaid"
	}
	call("/technical-plan/save-content-generation-options", fmt.Sprintf(
		`{"imageQuantity":100,"useAiImages":false,"useHtmlImages":%t,"useMermaidImages":%t,"htmlImageTypes":%q,
		  "useSingleImageLayout":false,"useImageTextLayout":false,"useThreeImagesLayout":false,"useFourImagesLayout":true}`,
		!legacy, legacy, htmlImageTypes,
	))
	assertImagePrompt := func() {
		t.Helper()
		lock.Lock()
		prompt := latestPrompt
		lock.Unlock()
		allowed := "HTML 图片允许的类型："
		if !strings.Contains(prompt, "生成方式 `"+imageKind+"`") ||
			strings.Contains(prompt, allowed) == legacy ||
			(!legacy && (!strings.Contains(prompt, allowed+htmlImageTypes+"。") ||
				!strings.Contains(prompt, "四宫格（fourImages）"))) {
			t.Fatalf("unexpected illustration instructions with kind %q: %s", imageKind, prompt)
		}
	}
	if targeted {
		unrelated := uuid.NewString()
		firstBody := `<p>完成的正文</p><figure data-yb-size="wide" data-yb-fit="contain"><img data-yb-asset-ref="reference/existing.png" alt="原图"></figure>`
		retainedBody, err := openxml.EncodeRestrictedBody(firstBody)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "INSERT INTO technical_plan_outline_nodes (node_id, project_id, tenant_id, sort_order, level, title) VALUES ($1,$2,$3,2,1,'无关失败章节')",
			unrelated, project, tenant); err != nil {
			t.Fatal(err)
		}
		priorID := uuid.NewString()
		initial, _, err := plan.BuildContentSectionsFromNodes(ctx, tenant, project)
		if err != nil {
			t.Fatal(err)
		}
		priorImages := &service.ContentImagePlan{
			HTMLTypes: htmlImageTypes,
			Plan: imageplan.Plan{Allocations: []imageplan.Allocation{{
				NodeID: second, Title: "第2章", Groups: []imageplan.Group{{
					Layout: imageplan.LayoutFourImages, Kind: imageplan.KindHTML, Count: 4,
				}},
			}}},
		}
		if _, err := plan.PersistContentGenerationStartWithLayout(ctx, tenant, project, priorID, initial, false,
			service.TargetedContentGeneration{}, priorImages, service.ContentWordRange{}, nil); err != nil {
			t.Fatal(err)
		}
		priorWorkspace := t.TempDir()
		failedRun := content.Manifest{BodyFormat: content.BodyFormatHTML, Generated: []content.SectionState{
			{NodeID: first, Title: "第1章", Status: "done", File: "completed.html"},
			{NodeID: second, Title: "第2章", Status: "error", Error: "需要重试"},
			{NodeID: unrelated, Title: "无关失败章节", Status: "failed", Error: "保留失败原因"},
		}}
		failedManifest, err := json.Marshal(failedRun)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(priorWorkspace, content.ManifestFile), failedManifest, 0600); err != nil {
			t.Fatal(err)
		}
		priorSectionsDir := filepath.Join(priorWorkspace, content.SectionsDir)
		if err := os.Mkdir(priorSectionsDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(priorSectionsDir, "completed.html"), []byte(firstBody), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := assets.CommitWorkspace(ctx, storage.Scope{TenantID: tenant, ProjectID: project}, "", priorWorkspace, artifact.CommitRules{
			TaskID: priorID, Kind: artifact.KindContent, Include: []string{content.ManifestFile, content.SectionsDir + "/**"},
		}); err != nil {
			t.Fatal(err)
		}
		// A whole run can finish with a mix of completed and failed chapters. The failure manifest
		// must surface in load-state before the user can retry an individual chapter.
		if n, err := plan.SyncContentFromArtifacts(ctx, tenant, project, priorID, assets, log); err != nil || n != 1 {
			t.Fatalf("failed whole-run artifact wrote %d chapters, err = %v", n, err)
		}
		failedState, err := plan.LoadState(ctx, tenant, project)
		if err != nil {
			t.Fatal(err)
		}
		initial = failedState.ContentGenerationSections
		for id, expected := range map[string]string{second: "需要重试", unrelated: "保留失败原因"} {
			section, _ := initial[id].(map[string]any)
			if section["status"] != "error" || section["error"] != expected {
				t.Fatalf("failed whole-run chapter %s lost its status: %+v", id, section)
			}
		}
		oldStatus := "pending"
		var oldBody string
		if replaceExisting {
			oldBody = "<p>第二章已验收的正文，重生成通过前继续使用。</p>"
			oldBody, err = openxml.EncodeRestrictedBody(oldBody)
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.UpdateSectionContentByProject(ctx, tenant, project, second, oldBody); err != nil {
				t.Fatal(err)
			}
			oldSections, _, err := plan.BuildContentSectionsFromNodes(ctx, tenant, project)
			if err != nil {
				t.Fatal(err)
			}
			initial[second] = oldSections[second]
			if err := plan.PersistContentGenerationSuccess(ctx, tenant, project, priorID, initial, 2); err != nil {
				t.Fatal(err)
			}
			priorState, err := plan.LoadState(ctx, tenant, project)
			if err != nil {
				t.Fatal(err)
			}
			initial = priorState.ContentGenerationSections
			oldStatus = "success"
		}
		_, stream := bus.Subscribe(ctx, events.Scope{TenantID: tenant, ProjectID: project}, []string{"task"})
		assertSections := func(sections map[string]any, status string) {
			t.Helper()
			retried, _ := sections[second].(map[string]any)
			if !reflect.DeepEqual(sections[first], initial[first]) || !reflect.DeepEqual(sections[unrelated], initial[unrelated]) || retried["status"] != status {
				t.Fatalf("targeted chapter status = %#v, want %s with existing sibling statuses", sections, status)
			}
		}
		requirement := "仅重试施工组织与排期"
		started := call("/content/generate", fmt.Sprintf(`{"nodeIds":[%q],"force":true,"requirement":%q,"totalWords":30000,"imageQuantityPercent":30,"useSavedImageLayouts":true,"enabledImageKinds":[%q]}`, second, requirement, imageKind))
		assertImagePrompt()
		taskID, _ := started["taskId"].(string)
		if started["sectionCount"] != float64(1) {
			t.Fatalf("targeted generation started %+v", started)
		}
		assertEvent := func(status string, progress float64) {
			t.Helper()
			timeout := time.After(4 * time.Second)
			for {
				select {
				case event := <-stream:
					var message struct {
						Task               map[string]any
						TechnicalPlanPatch struct {
							ContentGenerationSections map[string]any
						}
					}
					if err := json.Unmarshal(event.Data, &message); err != nil {
						t.Fatal(err)
					}
					sections := message.TechnicalPlanPatch.ContentGenerationSections
					if message.Task["progress"] == progress && sections != nil {
						assertSections(sections, status)
						return
					}
				case <-timeout:
					t.Fatalf("targeted generation did not send chapter statuses at progress %v", progress)
				}
			}
		}
		assertState := func(status, sectionStatus string) *service.PlanState {
			t.Helper()
			state, err := plan.LoadState(ctx, tenant, project)
			if err != nil {
				t.Fatal(err)
			}
			target := service.ContentGenerationTarget(state.ContentGenerationTask)
			if state.ContentGenerationTask["status"] != status || state.Outline[0].Content != retainedBody ||
				!reflect.DeepEqual(target.NodeIDs, []string{second}) || target.Requirement != requirement {
				t.Fatalf("targeted task state = %+v and scope = %+v", state.ContentGenerationTask, target)
			}
			if replaceExisting && status != "success" {
				if !reflect.DeepEqual(target.RetainedNodeIDs, []string{second}) || state.Outline[1].Content != oldBody ||
					!reflect.DeepEqual(state.ContentGenerationSections[second], initial[second]) {
					t.Fatalf("replacement draft changed existing content or status: target=%+v body=%q section=%+v", target, state.Outline[1].Content, state.ContentGenerationSections[second])
				}
			}
			assertSections(state.ContentGenerationSections, sectionStatus)
			return state
		}
		assertEvent(oldStatus, 5)
		assertState("running", oldStatus)
		if marked, err := plan.PersistContentGenerationInterrupted(ctx, tenant, project, priorID, "过期中断"); err != nil || marked {
			t.Fatalf("superseded task interruption was marked: %t, err = %v", marked, err)
		}
		assertState("running", oldStatus)
		assertEvent(oldStatus, 10)
		if paused := call("/tasks/pause-content-generation", "{}"); paused["status"] != "paused" {
			t.Fatalf("targeted pause returned %+v", paused)
		}
		assertState("paused", oldStatus)
		resumed := call("/content/resume", fmt.Sprintf(`{"taskId":%q}`, taskID))
		if resumed["taskId"] != taskID || resumed["pendingCount"] != float64(1) {
			t.Fatalf("targeted resume returned %+v", resumed)
		}
		assertImagePrompt()
		lock.Lock()
		dir, prompt := workdir, latestPrompt
		lock.Unlock()
		if !strings.Contains(prompt, requirement) || strings.Contains(prompt, first) || strings.Contains(prompt, unrelated) || strings.Contains(prompt, "全文不少于 30000 字") {
			t.Fatalf("targeted resume prompt used the wrong requirement or scope: %s", prompt)
		}
		assertEvent(oldStatus, 10)
		assertState("running", oldStatus)
		call("/tasks/pause-content-generation", "{}")

		// Commit a manifest that claims to contain an unselected chapter. Only the selected artifact may change the outline.
		manifestPath := filepath.Join(dir, content.ManifestFile)
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		var manifest content.Manifest
		if err := json.Unmarshal(raw, &manifest); err != nil || len(manifest.Generated) != 1 || manifest.Generated[0].NodeID != second {
			t.Fatalf("targeted manifest was not limited to the selected chapter: %+v, %v", manifest, err)
		}
		manifest.Generated[0].Status = "done"
		manifest.Generated = append(manifest.Generated, content.SectionState{
			NodeID: first, Title: "第1章", File: "unselected.html", Status: "done",
		})
		raw, err = json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifestPath, raw, 0600); err != nil {
			t.Fatal(err)
		}
		sectionsDir := filepath.Join(dir, content.SectionsDir)
		if err := os.MkdirAll(sectionsDir, 0700); err != nil {
			t.Fatal(err)
		}
		newBody := "<p>重试后完成的正文。</p>"
		if err := os.WriteFile(filepath.Join(sectionsDir, manifest.Generated[0].File), []byte(newBody), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sectionsDir, "unselected.html"), []byte("<p>不应回写到第一章</p>"), 0600); err != nil {
			t.Fatal(err)
		}
		expectedSaved := float64(1)
		if replaceExisting {
			expectedSaved = 0
		}
		if result := call("/content/result", fmt.Sprintf(`{"taskId":%q,"save":true}`, taskID)); result["savedCount"] != expectedSaved {
			t.Fatalf("targeted workspace result saved unexpected chapters: %+v", result)
		}
		assertState("paused", oldStatus)
		if _, err := assets.CommitWorkspace(ctx, storage.Scope{TenantID: tenant, ProjectID: project}, "", dir, artifact.CommitRules{
			TaskID: taskID, Kind: artifact.KindContent, Include: []string{content.ManifestFile, content.SectionsDir + "/**"},
		}); err != nil {
			t.Fatal(err)
		}
		if replaceExisting {
			if n, err := plan.SyncPartialContentFromArtifacts(ctx, tenant, project, taskID, assets, log); err != nil || n != 0 {
				t.Fatalf("replacement failure committed %d draft chapters, err = %v", n, err)
			}
			if err := plan.PersistContentGenerationFailed(ctx, tenant, project, taskID, "模拟替换章生成失败"); err != nil {
				t.Fatal(err)
			}
			assertState("error", "success")
		}
		if n, err := plan.SyncContentFromArtifacts(ctx, tenant, project, taskID, assets, log); err != nil || n != 1 {
			t.Fatalf("targeted artifact sync wrote %d chapters, err = %v", n, err)
		}
		state := assertState("success", "success")
		if body, err := openxml.EncodeRestrictedBody(newBody); err != nil || state.Outline[1].Content != body {
			t.Fatalf("targeted artifact result mismatch, err = %v", err)
		}
		if n, err := plan.SyncContentFromArtifacts(ctx, tenant, project, priorID, assets, log); err == nil || n != 0 {
			t.Fatalf("superseded task sync wrote %d chapters, err = %v", n, err)
		}
		if marked, err := plan.PersistContentGenerationInterrupted(ctx, tenant, project, taskID, "迟到的中断"); err != nil || marked {
			t.Fatalf("completed task interruption was marked: %t, err = %v", marked, err)
		}
		assertState("success", "success")
		if replaceExisting {
			return
		}
		sections := map[string]any{second: map[string]any{"id": second, "status": "running", "content": " 	 "}}
		if _, err := plan.PersistContentGenerationStartWithLayout(ctx, tenant, project, taskID, sections, false,
			service.TargetedContentGeneration{NodeIDs: []string{second}, Requirement: requirement}, nil, service.ContentWordRange{}, nil); err != nil {
			t.Fatal(err)
		}
		if marked, err := plan.PersistContentGenerationInterrupted(ctx, tenant, project, taskID, "当前任务中断"); err != nil || !marked {
			t.Fatalf("current task interruption was not marked: %t, err = %v", marked, err)
		}
		interrupted := assertState("interrupted", "pending")
		if logs, _ := interrupted.ContentGenerationTask["logs"].([]any); !reflect.DeepEqual(logs, []any{"正文生成任务已启动", "当前任务中断"}) {
			t.Fatalf("interruption lost preexisting logs: %+v", logs)
		}
		return
	}
	startRequest := fmt.Sprintf(`{"imageQuantityPercent":100,"enabledImageKinds":[%q],"useSavedImageLayouts":%t}`, imageKind, !legacy)
	if !legacy {
		preview := call("/content/preview-image-plan", `{"useSavedImageLayouts":true}`)
		previewPlan := preview["plan"].(map[string]any)
		if previewPlan["totalGroups"] != float64(2) || previewPlan["totalImages"] != float64(8) {
			t.Fatalf("preview ignored saved layout: %+v", previewPlan)
		}
	}
	started := call("/content/generate", startRequest)
	assertImagePrompt()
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
		// Older workspaces predate the saved allocation as well as the format marker.
		if _, err := pool.Exec(ctx, `UPDATE technical_plan_meta
SET extra = extra #- '{contentGenerationTask,image_plan}' #- '{contentGenerationTask,postprocessing}'
WHERE tenant_id = $1 AND project_id = $2`, tenant, project); err != nil {
			t.Fatal(err)
		}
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
	if !legacy {
		call("/technical-plan/save-content-generation-options", `{"imageQuantity":0,"useFourImagesLayout":false,"htmlImageTypes":"后续任务才使用的类型"}`)
	}
	if resumed := call("/content/generate", "{\"resume\":true}"); resumed["taskId"] != taskID || resumed["completedCount"] != float64(0) {
		t.Fatalf("resume before any output returned %+v", resumed)
	}
	assertImagePrompt()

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
	assertImagePrompt()
	run, err := runSvc.Get(ctx, taskID)
	if err != nil || run.Status != taskrun.StatusRunning || run.WorkspaceDir != dir || run.FinishedAt != nil {
		t.Fatalf("resumed task record = %+v, %v", run, err)
	}
	contents, err := os.ReadFile(written)
	if err != nil || string(contents) != body {
		t.Fatalf("completed chapter changed after resume, err = %v", err)
	}
	lock.Lock()
	if runs != 3 || pauses != 2 || strings.Count(latestPrompt, first) != 1 ||
		!strings.Contains(latestPrompt, "sections/"+manifest.Generated[1].File) ||
		strings.Contains(latestPrompt, "sections/"+manifest.Generated[0].File) ||
		strings.Contains(latestPrompt, "受限 HTML 正文") == legacy {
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
	finished := call("/tasks/resume-content-generation", fmt.Sprintf("{\"taskId\":%q}", taskID))
	expectedStatus := "success"
	if legacy {
		if finished["status"] != "already-complete" {
			t.Fatalf("legacy resume after all chapters were written returned %+v", finished)
		}
	} else {
		if finished["resumed"] != true || finished["pendingCount"] != float64(0) {
			t.Fatalf("HTML resume did not advance to the saved audit stage: %+v", finished)
		}
		lock.Lock()
		if runs != 4 || latestPrompt != "" {
			t.Errorf("expected only postprocessing after all chapters were written")
		}
		lock.Unlock()
		call("/tasks/pause-content-generation", "{}")
		expectedStatus = "paused"
	}
	state, err = plan.LoadState(ctx, tenant, project)
	if err != nil || state.ContentGenerationTask["status"] != expectedStatus ||
		state.Outline[0].Content != expectedBody || state.Outline[1].Content != expectedSecondBody {
		t.Fatalf("checkpoint failed to retain both complete chapters, err = %v", err)
	}
}
