package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/workspace"
)

func TestContentResumeSavesCompletedWorkspaceAfterArtifactFailure(t *testing.T) {
	dsn := os.Getenv("YIBIAO_CONTENT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set YIBIAO_CONTENT_TEST_DATABASE_URL to a disposable PostgreSQL database")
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
	tenant, project := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, "INSERT INTO tenants (id, slug, name) VALUES ($1, $2, 'content fixture')", tenant, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO projects (id, tenant_id, name) VALUES ($1, $2, 'content fixture')", project, tenant); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	backend, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	storage := &contentSaveFixtureStorage{Backend: backend}
	storage.fail.Store(true)
	assets := artifact.NewService(pool, storage, log)
	work, err := workspace.NewManager(t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	const body = "<p>需要保留的正文。</p>"
	section := Section{NodeID: uuid.NewString(), Title: "正文节"}
	source := filepath.Join(t.TempDir(), "tender.md")
	if err := os.WriteFile(source, []byte("招标资料"), 0o600); err != nil {
		t.Fatal(err)
	}
	const sessionID = "save-fixture"
	ready := make(chan struct{}, 1)
	var stages atomic.Pointer[[]agent.Stage]
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/events") {
			select {
			case <-ready:
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"type\":\"task_end\",\"status\":\"success\"}\n\n")
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/run") {
			var request agent.RunRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			stages.Store(&request.Stages)
			if len(request.Stages) == 1 && request.Stages[0].ID == "generate-content" {
				dir := filepath.Join(work.Path(request.TaskID), SectionsDir)
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Error(err)
				}
				if err := os.WriteFile(filepath.Join(dir, expectedSectionFile(section, BodyFormatHTML, nil)), []byte(body), 0o600); err != nil {
					t.Error(err)
				}
			}
			ready <- struct{}{}
		}
		fmt.Fprintf(w, `{"ok":true,"data":{"sessionId":%q}}`, sessionID)
	}))
	defer fake.Close()
	agents := agent.NewService(agent.NewClient(fake.URL, ""), work, log)
	agents.SetStageCallbackURL(fake.URL)
	runs := contentSaveFixtureRuns{finished: make(chan string, 1)}
	agents.SetTaskRunRecorder(runs)

	runner := NewRunner(agents, assets, log)
	saving := make(chan string, 1)
	published := make(chan string, 1)
	runner.SetOnContentDone(func(_ context.Context, _, _, _ string, agentFailure, saveFailure error, _ *OriginalRestorationStats) (func(), error) {
		select {
		case taskID := <-saving:
			if taskID == "" {
				t.Error("saving phase missing task ID")
			}
		default:
			t.Error("saving phase was not announced before finalization")
		}
		if agentFailure != nil {
			t.Errorf("unexpected Agent error: %v", agentFailure)
		}
		status := "saved"
		if saveFailure != nil {
			status = "deferred"
		}
		return func() {
			select {
			case result := <-runs.finished:
				if status == "deferred" && !strings.Contains(result, "false: task commit deferred") || status == "saved" && result != "true: " {
					t.Errorf("completion record = %q, published = %s", result, status)
				}
			default:
				t.Error("published before saving the task record")
			}
			published <- status
		}, nil
	})
	options := StartOptions{
		TenantID: tenant, ProjectID: project, TenderMarkdownPath: source, Sections: []Section{section},
		Provider: agent.Provider{BaseURL: fake.URL, Model: "fixture", APIKey: "fixture"},
		OnSaving: func(_ context.Context, taskID string) { saving <- taskID },
	}
	waitForStatus := func(expected string) {
		t.Helper()
		select {
		case status := <-published:
			if status != expected {
				t.Fatalf("completion status = %q, want %q", status, expected)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("waiting for completion status %s", expected)
		}
	}
	first, err := runner.Start(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	waitForStatus("deferred")
	if _, err := os.Stat(filepath.Join(first.WorkspaceDir, ".release")); !os.IsNotExist(err) {
		t.Fatalf("retryable workspace was released: %v", err)
	}
	scan, err := runner.ScanResumeState(first.WorkspaceDir)
	if err != nil || !scan.FinalizationReady || !scan.Completed[section.NodeID] || scan.TotalWords == 0 {
		t.Fatalf("save checkpoint = %+v, error = %v", scan, err)
	}
	storage.fail.Store(false)
	options.Resume = &ResumeState{
		TaskID: first.TaskID, WorkspaceDir: first.WorkspaceDir, BodyFormat: scan.BodyFormat,
		SectionFiles: scan.SectionFiles, Completed: scan.Completed, CompletedCount: len(scan.Completed),
		FinalizeOnly: scan.FinalizationReady,
	}
	// An already completed postprocessing stage must not be rerun to save.
	options.OnAudit = func(context.Context, string, ProgressSnapshot) error {
		t.Error("audit reran on save-only resume")
		return nil
	}
	second, err := runner.Start(ctx, options)
	if err != nil || second.TaskID != first.TaskID {
		t.Fatalf("resume = %+v, error = %v", second, err)
	}
	waitForStatus("saved")
	replayed := *stages.Load()
	if len(replayed) != 1 || !replayed[0].SkipPrompt || replayed[0].ID != "save-content" {
		t.Fatalf("save retry entered a model stage: %+v", replayed)
	}
	list, err := assets.ListByTask(ctx, tenant, first.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	saved := make(map[string]bool)
	for _, asset := range list {
		saved[asset.Name] = true
	}
	if len(saved) != 2 || !saved[ManifestFile] || !saved[SectionsDir+"/"+expectedSectionFile(section, BodyFormatHTML, nil)] {
		t.Fatalf("saved assets = %v", saved)
	}
}

type contentSaveFixtureRuns struct{ finished chan string }

func (r contentSaveFixtureRuns) Create(context.Context, agent.TaskRunCreate) error      { return nil }
func (r contentSaveFixtureRuns) UpdateProgress(context.Context, string, map[string]any) {}
func (r contentSaveFixtureRuns) Finish(_ context.Context, _ string, success bool, message string) {
	r.finished <- fmt.Sprintf("%t: %s", success, message)
}

type contentSaveFixtureStorage struct {
	storage.Backend
	fail atomic.Bool
}

func (s *contentSaveFixtureStorage) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) (int64, error) {
	if s.fail.Load() && strings.HasSuffix(key, ".html") {
		return 0, errors.New("temporary storage failure")
	}
	return s.Backend.Put(ctx, key, r, size, mime)
}
