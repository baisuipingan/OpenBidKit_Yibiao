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
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/secret"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/taskrun"
	"github.com/patrick/yibiao-web/internal/service/workspace"
	"github.com/patrick/yibiao-web/internal/store"
)

func TestAgentMonitorTaskScopesPublishedOutputs(t *testing.T) {
	dsn := os.Getenv("YIBIAO_MONITOR_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set YIBIAO_MONITOR_TEST_DATABASE_URL to an isolated PostgreSQL database")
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
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ws, err := workspace.NewManager(t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	settingsSvc := settings.NewService(pool, secret.PlainCipher{}, "", log)
	runs := taskrun.NewService(pool, log)
	backend, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, backend, log)
	h := NewAgent(agent.NewService(nil, ws, log), nil, settingsSvc, store.New(pool), runs, assets)

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	createTenant := func(id uuid.UUID) {
		t.Helper()
		exec("INSERT INTO tenants (id, slug, name) VALUES ($1, $2, 'monitor fixture')", id, id.String())
		t.Cleanup(func() {
			cleanup, err := pgxpool.New(context.Background(), dsn)
			if err != nil {
				t.Error(err)
				return
			}
			defer cleanup.Close()
			if _, err = cleanup.Exec(context.Background(), "DELETE FROM tenants WHERE id = $1", id); err != nil {
				t.Error(err)
			}
		})
		if err := settingsSvc.SaveDeveloperMode(ctx, id.String(), true); err != nil {
			t.Fatal(err)
		}
	}
	tenant, otherTenant := uuid.New(), uuid.New()
	createTenant(tenant)
	createTenant(otherTenant)
	owner, otherOwner, tenantOwner := uuid.New(), uuid.New(), uuid.New()
	for user, scope := range map[uuid.UUID]uuid.UUID{owner: tenant, otherOwner: tenant, tenantOwner: otherTenant} {
		exec("INSERT INTO users (id, tenant_id, email, password_hash) VALUES ($1, $2, $3, 'fixture')", user, scope, user.String()+"@example.invalid")
	}
	project, otherProject, tenantProject := uuid.New(), uuid.New(), uuid.New()
	for projectID, scope := range map[uuid.UUID]uuid.UUID{project: tenant, otherProject: tenant, tenantProject: otherTenant} {
		exec("INSERT INTO projects (id, tenant_id, name) VALUES ($1, $2, 'monitor fixture')", projectID, scope)
	}
	task, otherTask, successfulTask := uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO task_runs (tenant_id, project_id, task_id, owner_id, kind, status, error, workspace_dir, progress, session_id)
VALUES ($1,$2,$3,$4,'content-generation','error','模型没有返回有效的检查结果 JSON 数组','/sensitive-path','{"prompt":"sensitive-prompt"}','sensitive-session'),
       ($1,$2,$5,$4,'content-generation','running','','','{}',''),
       ($1,$2,$6,$4,'content-generation','success','stale-error','','{}','')`, tenant, project, task, owner, otherTask, successfulTask)
	insertAsset := func(tenant, project, owner, task uuid.UUID, name, kind, source string, deleted bool) uuid.UUID {
		t.Helper()
		id := uuid.New()
		storageKey := fmt.Sprintf("monitor-test/%s", id)
		content := "download:" + name
		if _, err := backend.Put(ctx, storageKey, strings.NewReader(content), int64(len(content)), "text/plain"); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO assets (id, tenant_id, project_id, owner_id, task_id, name, mime_type, kind, source, storage_key, size_bytes, deleted_at)
VALUES ($1,$2,$3,$4,$5,$6,'text/plain',$7,$8,$9,$10,CASE WHEN $11 THEN now() ELSE NULL END)`,
			id, tenant, project, owner, task, name, kind, source, storageKey, len(content), deleted)
		return id
	}
	output := insertAsset(tenant, project, owner, task, "章节正文.html", artifact.KindContent, "agent", false)
	insertAsset(tenant, otherProject, owner, task, "excluded-project", artifact.KindContent, "agent", false)
	insertAsset(tenant, project, otherOwner, task, "excluded-owner", artifact.KindContent, "agent", false)
	insertAsset(otherTenant, tenantProject, tenantOwner, task, "excluded-tenant", artifact.KindContent, "agent", false)
	insertAsset(tenant, project, owner, otherTask, "excluded-task", artifact.KindContent, "agent", false)
	uploadedOutput := insertAsset(tenant, project, owner, task, "excluded-source", artifact.KindContent, "upload", false)
	wrongKindOutput := insertAsset(tenant, project, owner, task, "excluded-kind", "diagnostics", "agent", false)
	deletedOutput := insertAsset(tenant, project, owner, task, "excluded-deleted", artifact.KindContent, "agent", true)

	e := echo.New()
	request := func(tenant, owner, header, body uuid.UUID, id string) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(map[string]string{"taskId": id, "projectId": body.String()})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/agent/monitor-task", bytes.NewReader(data))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		res := httptest.NewRecorder()
		c := e.NewContext(req, res)
		c.Set(middleware.CtxTenantID, tenant.String())
		c.Set(middleware.CtxUserID, owner.String())
		if header != uuid.Nil {
			c.Set(middleware.CtxProject, header.String())
		}
		if err := h.MonitorTask(c); err != nil {
			httpx.ErrorHandler(err, c)
		}
		return res
	}
	downloadRequest := func(tenant, owner, project, taskID, assetID uuid.UUID) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/agent/monitor-task/"+taskID.String()+"/outputs/"+assetID.String()+"/download", nil)
		res := httptest.NewRecorder()
		c := e.NewContext(req, res)
		c.Set(middleware.CtxTenantID, tenant.String())
		c.Set(middleware.CtxUserID, owner.String())
		c.Set(middleware.CtxProject, project.String())
		c.SetParamNames("taskId", "assetId")
		c.SetParamValues(taskID.String(), assetID.String())
		if err := h.DownloadMonitorTaskOutput(c); err != nil {
			httpx.ErrorHandler(err, c)
		}
		return res
	}
	for _, test := range []struct {
		name                        string
		tenant, user, project, body uuid.UUID
		id                          string
		status                      int
	}{
		{"project header", tenant, owner, project, otherProject, task.String(), http.StatusOK},
		{"project in body", tenant, owner, uuid.Nil, project, task.String(), http.StatusOK},
		{"wrong project", tenant, owner, otherProject, project, task.String(), http.StatusNotFound},
		{"different user", tenant, otherOwner, project, project, task.String(), http.StatusNotFound},
		{"different tenant", otherTenant, tenantOwner, tenantProject, tenantProject, task.String(), http.StatusNotFound},
		{"foreign project", otherTenant, tenantOwner, project, project, task.String(), http.StatusNotFound},
		{"invalid task", tenant, owner, project, project, "invalid", http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			res := request(test.tenant, test.user, test.project, test.body, test.id)
			if res.Code != test.status {
				t.Fatalf("got %d want %d: %s", res.Code, test.status, res.Body)
			}
			if strings.Contains(res.Body.String(), "sensitive-path") || strings.Contains(res.Body.String(), "sensitive-prompt") ||
				strings.Contains(res.Body.String(), "sensitive-session") || strings.Contains(res.Body.String(), "excluded-") {
				t.Fatalf("unexpected private data: %s", res.Body)
			}
			if res.Code != http.StatusOK {
				return
			}
			var result struct {
				Data struct {
					Task     taskrun.MonitorTask
					Outputs  []artifact.AgentOutput
					Timeline []agent.MonitorTimelineEvent
				}
			}
			if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			data := result.Data
			if data.Task.TaskID != task || data.Task.Status != "error" ||
				data.Task.Error != "模型没有返回有效的检查结果 JSON 数组" ||
				data.Timeline == nil || len(data.Outputs) != 1 || data.Outputs[0].ID != output {
				t.Fatalf("unexpected response: %+v", data)
			}
		})
	}
	history, err := runs.ListMonitorHistory(ctx, tenant, project, owner)
	if err != nil {
		t.Fatal(err)
	}
	historyErrors := make(map[uuid.UUID]string, len(history))
	for _, item := range history {
		historyErrors[item.TaskID] = item.Error
	}
	if historyErrors[task] != "模型没有返回有效的检查结果 JSON 数组" || historyErrors[successfulTask] != "" {
		t.Fatalf("unexpected task history errors: %+v", historyErrors)
	}

	validDownload := downloadRequest(tenant, owner, project, task, output)
	if validDownload.Code != http.StatusOK || validDownload.Body.String() != "download:章节正文.html" ||
		validDownload.Header().Get(echo.HeaderContentType) != "text/plain" ||
		!strings.Contains(validDownload.Header().Get(echo.HeaderContentDisposition), "filename*=UTF-8''") {
		t.Fatalf("unexpected output download: status=%d headers=%v body=%q", validDownload.Code, validDownload.Header(), validDownload.Body.String())
	}

	for _, test := range []struct {
		name    string
		tenant  uuid.UUID
		owner   uuid.UUID
		project uuid.UUID
		task    uuid.UUID
		asset   uuid.UUID
	}{
		{"wrong-project", tenant, owner, otherProject, task, output},
		{"wrong-owner", tenant, otherOwner, project, task, output},
		{"wrong-tenant", otherTenant, tenantOwner, tenantProject, task, output},
		{"wrong-task", tenant, owner, project, otherTask, output},
		{"uploaded-asset", tenant, owner, project, task, uploadedOutput},
		{"wrong-kind", tenant, owner, project, task, wrongKindOutput},
		{"deleted-output", tenant, owner, project, task, deletedOutput},
	} {
		t.Run("download-"+test.name, func(t *testing.T) {
			res := downloadRequest(test.tenant, test.owner, test.project, test.task, test.asset)
			if res.Code != http.StatusNotFound {
				t.Fatalf("got %d want %d: %s", res.Code, http.StatusNotFound, res.Body)
			}
		})
	}
	if err := settingsSvc.SaveDeveloperMode(ctx, tenant.String(), false); err != nil {
		t.Fatal(err)
	}
	if res := request(tenant, owner, project, project, task.String()); res.Code != http.StatusForbidden {
		t.Fatalf("developer mode restriction failed: %d %s", res.Code, res.Body)
	}
	if res := downloadRequest(tenant, owner, project, task, output); res.Code != http.StatusForbidden {
		t.Fatalf("download developer mode restriction failed: %d %s", res.Code, res.Body)
	}
}
