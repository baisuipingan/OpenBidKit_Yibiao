package document

import (
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"milobid-web/internal/config"
	"milobid-web/internal/db"
	"milobid-web/internal/service"
)

func TestDeliveryFieldPersistenceAndIsolation(t *testing.T) {
	dsn := os.Getenv("MILOBID_TENDER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable test database")
	}
	ctx := t.Context()
	if e := db.Migrate(ctx, config.DBConfig{URL: dsn}); e != nil {
		t.Fatal(e)
	}
	pool, e := pgxpool.New(ctx, dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	tenant, pid, other, node := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := pool.Exec(ctx, q, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec(`INSERT INTO tenants(id,slug,name) VALUES($1,$2,'验收')`, tenant, tenant)
	exec(`INSERT INTO projects(id,tenant_id,name) VALUES($1,$2,'样例道路'),($3,$2,'其他标段')`, pid, tenant, other)
	plan := service.NewTechnicalPlanService(pool, nil, slog.Default())
	docs := NewService(pool, plan, slog.Default())
	first, e := docs.Create(ctx, tenant, pid, "", CreateRequest{DocType: DocTypeTechnicalPlan, Name: "一"})
	if e != nil {
		t.Fatal(e)
	}
	did := first.Document.ID
	exec(`INSERT INTO technical_plan_outline_nodes(node_id,project_id,tenant_id,document_id,sort_order,level,title,content_mode,content) VALUES ($1,$2,$3,$4,1,1,'工程概述','ai-generate',$5)`, node, pid, tenant, did, "项目名称：待填写\n计划开工日期：待确认\n总工期：90天\n总工期：99天")
	read := func() service.DeliveryCheck {
		t.Helper()
		ch, e := plan.ReviewDelivery(ctx, tenant, pid, did, service.DeliveryConfirmation{})
		if e != nil {
			t.Fatal(e)
		}
		return ch
	}
	ch := read()
	if len(ch.Fields) != 2 || ch.OpenIssues != 1 {
		t.Fatalf("%+v", ch)
	}
	req := service.FieldRequest{Document: did, Field: ch.Fields[0].ID}
	_, choices, e := plan.DeliveryField(ctx, tenant, pid, req)
	if e != nil || len(choices) != 1 || choices[0].Value != "样例道路" {
		t.Fatal(e, choices)
	}
	req.Value = choices[0].Value
	req.Confirm = true
	if _, _, e = plan.DeliveryField(ctx, tenant, other, req); e == nil {
		t.Fatal("cross project")
	}
	if _, _, e = plan.DeliveryField(ctx, uuid.NewString(), pid, req); e == nil {
		t.Fatal("cross tenant")
	}
	req.Lot = "wrong"
	if _, _, e = plan.DeliveryField(ctx, tenant, pid, req); e == nil {
		t.Fatal("cross lot")
	}
	req.Lot = ""
	if _, _, e = plan.DeliveryField(ctx, tenant, pid, req); e != nil {
		t.Fatal(e)
	}
	if _, _, e = plan.DeliveryField(ctx, tenant, pid, req); e == nil {
		t.Fatal("stale write")
	}
	if len(read().Fields) != 1 {
		t.Fatal("field count")
	}
	if e = plan.ConfirmConsistency(ctx, tenant, pid, did, ch.Detected[0].Key); e != nil {
		t.Fatal(e)
	}
	if read().OpenIssues != 0 {
		t.Fatal("manual confirmation not applied")
	}
	if _, e = docs.Create(ctx, tenant, pid, "", CreateRequest{DocType: DocTypeTechnicalPlan, Name: "二"}); e != nil {
		t.Fatal(e)
	}
	if _, e = plan.ReviewDelivery(ctx, tenant, pid, did, service.DeliveryConfirmation{}); e == nil {
		t.Fatal("cross document")
	}
	active, e := docs.Activate(ctx, tenant, pid, did)
	if e != nil {
		t.Fatal(e)
	}
	if len(active.State.Outline) != 1 || !strings.Contains(active.State.Outline[0].Content, "项目名称：样例道路") || read().OpenIssues != 0 {
		t.Fatal(active.State.Outline, read())
	}
}
