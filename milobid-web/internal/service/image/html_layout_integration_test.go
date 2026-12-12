package image

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"milobid-web/internal/config"
	"milobid-web/internal/db"
	"milobid-web/internal/service/agenttool"
	"milobid-web/internal/service/agenttool/tools"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/render"
	"milobid-web/internal/service/storage"
)

func TestHTMLLayoutRepairRegistersOnlyCorrectedFigure(t *testing.T) {
	dsn := os.Getenv("MILOBID_CONTENT_TEST_DATABASE_URL")
	renderer := os.Getenv("MILOBID_LAYOUT_TEST_RENDERER_URL")
	if dsn == "" || renderer == "" {
		t.Skip("requires disposable PostgreSQL and a Chromium render sidecar")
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
	tenant, project, task := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, "INSERT INTO tenants (id,slug,name) VALUES ($1,$2,'HTML repair fixture')", tenant, tenant); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM tenants WHERE id=$1", tenant)
	if _, err := pool.Exec(ctx, "INSERT INTO projects (id,tenant_id,name) VALUES ($1,$2,'HTML repair fixture')", project, tenant); err != nil {
		t.Fatal(err)
	}
	fs, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.Default()
	assets := artifact.NewService(pool, fs, log)
	registry := agenttool.NewRegistry("", "", log)
	service := NewService(render.NewClient(renderer, ""), nil, assets, log, nil)
	if err := tools.RegisterImageTools(registry, service); err != nil {
		t.Fatal(err)
	}
	invocation := agenttool.Invocation{
		TenantID: tenant, ProjectID: project, TaskID: task, WorkspaceDir: t.TempDir(),
		DocumentHTMLFigures: true, CheckHTMLFigureLayout: true,
	}
	call := func(markup string) *agenttool.Result {
		t.Helper()
		invocation.Args, _ = json.Marshal(agenttool.GenerateImageArgs{
			Kind: GenerationHTML, HTML: markup, FigureID: "process", FrameSize: "square",
		})
		result, err := registry.Invoke(ctx, "generate_image", invocation)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	bad := call(`<p style="font-size:12px">检验流程</p>`)
	issues, _ := bad.Data["layoutIssues"].([]string)
	if bad.Data["status"] != "needs_repair" || bad.Data["figureId"] != "process" || len(issues) == 0 || len(bad.Images) != 0 {
		t.Fatalf("bad image returned %+v", bad)
	}
	if items, err := assets.ListByTask(ctx, tenant, task); err != nil || len(items) != 0 {
		t.Fatalf("repair request registered %d images, err = %v", len(items), err)
	}
	sparse := call(`<p style="font-size:24px">检验流程</p>`)
	if sparse.Data["status"] != "needs_repair" || len(sparse.Images) != 0 {
		t.Fatalf("sparse figure did not trigger layout repair: %+v", sparse)
	}
	good := call(`<div style="font-size:28px;display:grid;grid-template-rows:repeat(3,1fr);height:90%">
		<div style="border:2px solid">进场检查</div><div style="border:2px solid">取样复核</div><div style="border:2px solid">记录归档</div>
	</div>`)
	items, err := assets.ListByTask(ctx, tenant, task)
	if len(good.Images) != 1 || err != nil || len(items) != 1 || items[0].Name != good.Images[0].Path {
		t.Fatalf("corrected image was not registered once: %+v, assets = %v, err = %v", good, items, err)
	}
}
