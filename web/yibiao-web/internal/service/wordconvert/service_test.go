package wordconvert

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/upload"
)

func conversionTestScope(t *testing.T) (*pgxpool.Pool, events.Scope) {
	t.Helper()
	dsn := os.Getenv("YIBIAO_WORD_CONVERSION_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set YIBIAO_WORD_CONVERSION_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	ctx := t.Context()
	if err := db.Migrate(ctx, config.DBConfig{URL: dsn}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var scope events.Scope
	if err := pool.QueryRow(ctx, `INSERT INTO tenants(slug,name) VALUES($1,'Conversion Test') RETURNING id::text`, uuid.NewString()).Scan(&scope.TenantID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DELETE FROM tenants WHERE id=$1`, scope.TenantID); err != nil {
			t.Error(err)
		}
	})
	if err := pool.QueryRow(ctx, `INSERT INTO users(tenant_id,email,password_hash) VALUES($1,'fixture@example.test','unused') RETURNING id::text`, scope.TenantID).Scan(&scope.UserID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO projects(tenant_id,name) VALUES($1,'Test') RETURNING id::text`, scope.TenantID).Scan(&scope.ProjectID); err != nil {
		t.Fatal(err)
	}
	return pool, scope
}

func TestBatchRecoveryPreservesSourcesAndCompletedResults(t *testing.T) {
	pool, scope := conversionTestScope(t)
	ctx := t.Context()
	log := slog.Default()
	uploadRoot := t.TempDir()
	uploads, err := upload.NewService(uploadRoot, log)
	if err != nil {
		t.Fatal(err)
	}
	owner := upload.Owner{TenantID: scope.TenantID, UserID: scope.UserID}
	id, source, err := uploads.NewPending(owner, "", "合成样本.docx")
	if err != nil {
		t.Fatal(err)
	}
	const sourceBytes = "synthetic source"
	if _, err := uploads.Save(ctx, owner, id, "合成样本.docx", "", strings.NewReader(sourceBytes), 1024); err != nil {
		t.Fatal(err)
	}
	service := NewService(pool, uploads, nil, nil, log)
	outputs := Outputs{PDF: true, Image: true}
	if _, err := service.Execute(ctx, scope, "set-outputs", Command{Outputs: outputs}); err != nil {
		t.Fatal(err)
	}
	saved, err := service.Execute(ctx, scope, "add-files", Command{Paths: []string{source}})
	if err != nil {
		t.Fatal(err)
	}
	completed := Item{ID: uuid.NewString(), Status: "done", PageCount: 2, PageDone: 2, PDFAssetID: uuid.NewString(), ImagesAssetID: uuid.NewString()}
	other := scope
	if err := pool.QueryRow(ctx, `INSERT INTO projects(tenant_id,name) VALUES($1,'Other') RETURNING id::text`, scope.TenantID).Scan(&other.ProjectID); err != nil {
		t.Fatal(err)
	}
	for _, canceling := range []bool{false, true} {
		interrupted := snapshot(saved)
		interrupted.Running, interrupted.Canceling = true, canceling
		interrupted.Items[0].Status, interrupted.Items[0].PageCount = "rendering", 5
		interrupted.Items = append(interrupted.Items, completed)
		if err := saveBatch(ctx, pool, scope, interrupted); err != nil {
			t.Fatal(err)
		}
		reopenedUploads, err := upload.NewService(uploadRoot, log)
		if err != nil {
			t.Fatal(err)
		}
		restarted := NewService(pool, reopenedUploads, nil, nil, log)
		want := snapshot(saved)
		want.Items = append(want.Items, completed)
		if canceling {
			want.Items[0].Status = "canceled"
		}
		got, err := restarted.Execute(ctx, scope, "get-state", Command{})
		if err != nil || !reflect.DeepEqual(want, got) {
			t.Fatalf("incorrect batch state after restart (canceling=%t): %+v, %v", canceling, got, err)
		}
		path, err := reopenedUploads.Resolve(owner, got.Items[0].SourcePath)
		if err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != sourceBytes {
			t.Fatalf("source was lost: %s, %v", data, err)
		}
		if empty, err := restarted.Execute(ctx, other, "get-state", Command{}); err != nil || len(empty.Items) != 0 {
			t.Fatalf("another project received the queue: %+v, %v", empty, err)
		}
	}

	// A cold read of a running batch must recover it in the database. Hold a
	// row lock there and verify it cannot block access to a different project.
	interrupted := snapshot(saved)
	interrupted.Running = true
	if err := saveBatch(ctx, pool, scope, interrupted); err != nil {
		t.Fatal(err)
	}
	lock, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	if _, err := lock.Exec(ctx, `SELECT 1 FROM word_conversion_batches WHERE project_id=$1 FOR UPDATE`, scope.ProjectID); err != nil {
		t.Fatal(err)
	}
	cold := NewService(pool, uploads, nil, nil, log)
	reading := make(chan error, 1)
	readCtx, stopReading := context.WithCancel(ctx)
	defer stopReading()
	go func() {
		_, err := cold.Execute(readCtx, scope, "get-state", Command{})
		reading <- err
	}()
	for limit := time.After(2 * time.Second); ; {
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE 'SELECT state FROM word_conversion_batches%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case <-limit:
			t.Fatal("conversion recovery did not wait on the database row lock")
		case <-time.After(5 * time.Millisecond):
		}
	}
	otherRead := make(chan error, 1)
	go func() {
		_, err := cold.Execute(ctx, other, "get-state", Command{})
		otherRead <- err
	}()
	select {
	case err := <-otherRead:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a blocked conversion recovery stalled another project")
	}
	if err := lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-reading; err != nil {
		t.Fatal(err)
	}
}

func TestBatchResultRollbackRemovesOnlyNewStorage(t *testing.T) {
	pool, scope := conversionTestScope(t)
	ctx := t.Context()
	// A deferred check forces the database to reject COMMIT after both
	// output assets and the updated conversion list were written.
	commitTrigger := "reject_word_conversion_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	triggerSQL := `CREATE FUNCTION ` + commitTrigger + `() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN IF NEW.project_id = '` + scope.ProjectID + `'::uuid AND NEW.state->'items'->0->>'status' = 'done'
  THEN RAISE EXCEPTION 'forced conversion COMMIT rollback'; END IF; RETURN NEW; END; $$;
CREATE CONSTRAINT TRIGGER ` + commitTrigger + ` AFTER INSERT OR UPDATE ON word_conversion_batches
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION ` + commitTrigger + `();`
	if _, err := pool.Exec(ctx, triggerSQL); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), `DROP TRIGGER `+commitTrigger+` ON word_conversion_batches; DROP FUNCTION `+commitTrigger+`()`)
	backend, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, backend, slog.Default())
	const shared = "synthetic shared image export"
	sharedAsset, err := assets.Put(ctx, artifact.PutRequest{
		Scope: storage.Scope{TenantID: scope.TenantID, ProjectID: scope.ProjectID},
		Name:  "existing.zip", Kind: artifact.KindExport, Content: strings.NewReader(shared),
	})
	if err != nil {
		t.Fatal(err)
	}
	resultFiles := t.TempDir()
	pdfPath, imagePath := filepath.Join(resultFiles, "result.pdf"), filepath.Join(resultFiles, "result.zip")
	if err := os.WriteFile(pdfPath, []byte("synthetic unique PDF export"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imagePath, []byte(shared), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewService(pool, nil, assets, nil, slog.Default())
	for _, test := range []struct{ name, images, want string }{
		{"second output fails", filepath.Join(resultFiles, "missing.zip"), "missing.zip"},
		{"commit fails", imagePath, "forced conversion COMMIT rollback"},
	} {
		t.Run(test.name, func(t *testing.T) {
			item := Item{ID: uuid.NewString(), Status: "rendering"}
			current := &batch{state: State{Running: true, Items: []Item{item}}}
			err := service.saveResult(t.Context(), scope, current, item, "result", &Result{PDF: pdfPath, Images: test.images, Pages: 2}, pool.Begin)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("unexpected failure: %v", err)
			}
			var count int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM assets WHERE project_id = $1`, scope.ProjectID).Scan(&count); err != nil || count != 1 {
				t.Fatalf("rolled-back asset metadata remains: count=%d error=%v", count, err)
			}
			var files []string
			err = filepath.WalkDir(backend.Root(), func(path string, entry os.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				rel, err := filepath.Rel(backend.Root(), path)
				files = append(files, rel)
				return err
			})
			if err != nil || !reflect.DeepEqual(files, []string{filepath.FromSlash(sharedAsset.StorageKey)}) {
				t.Fatalf("rolled-back storage must leave only the original shared asset: files=%v error=%v", files, err)
			}
		})
	}
}

func TestBatchSurvivesUnacknowledgedResultCommit(t *testing.T) {
	for _, test := range []struct {
		name      string
		leaveOpen bool
		abort     bool
	}{
		{name: "already committed"},
		{name: "still in progress then committed", leaveOpen: true},
		{name: "still in progress then aborted", leaveOpen: true, abort: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			pool, scope := conversionTestScope(t)
			ctx := t.Context()
			const contents = "synthetic PDF export"
			pdfPath := filepath.Join(t.TempDir(), "result.pdf")
			if err := os.WriteFile(pdfPath, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			backend, err := storage.NewLocalFS(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			assets := artifact.NewService(pool, backend, slog.Default())
			service := NewService(pool, nil, assets, nil, slog.Default())
			item := Item{ID: uuid.NewString(), Status: "pending"}
			state := defaultState()
			state.Running, state.Items = true, []Item{item}
			if err := saveBatch(ctx, pool, scope, state); err != nil {
				t.Fatal(err)
			}
			workerCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			current := &batch{state: state, loaded: true, cancel: cancel}
			service.batches[scope] = current
			resultTx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer resultTx.Rollback(context.Background())
			begin := func(context.Context) (pgx.Tx, error) {
				return unacknowledgedCommit{Tx: resultTx, leaveOpen: test.leaveOpen}, nil
			}
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				service.runBatch(workerCtx, scope, current, func(ctx context.Context, scope events.Scope, current *batch, item Item, _ Outputs) error {
					return service.saveResult(ctx, scope, current, item, "result", &Result{PDF: pdfPath, Pages: 1}, begin)
				})
			}()
			select {
			case <-finished:
			case <-time.After(3 * time.Second):
				t.Fatal("worker kept writing the old queue while COMMIT was unresolved")
			}

			outputs := Outputs{Image: true}
			if test.leaveOpen {
				if current.pendingCommit == nil {
					t.Fatal("worker did not record the unconfirmed commit")
				}
				for _, action := range []string{"get-state", "set-outputs"} {
					requestCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
					_, err := service.Execute(requestCtx, scope, action, Command{Outputs: outputs})
					cancel()
					if !errors.Is(err, context.DeadlineExceeded) || current.pendingCommit == nil {
						t.Fatalf("%s bypassed the lock held by the unresolved transaction: %v", action, err)
					}
				}
				resolve := resultTx.Commit
				if test.abort {
					resolve = resultTx.Rollback
				}
				if err := resolve(ctx); err != nil {
					t.Fatal(err)
				}
			}
			got, err := service.Execute(ctx, scope, "set-outputs", Command{Outputs: outputs})
			if err != nil || got.Running || got.Outputs != outputs || len(got.Items) != 1 || current.pendingCommit != nil {
				t.Fatalf("unable to update recovered queue: %+v, %v", got, err)
			}
			reopened := NewService(pool, nil, assets, nil, slog.Default())
			stored, err := reopened.Execute(ctx, scope, "get-state", Command{})
			if err != nil || !reflect.DeepEqual(stored, got) {
				t.Fatalf("database does not match the recovered queue: %+v, %v", stored, err)
			}
			if test.abort {
				if got.Items[0].Status != "pending" || got.Items[0].PDFAssetID != "" {
					t.Fatalf("aborted result was not made retryable: %+v", got.Items[0])
				}
				if err := filepath.WalkDir(backend.Root(), func(path string, entry os.DirEntry, err error) error {
					if err == nil && !entry.IsDir() {
						t.Errorf("aborted transaction left a conversion file: %s", path)
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
				return
			}
			if got.Items[0].Status != "done" || got.Items[0].PDFAssetID == "" {
				t.Fatalf("worker overwrote the committed result: %+v", got.Items[0])
			}
			var key string
			if err := pool.QueryRow(ctx, `SELECT storage_key FROM assets WHERE id=$1`, got.Items[0].PDFAssetID).Scan(&key); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(filepath.Join(backend.Root(), key)); err != nil || string(data) != contents {
				t.Fatalf("committed download no longer exists: %q, %v", data, err)
			}
		})
	}
}

type unacknowledgedCommit struct {
	pgx.Tx
	leaveOpen bool
}

func (tx unacknowledgedCommit) Commit(ctx context.Context) error {
	if !tx.leaveOpen {
		if err := tx.Tx.Commit(ctx); err != nil {
			return err
		}
	}
	return errors.New("simulated loss of the COMMIT response")
}
