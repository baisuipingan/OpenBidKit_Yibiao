package handler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDeveloperLayoutUsageAndCleanup(t *testing.T) {
	layout := &DeveloperLayout{root: t.TempDir()}
	ctx := context.Background()
	tenant, account := uuid.New(), uuid.New()
	now := time.Now()
	old := now.Add(-2 * layoutFigureLifetime)
	ownerDir := filepath.Join(layout.root, tenant.String(), account.String())
	makeRun := func(ownerDir string) string {
		return filepath.Join(ownerDir, uuid.NewString(), uuid.NewString())
	}
	write := func(path, data string, modified time.Time) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
		return path
	}

	firstRun := makeRun(ownerDir)
	expired := write(filepath.Join(firstRun, uuid.NewString()+".png"), "expired", old)
	recent := write(filepath.Join(firstRun, uuid.NewString()+".jpg"), "recent", now)
	secondProject := write(filepath.Join(makeRun(ownerDir), uuid.NewString()+".gif"), "extra", old)
	note := write(filepath.Join(firstRun, "note.txt"), "unrelated", old)
	nested := write(filepath.Join(firstRun, uuid.NewString(), uuid.NewString()+".png"), "nested", old)
	otherTenant := write(filepath.Join(makeRun(filepath.Join(layout.root, uuid.NewString(), account.String())), uuid.NewString()+".png"), "other tenant", old)
	otherAccount := write(filepath.Join(makeRun(filepath.Join(layout.root, tenant.String(), uuid.NewString())), uuid.NewString()+".png"), "other user", old)
	fileLink := filepath.Join(firstRun, uuid.NewString()+".png")
	if err := os.Symlink(otherAccount, fileLink); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(ownerDir, uuid.NewString())
	if err := os.Symlink(filepath.Dir(filepath.Dir(otherAccount)), dirLink); err != nil {
		t.Fatal(err)
	}

	retained, expiredBytes, err := layout.figureUsage(ctx, tenant, account)
	if err != nil || retained != 6 || expiredBytes != 12 {
		t.Fatalf("usage = (%d, %d, %v), want (6, 12, nil)", retained, expiredBytes, err)
	}
	freed, failed, err := layout.cleanExpiredFigures(ctx, tenant, account)
	if err != nil || freed != 12 || failed != 0 {
		t.Fatalf("cleanup = (%d, %d, %v), want (12, 0, nil)", freed, failed, err)
	}
	for _, path := range []string{expired, secondProject} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expired figure remains at %s: %v", path, err)
		}
	}
	for _, path := range []string{recent, note, nested, otherTenant, otherAccount, fileLink, dirLink} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("retained file was removed at %s: %v", path, err)
		}
	}
	if freed, failed, err := layout.cleanExpiredFigures(ctx, tenant, account); err != nil || freed != 0 || failed != 0 {
		t.Fatalf("second cleanup = (%d, %d, %v), want (0, 0, nil)", freed, failed, err)
	}
}
