package document

import (
	"log/slog"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"milobid-web/internal/config"
	"milobid-web/internal/db"
	"milobid-web/internal/service"
)

func TestDocumentSwitchPreservesEachSchemeAndProjectFoundation(t *testing.T) {
	dsn := os.Getenv("MILOBID_TENDER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set MILOBID_TENDER_TEST_DATABASE_URL to a disposable PostgreSQL database")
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
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO tenants (id, slug, name) VALUES ($1, $2, '方案口径测试')", tenant, tenant)
	exec("INSERT INTO projects (id, tenant_id, name) VALUES ($1, $2, '方案口径测试')", project, tenant)
	plan := service.NewTechnicalPlanService(pool, nil, slog.Default())
	docs := NewService(pool, plan, slog.Default())
	list, err := docs.List(ctx, tenant, project, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 || list.ActiveDocumentID != "" {
		t.Fatalf("listing an empty project created a document: %+v", list)
	}
	first, err := docs.Create(ctx, tenant, project, "", CreateRequest{DocType: DocTypeTechnicalPlan, Name: "方案一"})
	if err != nil {
		t.Fatal(err)
	}
	exec(`
UPDATE technical_plan_meta
SET extra = extra || '{
  "projectFoundation": {"": {"facts": "工期上限 180 天"}},
  "documentFoundation": {"revision":"first-revision","sectionId":"","sectionTitle":""},
  "globalFacts": [{"id":"duration","title":"承诺工期","content":"170 天"}]
}' WHERE tenant_id = $1 AND project_id = $2`, tenant, project)

	if first.State.OutlineMode != "standalone-technical" {
		t.Fatal(first.State.OutlineMode)
	}
	if _, err := plan.SaveGenerationConfigPatch(ctx, tenant, project, map[string]any{"bidFormatMode": "blind", "targetPages": 100, "exportTemplateId": "first-template"}); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.SaveGenerationConfigPatch(ctx, tenant, project, map[string]any{"documentId": first.Document.ID, "schemeReview": map[string]any{"duration": 170, "focus": "基础工程"}}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE bid_documents SET extra='{"deliveryCheck":{"assetId":"original"}}' WHERE id=$1`, first.Document.ID)
	exec(`INSERT INTO project_engineering_charts(tenant_id,project_id,document_id,chart_type,title) VALUES($1,$2,$3,'schedule_gantt','进度图')`, tenant, project, first.Document.ID)
	second, err := docs.Create(ctx, tenant, project, "", CreateRequest{DocType: DocTypeTechnicalPlan, Name: "方案二"})
	if err != nil {
		t.Fatal(err)
	}
	state := second.State
	if state.SchemeReview.Duration != 0 || state.TargetPages != 0 || state.ExportTemplateID != "" || state.BidFormatMode != "open" || state.OutlineWordControlOptions["minimumWords"] != int32(0) {
		t.Fatalf("leaked document settings: %+v", state)
	}
	if state == nil || state.ProjectFoundation.Facts != "工期上限 180 天" ||
		len(state.GlobalFacts) != 0 || state.DocumentFoundation.Revision != "" {
		t.Fatalf("new document should inherit project facts only: %+v", state)
	}
	exec(`
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{globalFacts}', '[{"id":"duration","title":"承诺工期","content":"175 天"}]')
WHERE tenant_id = $1 AND project_id = $2`, tenant, project)

	for _, doc := range []struct {
		id, duration, revision string
	}{
		{first.Document.ID, "170 天", "first-revision"},
		{second.Document.ID, "175 天", ""},
	} {
		active, err := docs.Activate(ctx, tenant, project, doc.id)
		if err != nil {
			t.Fatal(err)
		}
		state := active.State
		if doc.id == first.Document.ID && (state.SchemeReview.Duration != 170 || state.TargetPages != 100 || state.ExportTemplateID != "first-template" || state.BidFormatMode != "blind" || state.OutlineWordControlOptions["minimumWords"] != int32(59000)) {
			t.Fatalf("settings lost: %+v", state)
		}
		if state.ProjectFoundation.Facts != "工期上限 180 天" || state.DocumentFoundation.Revision != doc.revision ||
			len(state.GlobalFacts) != 1 || state.GlobalFacts[0].(map[string]any)["content"] != doc.duration {
			t.Fatalf("switching document %s changed its scheme or project facts: %+v", doc.id, state)
		}
	}

	copyBody := true
	clone, err := docs.Create(ctx, tenant, project, "", CreateRequest{DocType: DocTypeTechnicalPlan, Mode: "clone", SourceDocID: first.Document.ID, CopyContent: &copyBody})
	if err != nil {
		t.Fatal(err)
	}
	var retained, clean, distinct bool
	if err := pool.QueryRow(ctx, `SELECT
        (SELECT extra->'deliveryCheck'->>'assetId'='original' FROM bid_documents WHERE id=$1),
        (SELECT NOT (extra ? 'deliveryCheck') FROM bid_documents WHERE id=$2),
        (SELECT COUNT(DISTINCT document_id)=2 FROM project_engineering_charts WHERE document_id IN ($1,$2))`, first.Document.ID, clone.Document.ID).Scan(&retained, &clean, &distinct); err != nil || !retained || !clean || !distinct {
		t.Fatalf("switch/clone: %v %v %v %v", err, retained, clean, distinct)
	}
}
