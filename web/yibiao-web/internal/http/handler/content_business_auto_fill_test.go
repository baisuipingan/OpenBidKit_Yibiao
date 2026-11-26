package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	"github.com/patrick/yibiao-web/internal/service/agent/outline"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/secret"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestBusinessAutoFillPausesRetriesAndConfirmsWord(t *testing.T) {
	dsn, binary := os.Getenv("YIBIAO_CONTENT_TEST_DATABASE_URL"), os.Getenv("OPENXML_BINARY")
	if dsn == "" || binary == "" {
		t.Skip("requires disposable PostgreSQL and OpenXmlHelper")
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
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug,name) VALUES ($1,'business fill fixture') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM tenants WHERE id=$1", tenant)
	if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id,name) VALUES ($1,'business fill fixture') RETURNING id", tenant).Scan(&project); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	files, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, files, logger)
	plan := service.NewTechnicalPlanService(pool, assets, logger)
	word, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer word.Close()
	source := filepath.Join(t.TempDir(), "测试招标原件.docx")
	if err := os.WriteFile(source, rulePageTenderFixture(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.ImportTender(ctx, tenant, project, "", []string{source}); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	if err := plan.SaveOutline(ctx, tenant, project, []*outline.Node{
		{ID: id, Title: "商务承诺", ContentMode: "template-fill"},
	}, "资信项目验收样例", "已确认的项目概况"); err != nil {
		t.Fatal(err)
	}
	load := func() *service.PlanState {
		t.Helper()
		state, err := plan.LoadState(ctx, tenant, project)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	sources, err := plan.ListTenderWordBlocks(ctx, word, tenant, project, load())
	if err != nil || len(sources) != 1 {
		t.Fatalf("read source blocks: %+v %v", sources, err)
	}
	anchor := businesstemplate.SourceRange{SourceID: sources[0].SourceID, ContentHash: sources[0].ContentHash, StartBlock: 0, EndBlock: 2}
	sourceMap, err := json.Marshal(map[string]any{"word_sources": map[string]businesstemplate.SourceRange{id: anchor}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
UPDATE technical_plan_meta SET extra=jsonb_set(extra, '{appliedOutline}', $3::jsonb)
WHERE tenant_id=$1 AND project_id=$2`, tenant, project, sourceMap); err != nil {
		t.Fatal(err)
	}
	if err := plan.ExtractBusinessTemplate(ctx, word, tenant, project, "", nil); err != nil {
		t.Fatal(err)
	}
	review, err := plan.BusinessFillReview(ctx, tenant, project)
	if err != nil {
		t.Fatal(err)
	}
	units := review["units"].([]map[string]any)
	if len(units) != 1 {
		t.Fatalf("expected one field: %+v", units)
	}
	fieldID := units[0]["field_ids"].([]string)[0]
	prompts := make(chan string, 4)
	replies := make(chan string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || len(body.Messages) != 1 {
			t.Error("invalid business model request")
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		prompts <- body.Messages[0].Content
		select {
		case answer := <-replies:
			if answer == "" {
				http.Error(w, "fixture provider error", http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": answer}}}})
		case <-req.Context().Done():
		}
	}))
	defer func() {
		server.CloseClientConnections()
		server.Close()
	}()
	cfg := settings.NewService(pool, secret.PlainCipher{}, "", logger)
	if err := cfg.SaveText(ctx, tenant, settings.SaveTextRequest{BaseURL: server.URL + "/v1", APIKey: "fixture", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	tasks := NewTask(plan, nil, nil, nil, nil, cfg, assets, nil)
	tasks.SetTextAgent(agent.NewService(nil, nil, logger))
	content := NewContent(nil, plan, cfg, assets, nil)
	content.SetRulePageTasks(tasks)
	content.SetBusinessWord(word)
	content.SetActiveTracker(tasks)
	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, tenant)
			c.Set(middleware.CtxProject, project)
			return next(c)
		}
	})
	content.Register(e.Group("/api"))
	call := func(path, body string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api"+path, strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		response := httptest.NewRecorder()
		e.ServeHTTP(response, req)
		var envelope struct {
			OK   bool
			Data map[string]any
		}
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil || !envelope.OK {
			t.Fatalf("%s returned %d %s", path, response.Code, response.Body)
		}
		return envelope.Data
	}
	waitFor := func(status string) *service.PlanState {
		t.Helper()
		until := time.Now().Add(8 * time.Second)
		for time.Now().Before(until) {
			state := load()
			if state.BusinessContentReview != nil && state.BusinessContentReview.Status == status {
				return state
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("wanted business status %s: %+v", status, load().BusinessContentReview)
		return nil
	}
	awaitPrompt := func() string {
		t.Helper()
		select {
		case prompt := <-prompts:
			return prompt
		case <-time.After(4 * time.Second):
			t.Fatal("business model request did not start")
			return ""
		}
	}
	start := call("/content/generate", `{"disableImages":true}`)
	taskID := start["taskId"].(string)
	waitFor("filling")
	if prompt := awaitPrompt(); !strings.Contains(prompt, fieldID) || !strings.Contains(prompt, "项目名称") {
		t.Fatalf("model request missed tender or field ID: %s", prompt)
	}
	call("/tasks/pause-content-generation", "{}")
	waitFor("fill-paused")
	resume := func() {
		if out := call("/content/resume", fmt.Sprintf(`{"taskId":%q}`, taskID)); out["taskId"] != taskID {
			t.Fatalf("resume replaced parent task: %+v", out)
		}
	}
	resume()
	awaitPrompt()
	replies <- ""
	if state := waitFor("fill-error"); state.ContentGenerationTask["status"] != "error" {
		t.Fatalf("business failure did not fail completed technical task: %+v", state.ContentGenerationTask)
	}
	resume()
	awaitPrompt()
	replies <- `{"values":[{"field_id":"missing","value":"invalid"}]}`
	awaitPrompt()
	const value = "已取值的项目名称"
	replies <- fmt.Sprintf(`{"values":[{"field_id":%q,"value":%q}]}`, fieldID, value)
	waitFor("reviewing")
	filled, err := plan.BusinessFillReview(ctx, tenant, project)
	if err != nil || filled["units"].([]map[string]any)[0]["value"] != value {
		t.Fatalf("candidate did not reach editable review: %+v %v", filled, err)
	}
	blank, err := plan.PreviewBusinessChapter(ctx, word, tenant, project, id)
	if err != nil || bytes.Contains(blank, []byte(value)) || strings.Contains(rulePageWordXML(t, blank), value) {
		t.Fatalf("unconfirmed value entered Word: %v", err)
	}
	call("/tasks/confirm-business-fill-review", fmt.Sprintf(`{"taskId":%q,"values":[{"key":%q,"value":%q}]}`,
		taskID, filled["units"].([]map[string]any)[0]["key"], value))
	if state := waitFor("completed"); state.ContentGenerationTask["status"] != "success" {
		t.Fatalf("confirmation did not complete task: %+v", state.ContentGenerationTask)
	}
	document, err := plan.PreviewBusinessChapter(ctx, word, tenant, project, id)
	if err != nil || !strings.Contains(rulePageWordXML(t, document), value) {
		t.Fatalf("confirmed value was missing from Word: %v", err)
	}
}
