package workspace

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCleanupRetainsResumableAndRunningWorkspaces(t *testing.T) {
	manager, err := NewManager(t.TempDir(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * MaxTTL)
	for _, id := range []string{"paused", "running", "failed-current", "superseded", "_sessions", "_agents"} {
		dir, err := manager.Create(id)
		if err != nil {
			t.Fatal(err)
		}
		if id == "failed-current" {
			marker := old.Format(time.RFC3339) + "\nfalse\n"
			if err := os.WriteFile(filepath.Join(dir, ".release"), []byte(marker), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}
	protected := map[string]struct{}{"paused": {}, "running": {}, "failed-current": {}}
	removed, err := manager.Cleanup(context.Background(), protected)
	if err != nil || removed != 1 {
		t.Fatalf("cleanup removed %d workspaces, error %v", removed, err)
	}
	for _, id := range []string{"paused", "running", "failed-current", "_sessions", "_agents"} {
		if _, err := os.Stat(manager.Path(id)); err != nil {
			t.Fatalf("workspace %q was removed: %v", id, err)
		}
	}
	if _, err := os.Stat(manager.Path("superseded")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("superseded workspace remains: %v", err)
	}
}

func TestAccountWorkspaceUsageAndCleanup(t *testing.T) {
	manager, err := NewManager(t.TempDir(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now()
	old := now.Add(-2 * MaxTTL)
	expired := old.Format(time.RFC3339) + "\nfalse\n"
	recent := now.Add(time.Hour).Format(time.RFC3339) + "\ntrue\n"
	makeWorkspace := func(marker string) string {
		t.Helper()
		id := uuid.NewString()
		dir, err := manager.Create(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "draft.md"), []byte("draft"), 0o600); err != nil {
			t.Fatal(err)
		}
		if marker != "" {
			if err := os.WriteFile(filepath.Join(dir, ".release"), []byte(marker), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
		return id
	}
	deletable := makeWorkspace(expired)
	active := makeWorkspace(expired)
	pending := makeWorkspace(recent)
	unreleased := makeWorkspace("")
	malformed := makeWorkspace("invalid")
	otherAccount := makeWorkspace(expired)
	if err := os.Symlink(manager.Path(otherAccount), filepath.Join(manager.Path(deletable), "other")); err != nil {
		t.Fatal(err)
	}
	rootLink := uuid.NewString()
	if err := os.Symlink(manager.Path(otherAccount), manager.Path(rootLink)); err != nil {
		t.Fatal(err)
	}

	ids := []string{deletable, active, pending, unreleased, malformed, rootLink, "_sessions", "../outside"}
	protected := map[string]struct{}{active: {}}
	wantExpired := int64(len("draft") + len(expired))
	wantRetained := int64(4*len("draft") + len(expired) + len(recent) + len("invalid"))
	retained, expiredBytes, err := manager.Usage(ctx, ids, protected)
	if err != nil || retained != wantRetained || expiredBytes != wantExpired {
		t.Fatalf("usage = (%d, %d, %v), want (%d, %d, nil)", retained, expiredBytes, err, wantRetained, wantExpired)
	}
	freed, failed, err := manager.CleanExpired(ctx, ids, protected)
	if err != nil || failed != 0 || freed != wantExpired {
		t.Fatalf("cleanup = (%d, %d, %v), want (%d, 0, nil)", freed, failed, err, wantExpired)
	}
	if _, err := os.Lstat(manager.Path(deletable)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired workspace remains: %v", err)
	}
	for _, id := range []string{active, pending, unreleased, malformed, otherAccount, rootLink} {
		if _, err := os.Lstat(manager.Path(id)); err != nil {
			t.Fatalf("work area %q was removed: %v", id, err)
		}
	}
	if freed, failed, err := manager.CleanExpired(ctx, ids, protected); err != nil || failed != 0 || freed != 0 {
		t.Fatalf("second cleanup = (%d, %d, %v), want (0, 0, nil)", freed, failed, err)
	}
}
