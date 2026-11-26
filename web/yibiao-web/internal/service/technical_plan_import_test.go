package service

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestTenderSourcePersistence(t *testing.T) {
	databaseURL := os.Getenv("YIBIAO_TENDER_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set YIBIAO_TENDER_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	ctx := t.Context()
	if err := db.Migrate(ctx, config.DBConfig{URL: databaseURL}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	backend, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, backend, slog.Default())
	svc := NewTechnicalPlanService(pool, assets, slog.Default())
	var tenantID, projectID string
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug, name) VALUES ($1, 'tender tests') RETURNING id",
		"tender-contract-"+uuid.NewString()).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id, name) VALUES ($1, 'tender tests') RETURNING id",
		tenantID).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	load := func() *PlanState {
		t.Helper()
		state, err := svc.LoadState(ctx, tenantID, projectID)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	expectMarkdown := func(sourceID, wantOriginal, wantActive, wantSource string) {
		t.Helper()
		original, err := svc.ReadTenderOriginalMarkdown(ctx, tenantID, projectID)
		if err != nil || original != wantOriginal {
			t.Fatalf("original Markdown = %q, %v", original, err)
		}
		active, err := svc.ReadTenderMarkdown(ctx, tenantID, projectID)
		if err != nil || active != wantActive {
			t.Fatalf("active Markdown = %q, %v", active, err)
		}
		source, err := svc.ReadTenderSourceMarkdown(ctx, tenantID, projectID, sourceID)
		if err != nil || source != wantSource {
			t.Fatalf("source Markdown = %q, %v", source, err)
		}
	}
	seedDownstream := func() {
		t.Helper()
		var nodeID string
		if err := pool.QueryRow(ctx, `
INSERT INTO technical_plan_outline_nodes (node_id, project_id, tenant_id, sort_order, level, title, content)
VALUES (gen_random_uuid(), $1, $2, 0, 1, '旧目录', '旧正文') RETURNING node_id
`, projectID, tenantID).Scan(&nodeID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
INSERT INTO technical_plan_content_sections (node_id, project_id, tenant_id) VALUES ($3, $1, $2)
`, projectID, tenantID, nodeID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
INSERT INTO technical_plan_tasks (project_id, tenant_id, type, task_id, status)
VALUES ($1, $2, 'outline-generation', gen_random_uuid(), 'success')
`, projectID, tenantID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
UPDATE technical_plan_meta
SET step = 'content-generation', outline_project_name = '旧项目',
    extra = extra || '{"projectOverview":"旧项目概况","bidAnalysisTask":{"status":"success"},"businessFillReview":{"value":"旧表格"}}'
WHERE project_id = $1 AND tenant_id = $2
`, projectID, tenantID); err != nil {
			t.Fatal(err)
		}
	}
	expectCleared := func(state *PlanState, step string) {
		t.Helper()
		var tasks, sections int
		if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM technical_plan_tasks WHERE project_id = $1 AND tenant_id = $2),
       (SELECT count(*) FROM technical_plan_content_sections WHERE project_id = $1 AND tenant_id = $2)
`, projectID, tenantID).Scan(&tasks, &sections); err != nil {
			t.Fatal(err)
		}
		if state.Step != step || len(state.Outline) != 0 || state.OutlineProjectName != "" ||
			state.ProjectOverview != "" || state.BidAnalysisTask != nil || tasks != 0 || sections != 0 {
			t.Fatalf("stale downstream state after reset to %s, got step %s, %d tasks, %d sections", step, state.Step, tasks, sections)
		}
	}

	// Older Web projects stored only a merged asset and the last file's name.
	const legacy = "  招标正文\n\n历史附件\n"
	scope := storage.Scope{TenantID: tenantID, ProjectID: projectID}
	if _, err := storeMarkdownAsset(ctx, assets, scope, "", legacyTenderAssetName, legacy); err != nil {
		t.Fatal(err)
	}
	load()
	if _, err := pool.Exec(ctx, "UPDATE technical_plan_meta SET tender_files = $3, tender_markdown_hash = $4, tender_markdown_chars = $5, tender_imported_at = now() WHERE project_id = $1 AND tenant_id = $2",
		projectID, tenantID, []byte("[{\"fileName\":\"历史附件.md\",\"chars\":4}]"), hashString(legacy), utf8.RuneCountInString(legacy)); err != nil {
		t.Fatal(err)
	}
	state := load()
	if state.TenderFile == nil || len(state.TenderFiles) != 1 || state.TenderFiles[0].ID == "" {
		t.Fatalf("legacy source metadata = %+v", state.TenderFiles)
	}
	legacyID := state.TenderFiles[0].ID
	expectMarkdown(legacyID, legacy, legacy, legacy)
	seedDownstream()
	if _, err := svc.SaveGenerationConfigPatch(ctx, tenantID, projectID, map[string]any{"bidSectionMode": "multiple"}); err != nil {
		t.Fatal(err)
	}

	const extra = "# 新标段\n补充要求"
	path := filepath.Join(t.TempDir(), "补充材料.md")
	if err := os.WriteFile(path, []byte(extra+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	merged := legacy + "\n\n" + extra
	imported, err := svc.ImportTender(ctx, tenantID, projectID, "", []string{path, path})
	if err != nil || !imported.Success || imported.Markdown != merged {
		t.Fatalf("append result = %+v, %v", imported, err)
	}
	state = load()
	expectCleared(state, "document-analysis")
	if state.BidSectionMode != "single" {
		t.Fatalf("generation configuration after import = %s", state.BidSectionMode)
	}
	if len(state.TenderFiles) != 2 || state.TenderFiles[0].ID != legacyID || state.TenderFiles[1].ID == "" {
		t.Fatalf("new source metadata = %+v", state.TenderFiles)
	}
	extraID := state.TenderFiles[1].ID
	expectMarkdown(legacyID, merged, merged, legacy)
	expectMarkdown(extraID, merged, merged, extra)

	seedDownstream()
	if _, err := svc.SaveGenerationConfigPatch(ctx, tenantID, projectID, map[string]any{"bidSectionMode": "multiple"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
UPDATE technical_plan_meta
SET bid_section_extraction_status = 'success', bid_sections = '[{"id":"section-2","title":"新标段"}]'
WHERE project_id = $1 AND tenant_id = $2
`, projectID, tenantID); err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveTenderWorkingMarkdown(ctx, tenantID, projectID, "", hashString(legacy), "stale", "旧标段", "过期资料"); !errors.Is(err, ErrTenderSourceChanged) {
		t.Fatalf("stale selection returned %v", err)
	}
	if err := svc.SaveTenderWorkingMarkdown(ctx, tenantID, projectID, "", hashString(merged), "section-2", "新标段", extra); err != nil {
		t.Fatal(err)
	}
	expectMarkdown(extraID, merged, extra, extra)
	state = load()
	expectCleared(state, "bid-analysis")
	if state.TenderFile.SelectedSectionID != "section-2" || state.TenderFile.OriginalContentHash != hashString(merged) || state.TenderFile.ContentHash != hashString(extra) {
		t.Fatalf("selected metadata = %+v", state.TenderFile)
	}
	meta, _, err := svc.readTenderMeta(ctx, tenantID, projectID)
	if err != nil {
		t.Fatal(err)
	}
	if state.BidSectionMode != "multiple" || meta.BidSectionExtractionStatus != "success" {
		t.Fatalf("selecting a section changed mode %q or status %q", state.BidSectionMode, meta.BidSectionExtractionStatus)
	}
	seedDownstream()
	if err := svc.SaveTenderWorkingMarkdown(ctx, tenantID, projectID, "", hashString(merged), "section-2", "新标段", extra); err != nil {
		t.Fatal(err)
	}
	if state := load(); state.Step != "content-generation" || len(state.Outline) != 1 || state.ProjectOverview != "旧项目概况" {
		t.Fatal("reselecting the same section cleared downstream state")
	}
	duplicate, err := svc.ImportTender(ctx, tenantID, projectID, "", []string{path})
	if err != nil || duplicate.Success || duplicate.Message != "已跳过 1 份重复文件" {
		t.Fatalf("duplicate result = %+v, %v", duplicate, err)
	}
	expectMarkdown(extraID, merged, extra, extra)

	removed, err := svc.RemoveTender(ctx, tenantID, projectID, "", legacyID)
	if err != nil || !removed.Success || removed.Markdown != extra {
		t.Fatalf("remove result = %+v, %v", removed, err)
	}
	if _, err := svc.ReadTenderSourceMarkdown(ctx, tenantID, projectID, legacyID); !errors.Is(err, ErrTenderSourceNotFound) {
		t.Fatalf("removed source returned %v", err)
	}
	state = load()
	expectCleared(state, "document-analysis")
	if len(state.TenderFiles) != 1 || state.TenderFiles[0].ID != extraID || state.TenderFile.SelectedSectionID != "" {
		t.Fatalf("remaining sources = %+v, active source = %+v", state.TenderFiles, state.TenderFile)
	}
	expectMarkdown(extraID, extra, extra, extra)

	removed, err = svc.RemoveTender(ctx, tenantID, projectID, "", extraID)
	if err != nil || !removed.Success || removed.Markdown != "" {
		t.Fatalf("last removal result = %+v, %v", removed, err)
	}
	state = load()
	if state.TenderFile != nil || len(state.TenderFiles) != 0 {
		t.Fatalf("expected no active sources, got %+v and %+v", state.TenderFile, state.TenderFiles)
	}
	if _, err := svc.ReadTenderMarkdown(ctx, tenantID, projectID); !errors.Is(err, ErrTenderNotFound) {
		t.Fatalf("active Markdown after removal returned %v", err)
	}
	if _, err := svc.ReadTenderOriginalMarkdown(ctx, tenantID, projectID); !errors.Is(err, ErrTenderNotFound) {
		t.Fatalf("original Markdown after removal returned %v", err)
	}
}
