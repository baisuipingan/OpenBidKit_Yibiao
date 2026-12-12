package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/config"
	"milobid-web/internal/db"
	"milobid-web/internal/http/middleware"
)

func TestCurrentProjectLeavesNewWorkspaceEmpty(t *testing.T) {
	dsn := os.Getenv("MILOBID_TENDER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set MILOBID_TENDER_TEST_DATABASE_URL to a disposable PostgreSQL database")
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
	tenant := uuid.NewString()
	if _, err := pool.Exec(ctx, "INSERT INTO tenants (id, slug, name) VALUES ($1, $2, 'Onboarding fixture')", tenant, tenant); err != nil {
		t.Fatal(err)
	}
	h := NewProject(pool)
	e := echo.New()
	post := func(route echo.HandlerFunc, body string) json.RawMessage {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)).WithContext(ctx)
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		out := httptest.NewRecorder()
		c := e.NewContext(req, out)
		c.Set(middleware.CtxTenantID, tenant)
		if err := route(c); err != nil {
			t.Fatal(err)
		}
		var result struct {
			OK   bool            `json:"ok"`
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil || !result.OK {
			t.Fatalf("unexpected response %s, error=%v", out.Body, err)
		}
		return result.Data
	}
	for range 2 {
		if got := post(h.Current, "{}"); string(got) != "null" {
			t.Fatalf("empty workspace should return null, got %s", got)
		}
	}
	var list struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(post(h.List, "{}"), &list); err != nil || list.Count != 0 {
		t.Fatalf("current-project reads created a project: %+v, %v", list, err)
	}
	var created, existing projectView
	if err := json.Unmarshal(post(h.Create, `{"name":"显式创建的工程"}`), &created); err != nil || created.ID == "" {
		t.Fatalf("explicit project creation failed: %+v, %v", created, err)
	}
	if err := json.Unmarshal(post(h.Current, "{}"), &existing); err != nil || existing.ID != created.ID {
		t.Fatalf("existing workspace did not resume its project: %+v, %v", existing, err)
	}
}
