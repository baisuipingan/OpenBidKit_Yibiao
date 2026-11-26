package handler

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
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
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/secret"
	"github.com/patrick/yibiao-web/internal/service/settings"
)

func TestFeasibilityOutlineAdjustmentHTTP(t *testing.T) {
	dsn := os.Getenv("YIBIAO_FEASIBILITY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set YIBIAO_FEASIBILITY_TEST_DATABASE_URL to a disposable PostgreSQL database")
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
	if err := pool.QueryRow(ctx, "INSERT INTO tenants(slug,name) VALUES($1,'Adjustment Test') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "INSERT INTO projects(tenant_id,name) VALUES($1,'Adjustment Test') RETURNING id", tenant).Scan(&project); err != nil {
		t.Fatal(err)
	}

	modelCalls := make(chan string, 4)
	allowStaleReply := make(chan struct{})
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content string }
		}
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer fixture-key" ||
			json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 {
			t.Error("unexpected model request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		prompt := req.Messages[1].Content
		modelCalls <- prompt
		if strings.Contains(prompt, "等待手动调整") {
			select {
			case <-allowStaleReply:
			case <-r.Context().Done():
				return
			}
		}
		reply := `{"outline":[{"title":"建设背景","description":"介绍项目背景","knowledge_item_ids":["unapproved"]},{"title":"建设目标","description":"列出建设目标"}],"project_name":"错误项目名","summary":"拆分为建设背景和建设目标。"}`
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, reply)
	}))
	defer fixture.Close()
	svc := settings.NewService(pool, secret.PlainCipher{}, "", slog.Default())
	if err := svc.SaveText(ctx, tenant, settings.SaveTextRequest{Provider: "custom", BaseURL: fixture.URL + "/v1", Model: "fixture", APIKey: "fixture-key", RequestMode: "normal"}); err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler
	group := e.Group("", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, tenant)
			c.Set(middleware.CtxProject, project)
			return next(c)
		}
	})
	NewFeasibility(pool, nil, agent.NewService(nil, nil, slog.Default()), svc, nil).Register(group)
	post := func(path, payload string, status int) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, request)
		if rec.Code != status {
			t.Fatalf("%s status %d, want %d: %s", path, rec.Code, status, rec.Body.String())
		}
		return rec.Body.String()
	}
	const adjust = "/tasks/start-feasibility-outline-adjustment"
	const load = "/feasibility-report/load-state"
	readTask := func() (*feasibilityTask, string) {
		t.Helper()
		body := post(load, "{}", http.StatusOK)
		var res struct{ Data feasibilityStateView }
		if err := json.Unmarshal([]byte(body), &res); err != nil || res.Data.OutlineAdjustmentTask == nil {
			t.Fatalf("missing task state: %s (%v)", body, err)
		}
		return res.Data.OutlineAdjustmentTask, body
	}
	waitTask := func(status string) string {
		t.Helper()
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
			task, body := readTask()
			if task.Status != "running" {
				if task.Status != status {
					t.Fatalf("task = %s, want %s: %s", task.Status, status, body)
				}
				return body
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("task did not finish")
		return ""
	}

	post("/feasibility-report/save-project-info", `{"projectName":"孤立夹具"}`, http.StatusOK)
	post("/feasibility-report/save-analysis", `{"markdown":"已保存的资料分析"}`, http.StatusOK)
	post(adjust, `{"requirement":"调整"}`, http.StatusBadRequest)
	post("/feasibility-report/save-outline", `{"reason":"replace","outlineData":{"project_name":"孤立夹具","project_overview":"报告概述","outline":[{"id":"1","title":"最新手工目录","description":"概述"}]}}`, http.StatusOK)
	post("/feasibility-report/save-key-parameters", `{"markdown":"关键参数夹具"}`, http.StatusOK)
	post("/feasibility-report/save-chapter-content", `{"nodeId":"1","content":"正文夹具"}`, http.StatusOK)
	post(adjust, `{"requirement":"  "}`, http.StatusBadRequest)
	post(adjust, `{"requirement":"拆分项目概况"}`, http.StatusConflict)
	post(adjust, `{"requirement":"拆分项目概况","confirmInvalidateContent":true}`, http.StatusOK)
	body := waitTask("success")
	prompt := <-modelCalls
	if !strings.Contains(prompt, "最新手工目录") || !strings.Contains(prompt, "拆分项目概况") || strings.Contains(prompt, "正文夹具") {
		t.Fatal("model did not use the latest saved outline without chapter content")
	}
	for _, want := range []string{`"title":"建设背景"`, `"title":"建设目标"`, `"project_name":"孤立夹具"`, `"keyParametersMarkdown":""`, `"summary":"拆分为建设背景和建设目标。"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s in %s", want, body)
		}
	}
	for _, unwanted := range []string{"错误项目名", "unapproved", "正文夹具"} {
		if strings.Contains(body, unwanted) {
			t.Fatalf("unexpected %s in result", unwanted)
		}
	}

	post(adjust, `{"requirement":"等待手动调整"}`, http.StatusOK)
	select {
	case <-modelCalls:
	case <-time.After(4 * time.Second):
		t.Fatal("request did not reach fixture")
	}
	post(adjust, `{"requirement":"不应启动第二个任务"}`, http.StatusConflict)
	post("/feasibility-report/save-outline", `{"reason":"edit","outlineData":{"project_name":"孤立夹具","outline":[{"id":"1","title":"并发手工编辑","description":"保留手工编辑"}]}}`, http.StatusOK)
	close(allowStaleReply)
	body = waitTask("error")
	var state struct{ Data feasibilityStateView }
	if err := json.Unmarshal([]byte(body), &state); err != nil {
		t.Fatal(err)
	}
	outline := string(state.Data.OutlineData)
	if !strings.Contains(outline, "并发手工编辑") || strings.Contains(outline, "建设背景") {
		t.Fatalf("a stale model result overwrote the saved manual edit: %s", outline)
	}
}
