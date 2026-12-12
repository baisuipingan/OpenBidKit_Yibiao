package service

import (
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"log/slog"
	"milobid-web/internal/config"
	"milobid-web/internal/db"
	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/storage"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewRevisionRequiresEvidence(t *testing.T) {
	it := deliveryIssue{Evidence: []issueEvidence{{Section: "a", Quote: "总工期：90天"}, {Section: "b", Quote: "总工期：99天"}}}
	before := map[string]string{"a": "总工期：90天", "b": "总工期：99天"}
	for _, tc := range []struct {
		after map[string]string
		want  string
	}{{before, "failed"}, {map[string]string{"a": "总工期：90天", "b": "本项目按期完成"}, "pending"}, {map[string]string{"a": "总工期：90天", "b": "总工期：90天", "c": "总工期：88天"}, "failed"}, {map[string]string{"a": "总工期：90天", "b": "总工期：90天"}, "verified"}} {
		if got, why := reviewRevision(it, before, tc.after); got != tc.want {
			t.Fatal(got, why, tc.want)
		}
	}
}
func TestCurrentAuditBatchRetry(t *testing.T) {
	st := &PlanState{Outline: []OutlineNode{{NodeID: "a", Content: "总工期：90天\n承诺工期：90天"}, {NodeID: "b", Content: "总工期：99天\n承诺工期：99天"}}}
	detected, count := currentAudit(st)
	if count != 2 || len(detected) != 2 {
		t.Fatal(count, detected)
	}
	next := append([]OutlineNode(nil), st.Outline...)
	next[1].Content = "总工期：90天\n承诺工期：99天"
	task := map[string]any{"task_id": "1", "consistencyFix": map[string]any{"issueKeys": []string{detected[0].Key, detected[1].Key}}}
	st.ResolvedConsistencyIssues = reviewFix(st, next, task)
	st.Outline = next
	if _, count = currentAudit(st); count != 1 {
		t.Fatal(count, st.ResolvedConsistencyIssues)
	}
	var failed string
	for key, v := range st.ResolvedConsistencyIssues {
		if v.(map[string]any)["verification"] == "failed" {
			failed = key
		}
	}
	task["task_id"] = "2"
	task["consistencyFix"] = map[string]any{"issueKeys": []string{failed}}
	next = append([]OutlineNode(nil), st.Outline...)
	next[1].Content = next[0].Content
	st.ResolvedConsistencyIssues = reviewFix(st, next, task)
	st.Outline = next
	if all, n := currentAudit(st); n != 0 || len(all) != 2 {
		t.Fatal(n, all, st.ResolvedConsistencyIssues)
	}
}

func TestAuditReopensChangedEvidence(t *testing.T) {
	var empty map[string]any
	for _, raw := range []any{nil, empty, map[string]any{"taskId": "legacy"}, map[string]any{"verification": "pending"}, map[string]any{"verification": "failed"}} {
		if ClosedConsistencyRecord(raw) {
			t.Fatal("unverified record was treated as resolved", raw)
		}
	}
	st := &PlanState{Outline: []OutlineNode{{NodeID: "a", Content: "总工期：90天"}, {NodeID: "b", Content: "总工期：99天"}}}
	found, _ := currentAudit(st)
	item := found[0]
	st.ResolvedConsistencyIssues = map[string]any{item.Key: map[string]any{"issue": item, "verification": "manual", "basis": issueBasis(item, st.Outline)}}
	invalidateChangedIssues(st)
	if _, n := currentAudit(st); n != 0 {
		t.Fatal("unchanged record not retained")
	}
	st.Outline[1].Content += "。变更说明"
	invalidateChangedIssues(st)
	if _, n := currentAudit(st); n != 1 {
		t.Fatal("stale evidence accepted")
	}
}

// Exercise both production commit paths, substituting only the model's proposed text.
func TestConsistencyRepairCommitAndRetry(t *testing.T) {
	dsn := os.Getenv("MILOBID_CONTENT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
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
	tid, pid := uuid.NewString(), uuid.NewString()
	run := func(sql string, args ...any) {
		t.Helper()
		if _, e := pool.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	run(`INSERT INTO tenants(id,slug,name) VALUES($1,$2,'质检')`, tid, tid)
	run(`INSERT INTO projects(id,tenant_id,name) VALUES($1,$2,'测试方案')`, pid, tid)
	fs, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := NewTechnicalPlanService(pool, artifact.NewService(pool, fs, slog.Default()), slog.Default())
	file := filepath.Join(t.TempDir(), "test.md")
	if err = os.WriteFile(file, []byte("# 测试招标信息"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ImportTender(ctx, tid, pid, "", []string{file}); err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for i, text := range []string{"总工期：90天", "总工期：99天", "承诺工期：90天", "承诺工期：99天"} {
		id := uuid.NewString()
		ids = append(ids, id)
		run(`INSERT INTO technical_plan_outline_nodes (node_id,project_id,tenant_id,sort_order,level,title,content_mode,content) VALUES ($1,$2,$3,$4,1,'进度计划','ai-generate',$5)`, id, pid, tid, i, openxml.RestrictedBodyPrefix+"<p>"+text+"</p>")
	}
	read := func() *PlanState {
		t.Helper()
		st, e := svc.LoadState(ctx, tid, pid)
		if e != nil {
			t.Fatal(e)
		}
		return st
	}
	run(`UPDATE technical_plan_meta SET extra=extra||'{"bidDocumentAdjustmentTask":{"task_id":"batch","status":"running"}}'::jsonb WHERE project_id=$1`, pid)
	st := read()
	items, n := currentAudit(st)
	if n != 2 {
		t.Fatal(items, n)
	}
	next := append([]OutlineNode(nil), st.Outline...)
	next[1].Content = next[0].Content
	result := map[string]any{"task_id": "batch", "status": "success", "consistencyFix": map[string]any{"issueKeys": []string{items[0].Key, items[1].Key}, "batch": true}}
	if err = svc.CommitDocumentAdjustment(ctx, tid, pid, "", "batch", DocumentAdjustmentSourceHash(st), &DocumentAdjustmentCandidate{Outline: next, Sections: map[string]any{}, ChangedIDs: []string{ids[1]}}, result); err != nil {
		t.Fatal(err)
	}
	st = read()
	if _, n = currentAudit(st); n != 1 {
		t.Fatal(n, st.ResolvedConsistencyIssues)
	}
	key := ""
	for id, v := range st.ResolvedConsistencyIssues {
		if v.(map[string]any)["verification"] == "failed" {
			key = id
		}
	}
	if key == "" {
		t.Fatal("missing failed item")
	}
	before, err := svc.SectionAdjustmentInput(ctx, tid, pid, ids[3], st)
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.SaveSectionAdjustmentTask(ctx, tid, pid, "", map[string]any{"task_id": "retry", "status": "running"}); err != nil {
		t.Fatal(err)
	}
	candidate := &SectionAdjustmentCandidate{body: content.NormalizedSectionBody{Content: next[2].Content, Text: "承诺工期：90天", Words: 7}}
	if err = svc.ApplySectionAdjustment(ctx, tid, pid, "", "retry", before, candidate, map[string]any{"task_id": "retry", "status": "success", "consistencyFix": map[string]any{"issueKeys": []string{key}}}); err != nil {
		t.Fatal(err)
	}
	st = read()
	if all, n := currentAudit(st); n != 0 || len(all) != 2 {
		t.Fatal(n, all, st.ResolvedConsistencyIssues)
	}
}
