package upload

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveRequiresReadyOwnedUpload(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(t.TempDir(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	owner := Owner{TenantID: "company", UserID: "first"}
	other := Owner{TenantID: "company", UserID: "second"}
	if _, _, err := svc.NewPending(owner, "invalid", "file.md"); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("invalid ID returned %v", err)
	}
	if _, err := svc.Resolve(owner, filepath.Join(t.TempDir(), "file.md")); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("raw path returned %v", err)
	}
	id, reference, err := svc.NewPending(owner, "", "测试招标文件.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Resolve(owner, reference); !errors.Is(err, ErrPending) {
		t.Fatalf("pending upload returned %v", err)
	}
	if _, _, err := svc.NewPending(other, id, "copy.md"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign reservation returned %v", err)
	}
	if _, err := svc.Save(ctx, other, id, "copy.md", "text/markdown", strings.NewReader("data"), 10); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign save returned %v", err)
	}
	if _, err := svc.Save(ctx, owner, id, "测试招标文件.md", "text/markdown", strings.NewReader("data"), 10); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Resolve(other, reference); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign resolve returned %v", err)
	}
	path, err := svc.Resolve(owner, reference)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "测试招标文件.md" {
		t.Fatalf("unexpected filename %q", filepath.Base(path))
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "data" {
		t.Fatalf("read %q, %v", data, err)
	}
}

func TestCleanExpiredKeepsOtherOwnersAndRecentlyUsedUploads(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(t.TempDir(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	owner := Owner{TenantID: "company", UserID: "first"}
	other := Owner{TenantID: "company", UserID: "second"}
	addUpload := func(owner Owner) *Entry {
		t.Helper()
		id, _, err := svc.NewPending(owner, "", "file.md")
		if err != nil {
			t.Fatal(err)
		}
		entry, err := svc.Save(ctx, owner, id, "file.md", "text/markdown", strings.NewReader("data"), 10)
		if err != nil {
			t.Fatal(err)
		}
		svc.entries[id].lastUsed = time.Now().Add(-TTL - time.Minute)
		return entry
	}
	expired := addUpload(owner)
	inUse := addUpload(owner)
	foreign := addUpload(other)
	if _, err := svc.Resolve(owner, Scheme+inUse.ID); err != nil {
		t.Fatal(err)
	}
	if active, expired := svc.Usage(owner); active != 4 || expired != 4 {
		t.Fatalf("unexpected usage active=%d expired=%d", active, expired)
	}
	if freed, failed, err := svc.CleanExpired(ctx, owner); freed != 4 || failed != 0 || err != nil {
		t.Fatalf("cleanup freed=%d failed=%d err=%v", freed, failed, err)
	}
	if _, err := os.Stat(expired.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired file remains: %v", err)
	}
	for _, entry := range []*Entry{inUse, foreign} {
		if _, err := os.Stat(entry.Path); err != nil {
			t.Fatalf("preserved file %s failed stat: %v", entry.ID, err)
		}
	}
}

func TestSavedUploadSurvivesRestart(t *testing.T) {
	root := t.TempDir()
	open := func() *Service {
		svc, err := NewService(root, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc := open()
	owner := Owner{TenantID: "company", UserID: "first"}
	id, ref, err := svc.NewPending(owner, "", "待导入的标书.md")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := svc.Save(t.Context(), owner, id, "待导入的标书.md", "text/markdown", strings.NewReader("材料"), 100)
	if err != nil {
		t.Fatal(err)
	}
	svc = open()
	if _, err := svc.Resolve(Owner{TenantID: "company", UserID: "second"}, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another account resolved saved upload: %v", err)
	}
	if path, err := svc.Resolve(owner, ref); path != stored.Path || err != nil {
		t.Fatalf("resolve after restart = %q, %v", path, err)
	}
	entry, ok := svc.Get(owner, id)
	if !ok || !entry.Ready || entry.FileName != "待导入的标书.md" || entry.Size != int64(len("材料")) {
		t.Fatalf("restored upload = %+v", entry)
	}
	old := time.Now().Add(-TTL - time.Minute)
	if err := os.Chtimes(filepath.Join(filepath.Dir(entry.Path), uploadMetadataName), old, old); err != nil {
		t.Fatal(err)
	}
	svc = open()
	if freed, failed, err := svc.CleanExpired(t.Context(), owner); freed != entry.Size || failed != 0 || err != nil {
		t.Fatalf("cleanup after restart freed=%d failed=%d err=%v", freed, failed, err)
	}
	if _, err := open().Resolve(owner, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cleaned upload restored: %v", err)
	}
}
