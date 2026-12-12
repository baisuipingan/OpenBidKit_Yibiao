package service

import (
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"milobid-web/internal/config"
	"milobid-web/internal/db"
	"milobid-web/internal/service/agent/outline"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/storage"
)

func TestGeneratedOutlineFinalizationRollsBackAndCanReplay(t *testing.T) {
	dsn := os.Getenv("MILOBID_OUTLINE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set MILOBID_OUTLINE_TEST_DATABASE_URL to a disposable PostgreSQL database")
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
	log := slog.Default()
	backend, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, backend, log)
	plan := NewTechnicalPlanService(pool, assets, log)
	tenant, project, task := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO tenants(id, slug, name) VALUES($1,$2,'Outline fixture')", tenant, tenant)
	defer pool.Exec(ctx, "DELETE FROM tenants WHERE id=$1", tenant)
	exec("INSERT INTO projects(id, tenant_id, name) VALUES($1,$2,'Outline fixture')", project, tenant)
	if err := plan.SaveOutline(ctx, tenant, project, []*outline.Node{{ID: "old", Title: "Old outline"}}, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := plan.PersistOutlineGenerationStart(ctx, tenant, project, task, &FoundationReference{Revision: "confirmed-basis"}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE technical_plan_meta SET extra=extra || '{"documentAdjustmentEnabled":true}'::jsonb
WHERE tenant_id=$1 AND project_id=$2`, tenant, project)
	scope := storage.Scope{TenantID: tenant, ProjectID: project}
	if _, err := assets.Put(ctx, artifact.PutRequest{Scope: scope, Kind: artifact.KindOutline, TaskID: task,
		Name: "outline.json", Content: strings.NewReader(`{"outline":[{"title":"New outline","content_mode":"ai-generate"}]}`)}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO task_runs(tenant_id, project_id, task_id, kind, status, session_id, workspace_dir)
VALUES($1,$2,$3,'outline-generation','success','old-session','fixture')`, tenant, project, task)
	exec(`UPDATE technical_plan_meta
SET extra=jsonb_set(jsonb_set(extra, '{outlineGenerationTask,stats}',
  '{"outline_selection":{"confirmed":true,"items":[{}]},"outline":{"phase":"done","current_leaf_count":1}}'),
  '{outlineRecovery}', '{"session_file":"fixture.jsonl","minimum_words":1000,"maximum_words":1500,"section_words":200,
  "word_adjustment":{"finalHash":"fixture"}}')
WHERE tenant_id=$1 AND project_id=$2`, tenant, project)
	restarts, err := plan.ListOutlineRestartTasks(ctx)
	if err != nil || len(restarts) != 1 || restarts[0].TaskID != task || restarts[0].Plan == nil {
		t.Fatalf("completed runner lost its final checkpoint: %+v, %v", restarts, err)
	}
	if err := plan.PrepareOutlineRestart(ctx, restarts[0]); err != nil {
		t.Fatal(err)
	}
	exec(`ALTER TABLE task_runs ADD CONSTRAINT fail_outline_finalization
CHECK (task_id <> '` + task + `'::uuid OR status <> 'success')`)
	defer pool.Exec(ctx, "ALTER TABLE task_runs DROP CONSTRAINT IF EXISTS fail_outline_finalization")
	if _, err := plan.SyncOutlineFromArtifacts(ctx, tenant, project, task, assets, log); err == nil {
		t.Fatal("expected final task status failure")
	}
	assertState := func(title, status, runnerStatus string, checkpoint bool, words int) string {
		t.Helper()
		var gotTitle, gotStatus, gotRunnerStatus, node string
		var gotCheckpoint bool
		var gotWords int
		err := pool.QueryRow(ctx, `
SELECT n.title, m.extra #>> '{outlineGenerationTask,status}', r.status, m.extra ? 'outlineRecovery',
       coalesce((m.outline_word_control_snapshot->>'sectionWords')::int, 0), n.node_id::text
FROM technical_plan_meta m JOIN technical_plan_outline_nodes n USING (tenant_id, project_id)
JOIN task_runs r USING (tenant_id, project_id)
WHERE m.tenant_id=$1 AND m.project_id=$2 AND r.task_id=$3`, tenant, project, task).Scan(
			&gotTitle, &gotStatus, &gotRunnerStatus, &gotCheckpoint, &gotWords, &node)
		if err != nil || gotTitle != title || gotStatus != status || gotRunnerStatus != runnerStatus || gotCheckpoint != checkpoint || gotWords != words {
			t.Fatalf("bad finalization state %q/%q/%q/%t/%d: %v", gotTitle, gotStatus, gotRunnerStatus, gotCheckpoint, gotWords, err)
		}
		return node
	}
	assertState("Old outline", "running", "interrupted", true, 0)
	state, err := plan.LoadState(ctx, tenant, project)
	if err != nil || state.DocumentFoundation.Revision != "" {
		t.Fatalf("failed outline should not record a new foundation reference: state=%+v err=%v", state, err)
	}
	if deferred, err := plan.DeferGeneratedOutline(ctx, tenant, project, task, "wrong-hash"); err != nil || deferred {
		t.Fatalf("wrong final artifact deferred=%t, err=%v", deferred, err)
	}
	if deferred, err := plan.DeferGeneratedOutline(ctx, tenant, project, task, "fixture"); err != nil || !deferred {
		t.Fatalf("valid final artifact deferred=%t, err=%v", deferred, err)
	}
	exec("UPDATE task_runs SET status='error' WHERE task_id=$1", task)
	restarts, err = plan.ListOutlineRestartTasks(ctx)
	if err != nil || len(restarts) != 1 || restarts[0].TaskID != task || restarts[0].Plan == nil {
		t.Fatalf("recording the failure lost its final checkpoint: %+v, %v", restarts, err)
	}
	if err := plan.PrepareOutlineRestart(ctx, restarts[0]); err != nil {
		t.Fatal(err)
	}
	exec("ALTER TABLE task_runs DROP CONSTRAINT fail_outline_finalization")
	for range 2 {
		n, err := plan.SyncOutlineFromArtifacts(ctx, tenant, project, task, assets, log)
		if err != nil || n != 1 {
			t.Fatalf("finalization replay wrote %d nodes: %v", n, err)
		}
	}
	first := assertState("New outline", "success", "success", false, 200)
	state, err = plan.LoadState(ctx, tenant, project)
	if err != nil || state.DocumentFoundation.Revision != "confirmed-basis" {
		t.Fatalf("completed outline should record its foundation reference: state=%+v err=%v", state, err)
	}
	var adjustmentEnabled bool
	if err := pool.QueryRow(ctx, "SELECT extra ? 'documentAdjustmentEnabled' FROM technical_plan_meta WHERE tenant_id=$1 AND project_id=$2", tenant, project).Scan(&adjustmentEnabled); err != nil || adjustmentEnabled {
		t.Fatalf("successful directory regeneration retained the AI adjustment lock: enabled=%t err=%v", adjustmentEnabled, err)
	}
	if err := plan.MarkOutlineFailed(ctx, tenant, project, task, "late callback"); err != nil {
		t.Fatal(err)
	}
	if got := assertState("New outline", "success", "success", false, 200); got != first {
		t.Fatalf("late callback changed node ID: %s != %s", got, first)
	}
}
