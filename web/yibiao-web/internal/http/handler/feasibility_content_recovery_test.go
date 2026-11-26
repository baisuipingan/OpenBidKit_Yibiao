package handler

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
)

func TestFeasibilityContentRecoveryPreservesCheckpoint(t *testing.T) {
	dsn := os.Getenv("YIBIAO_FEASIBILITY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set YIBIAO_FEASIBILITY_TEST_DATABASE_URL to a disposable PostgreSQL database")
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
	var tenant uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants(slug,name) VALUES($1,'Recovery fixture') RETURNING id`, uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), `DELETE FROM tenants WHERE id=$1`, tenant)

	const outline = `{"outline":[{"id":"a","content":"合成并已审校的正文"}]}`
	wantStats := &feasibilityContentStats{
		Phase: "human-writing", ReviewNodeIDs: []string{"a", "b"}, ReviewedNodeIDs: []string{"a"},
		DraftHashes: map[string]string{"a": "draft-a", "b": "draft-b"},
	}
	statuses := []string{"running", "pausing", "paused", "success"}
	reports := make([]uuid.UUID, 0, len(statuses))
	for _, status := range statuses {
		var project, report uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO projects(tenant_id,name) VALUES($1,$2) RETURNING id`, tenant, status).Scan(&project); err != nil {
			t.Fatal(err)
		}
		tasks := map[string]feasibilityTask{
			"contentTask":  {ID: status, Type: "feasibility-content", Status: status, Progress: 84, Logs: []string{"已审校：合成第一章"}, Stats: wantStats},
			"analysisTask": {ID: "analysis", Status: "success"},
		}
		raw, err := json.Marshal(tasks)
		if err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `INSERT INTO feasibility_reports(tenant_id,project_id,outline_data,tasks) VALUES($1,$2,$3::jsonb,$4::jsonb) RETURNING id`, tenant, project, outline, raw).Scan(&report); err != nil {
			t.Fatal(err)
		}
		reports = append(reports, report)
	}

	h := NewFeasibility(pool, nil, nil, nil, nil)
	for range 2 {
		if err := h.RecoverContentOnStartup(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for i, report := range reports {
		var saved []byte
		var outlineMatches bool
		if err := pool.QueryRow(ctx, `SELECT tasks, outline_data = $2::jsonb FROM feasibility_reports WHERE id=$1`, report, outline).Scan(&saved, &outlineMatches); err != nil {
			t.Fatal(err)
		}
		if !outlineMatches {
			t.Fatal("saved chapter changed")
		}
		var tasks map[string]feasibilityTask
		if err := json.Unmarshal(saved, &tasks); err != nil {
			t.Fatal(err)
		}
		originalStatus := statuses[i]
		wantStatus, wantLogs := originalStatus, []string{"已审校：合成第一章"}
		if originalStatus == "running" || originalStatus == "pausing" {
			wantStatus = "paused"
			wantLogs = append(wantLogs, "上次正文生成因服务重启而暂停，可点击继续恢复。")
		}
		task := tasks["contentTask"]
		if task.Status != wantStatus || task.ID != originalStatus || task.Progress != 84 ||
			!reflect.DeepEqual(task.Stats, wantStats) || !slices.Equal(task.Logs, wantLogs) || tasks["analysisTask"].Status != "success" {
			t.Fatalf("incorrect recovered task from %s: %s", originalStatus, saved)
		}
	}
}
