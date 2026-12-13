package handler

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/auth"
	"milobid-web/internal/config"
	"milobid-web/internal/db"
	"milobid-web/internal/http/httpx"
	"milobid-web/internal/http/middleware"
	"milobid-web/internal/service"
)

func TestPersonalWorkspaces(t *testing.T) {
	dsn := os.Getenv("MILOBID_WORKSPACE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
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
	mgr := auth.NewManager(config.AuthConfig{JWTSecret: uuid.NewString(), AccessTokenTTL: time.Hour, RefreshTokenTTL: time.Hour})
	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler
	h := NewAuth(service.NewAuthService(pool, mgr))
	h.Register(e.Group("/api/auth"))
	api := e.Group("/api", middleware.Auth(mgr, nil), middleware.ProjectScope(), middleware.WorkspaceScope(pool))
	api.GET("/auth/me", h.Me)
	api.GET("/admin", h.Me, middleware.RequireAdministrator)
	NewProject(pool).Register(api)
	call := func(path, token, project, doc, body string, status int, out any) {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/api"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("X-Project-Id", project)
		req.Header.Set("X-Document-Id", doc)
		w := httptest.NewRecorder()
		e.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d", path, w.Code, status)
		}
		if out != nil {
			var envelope struct {
				Data json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(envelope.Data, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	type account struct{ user, tenant, token, project, doc string }
	var accounts [2]account
	for i, role := range []string{"owner", "member"} {
		a := &accounts[i]
		a.user = uuid.NewString()
		a.tenant = uuid.NewString()
		a.doc = uuid.NewString()
		email := a.user + "@example.invalid"
		password := uuid.NewString()
		hash, err := mgr.HashPassword(password)
		if err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO tenants(id,slug,name) VALUES($1,$2,'Workspace')", a.tenant, a.user)
		defer exec("DELETE FROM tenants WHERE id=$1", a.tenant)
		exec("INSERT INTO users(id,tenant_id,email,password_hash,role,status) VALUES($1,$2,$3,$4,$5,'active')", a.user, a.tenant, email, hash, role)
		var login service.LoginResult
		call("/auth/login", "", "", "", fmt.Sprintf(`{"email":%q,"password":%q,"tenantId":%q}`, strings.ToUpper(email), password, accounts[0].tenant), 200, &login)
		if login.User.TenantID != a.tenant || login.User.ID != a.user || login.User.Role != role {
			t.Fatal("wrong workspace after login")
		}
		a.token = login.AccessToken
		var p projectView
		call("/projects/create", a.token, "", "", `{"name":"Same name"}`, 200, &p)
		a.project = p.ID
		var correct bool
		if err := pool.QueryRow(ctx, "SELECT tenant_id=$2 AND created_by=$3 FROM projects WHERE id=$1", p.ID, a.tenant, a.user).Scan(&correct); err != nil || !correct {
			t.Fatalf("project ownership: %v", err)
		}
		exec("INSERT INTO bid_documents(id,tenant_id,project_id,name) VALUES($1,$2,$3,'Document')", a.doc, a.tenant, p.ID)
	}
	for i, a := range accounts {
		other := accounts[1-i]
		var list struct {
			Items []projectView `json:"items"`
		}
		call("/projects/list", a.token, "", "", "{}", 200, &list)
		if len(list.Items) != 1 || list.Items[0].ID != a.project {
			t.Fatal("project list was not account-specific")
		}
		call("/auth/me", a.token, a.project, a.doc, "", 200, nil)
		call("/auth/me", a.token, other.project, "", "", 404, nil)
		call("/auth/me", a.token, a.project, other.doc, "", 404, nil)
		call("/projects/select", a.token, "", "", fmt.Sprintf(`{"projectId":%q}`, other.project), 404, nil)
		call("/admin", a.token, "", "", "", []int{200, 403}[i], nil)
	}
	exec("UPDATE users SET status='disabled' WHERE id=$1", accounts[1].user)
	call("/auth/me", accounts[1].token, "", "", "", 401, nil)
}
