package artifact

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"milobid-web/internal/config"
	"milobid-web/internal/db"
	"milobid-web/internal/service/storage"
)

func TestGetAgentTaskOutputUsesCompleteOwnerScope(t *testing.T) {
	dsn := os.Getenv("MILOBID_AGENT_OUTPUT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set MILOBID_AGENT_OUTPUT_TEST_DATABASE_URL to an isolated PostgreSQL database")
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

	tenantID, otherTenantID, ownerTenantID := uuid.New(), uuid.New(), uuid.New()
	ownerID, otherOwnerID := uuid.New(), uuid.New()
	projectID, otherProjectID := uuid.New(), uuid.New()
	taskID, otherTaskID := uuid.New(), uuid.New()
	for _, tenantID := range []uuid.UUID{tenantID, otherTenantID, ownerTenantID} {
		if _, err := pool.Exec(ctx, "INSERT INTO tenants (id, slug, name) VALUES ($1,$2,'agent output test')", tenantID, tenantID.String()); err != nil {
			t.Fatal(err)
		}
	}
	for userID, tenantID := range map[uuid.UUID]uuid.UUID{ownerID: tenantID, otherOwnerID: ownerTenantID} {
		if _, err := pool.Exec(ctx, "INSERT INTO users (id,tenant_id,email,password_hash) VALUES ($1,$2,$3,'fixture')", userID, tenantID, userID.String()+"@example.invalid"); err != nil {
			t.Fatal(err)
		}
	}
	for projectID, tenantID := range map[uuid.UUID]uuid.UUID{projectID: tenantID, otherProjectID: tenantID} {
		if _, err := pool.Exec(ctx, "INSERT INTO projects (id,tenant_id,name) VALUES ($1,$2,'agent output test')", projectID, tenantID); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		cleanup, err := pgxpool.New(context.Background(), dsn)
		if err != nil {
			t.Error(err)
			return
		}
		defer cleanup.Close()
		if _, err := cleanup.Exec(context.Background(), "DELETE FROM tenants WHERE id = ANY($1)", []uuid.UUID{tenantID, otherTenantID, ownerTenantID}); err != nil {
			t.Error(err)
		}
	})

	backend, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(pool, backend, slog.New(slog.NewTextHandler(io.Discard, nil)))
	content := "published task output"
	asset, err := service.Put(ctx, PutRequest{
		Scope: storage.Scope{TenantID: tenantID.String(), ProjectID: projectID.String()}, OwnerID: ownerID.String(),
		Name: "章节正文.html", Kind: KindContent, MimeType: "text/html", Content: strings.NewReader(content),
		Size: int64(len(content)), Source: "agent", TaskID: taskID.String(),
	})
	if err != nil {
		t.Fatal(err)
	}

	reader, result, err := service.GetAgentTaskOutput(ctx, tenantID, projectID, ownerID, taskID, uuid.MustParse(asset.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content || result.Name != asset.Name || result.Kind != KindContent {
		t.Fatalf("unexpected output %q, asset %+v", data, result)
	}

	for _, scope := range []struct {
		name    string
		tenant  uuid.UUID
		project uuid.UUID
		owner   uuid.UUID
		task    uuid.UUID
	}{
		{"tenant", otherTenantID, projectID, ownerID, taskID},
		{"project", tenantID, otherProjectID, ownerID, taskID},
		{"owner", tenantID, projectID, otherOwnerID, taskID},
		{"task", tenantID, projectID, ownerID, otherTaskID},
	} {
		t.Run(scope.name, func(t *testing.T) {
			file, _, err := service.GetAgentTaskOutput(ctx, scope.tenant, scope.project, scope.owner, scope.task, uuid.MustParse(asset.ID))
			if !errors.Is(err, ErrAssetNotFound) {
				if file != nil {
					file.Close()
				}
				t.Fatalf("scope mismatch returned file=%t, err=%v", file != nil, err)
			}
		})
	}
}
