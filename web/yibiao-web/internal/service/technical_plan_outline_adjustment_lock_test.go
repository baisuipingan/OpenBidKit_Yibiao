package service

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/agent/outline"
	"github.com/patrick/yibiao-web/internal/service/artifact"
)

func TestOutlineEditsRespectDocumentAdjustmentLock(t *testing.T) {
	dsn := os.Getenv("YIBIAO_OUTLINE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set YIBIAO_OUTLINE_TEST_DATABASE_URL to a disposable PostgreSQL database")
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
	assets := artifact.NewService(pool, nil, slog.Default())
	plan := NewTechnicalPlanService(pool, assets, slog.Default())
	tenant, project := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, "INSERT INTO tenants(id, slug, name) VALUES($1,$2,'Outline edit fixture')", tenant, tenant); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM tenants WHERE id=$1", tenant)
	if _, err := pool.Exec(ctx, "INSERT INTO projects(id, tenant_id, name) VALUES($1,$2,'Outline edit fixture')", project, tenant); err != nil {
		t.Fatal(err)
	}
	first, second := uuid.NewString(), uuid.NewString()
	original := []*outline.Node{{ID: first, Title: "第一章"}, {ID: second, Title: "第二章"}}
	if err := plan.SaveOutline(ctx, tenant, project, original, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE technical_plan_meta SET extra=extra || '{"documentAdjustmentEnabled":true}'::jsonb WHERE tenant_id=$1 AND project_id=$2`, tenant, project); err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"edit", "add-child", "delete"} {
		t.Run(reason, func(t *testing.T) {
			nodes := original
			switch reason {
			case "edit":
				nodes = []*outline.Node{{ID: first, Title: "已编辑"}, {ID: second, Title: "第二章"}}
			case "add-child":
				nodes = []*outline.Node{{ID: first, Title: "第一章", Children: []*outline.Node{{ID: uuid.NewString(), Title: "新增小节"}}}, {ID: second, Title: "第二章"}}
			case "delete":
				nodes = []*outline.Node{{ID: first, Title: "第一章"}}
			}
			err := plan.SaveEditedOutline(ctx, tenant, project, nodes, "", "", reason, nil)
			var apiError *httpx.APIError
			if !errors.As(err, &apiError) || apiError.Code != "DOCUMENT_ADJUSTMENT_ENABLED" {
				t.Fatalf("expected adjustment lock, got %v", err)
			}
		})
	}
	if err := plan.SaveEditedOutline(ctx, tenant, project, []*outline.Node{{ID: second, Title: "第二章"}, {ID: first, Title: "第一章"}}, "", "", "sort", nil); err != nil {
		t.Fatalf("sorting should remain available: %v", err)
	}
	state, err := plan.LoadState(ctx, tenant, project)
	if err != nil {
		t.Fatal(err)
	}
	if state.OutlineData == nil || len(state.OutlineData.Outline) != 2 || state.OutlineData.Outline[0].Title != "第二章" || !state.DocumentAdjustmentEnabled {
		raw, _ := json.Marshal(state)
		t.Fatalf("sort changed protected outline state: %s", raw)
	}
	if err := plan.SaveOutline(ctx, tenant, project, original, "", ""); err == nil {
		t.Fatal("full replacement bypassed the document adjustment lock")
	} else {
		var apiError *httpx.APIError
		if !errors.As(err, &apiError) || apiError.Code != "DOCUMENT_ADJUSTMENT_ENABLED" {
			t.Fatalf("replacement returned unexpected error: %v", err)
		}
	}
	if err := plan.ResetDocumentContent(ctx, tenant, project); err != nil {
		t.Fatal(err)
	}
	state, err = plan.LoadState(ctx, tenant, project)
	if err != nil || state.DocumentAdjustmentEnabled {
		t.Fatalf("reset did not re-enable manual editing: enabled=%t err=%v", state.DocumentAdjustmentEnabled, err)
	}
}
