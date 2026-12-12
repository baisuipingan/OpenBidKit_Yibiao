package service

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"milobid-web/internal/config"
	"milobid-web/internal/db"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/storage"
)

func TestTenderSourcePersistence(t *testing.T) {
	databaseURL := os.Getenv("MILOBID_TENDER_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set MILOBID_TENDER_TEST_DATABASE_URL to a disposable PostgreSQL database")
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
	expectDraftPreserved := func(state *PlanState) {
		t.Helper()
		var tasks, sections int
		if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM technical_plan_tasks WHERE project_id = $1 AND tenant_id = $2),
       (SELECT count(*) FROM technical_plan_content_sections WHERE project_id = $1 AND tenant_id = $2)
`, projectID, tenantID).Scan(&tasks, &sections); err != nil {
			t.Fatal(err)
		}
		if state.Step != "content-generation" || len(state.Outline) != 1 || state.Outline[0].Content != "旧正文" ||
			state.OutlineProjectName != "旧项目" || tasks != 1 || sections != 1 {
			t.Fatalf("saved draft lost after tender update: step=%s, outline=%+v, tasks=%d, sections=%d", state.Step, state.Outline, tasks, sections)
		}
		if state.ProjectOverview != "" || state.BidAnalysisTask != nil || state.ProjectFoundation.Ready() {
			t.Fatal("tender analysis and confirmation still appear current")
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
	results := make(map[string]any, len(foundationAnalysis))
	for _, id := range foundationAnalysis {
		results[id] = map[string]any{"status": "success", "content": "已核对"}
	}
	analysis, err := json.Marshal(results)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE technical_plan_meta SET extra = jsonb_set(extra, '{bidAnalysisTasks}', $3::jsonb) WHERE project_id = $1 AND tenant_id = $2",
		projectID, tenantID, analysis); err != nil {
		t.Fatal(err)
	}
	unconfirmed := load().ProjectFoundation
	if unconfirmed.Ready() || !unconfirmed.AnalysisReady || unconfirmed.AnalysisConfirmed {
		t.Fatalf("unexpected analysis readiness: %+v", unconfirmed)
	}
	if err := svc.SaveProjectFoundation(ctx, tenantID, projectID, unconfirmed.Revision, "工期上限 180 天", true); err == nil {
		t.Fatal("engineering facts were accepted before the analysis was reviewed")
	}
	if err := svc.ConfirmProjectAnalysis(ctx, tenantID, projectID, unconfirmed.AnalysisRevision); err != nil {
		t.Fatal(err)
	}
	reviewed := load().ProjectFoundation
	if !reviewed.AnalysisConfirmed || reviewed.Ready() {
		t.Fatalf("analysis review should unlock facts without confirming the whole foundation: %+v", reviewed)
	}
	if err := svc.SaveProjectFoundation(ctx, tenantID, projectID, unconfirmed.Revision, "工期上限 180 天", true); err != nil {
		t.Fatal(err)
	}
	confirmed := load().ProjectFoundation
	if !confirmed.Ready() || confirmed.Facts != "工期上限 180 天" {
		t.Fatalf("engineering facts were not confirmed: %+v", confirmed)
	}
	rules := &CompilationRules{Format: "blind", Monochrome: true, PageLimit: 80, Duration: 150, DurationLimit: true, Risks: []BidRisk{{Scope: "技术标", Text: "不得出现单位名称", Effect: "技术分归零"}}}
	if err := svc.ConfirmCompilation(ctx, tenantID, projectID, confirmed.Revision, confirmed.Facts, rules); err != nil {
		t.Fatal(err)
	}
	st := load()
	if !st.ProjectFoundation.Ready() || st.ProjectFoundation.Revision == confirmed.Revision || st.BidFormatMode != "blind" || st.TargetPages != 80 || !st.Monochrome() || st.CheckDuration(151) == nil || st.CheckDuration(148) != nil {
		t.Fatalf("effective compilation: %+v", st.ProjectFoundation)
	}
	if err := svc.ConfirmCompilation(ctx, tenantID, projectID, confirmed.Revision, "覆盖", rules); err == nil {
		t.Fatal("stale confirmation accepted")
	}
	confirmed = st.ProjectFoundation
	// The previous release only saved the combined confirmation.
	if _, err := pool.Exec(ctx, "UPDATE technical_plan_meta SET extra = extra #- ARRAY['projectFoundation', '', 'analysisConfirmedRevision'] WHERE project_id = $1 AND tenant_id = $2",
		projectID, tenantID); err != nil {
		t.Fatal(err)
	}
	if previous := load().ProjectFoundation; !previous.Ready() || !previous.AnalysisConfirmed {
		t.Fatalf("previously confirmed projects should resume without repeating the review: %+v", previous)
	}
	if err := svc.SaveProjectFoundation(ctx, tenantID, projectID, unconfirmed.Revision, "旧版本覆盖", true); err == nil {
		t.Fatal("stale revision unexpectedly overwrote confirmed facts")
	}

	const extra = "# 新标段\n补充要求"
	path := filepath.Join(t.TempDir(), "补遗材料.md")
	if err := os.WriteFile(path, []byte(extra+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	merged := legacy + "\n\n" + extra
	imported, err := svc.ImportTender(ctx, tenantID, projectID, "", []string{path, path})
	if err != nil || !imported.Success || imported.Markdown != merged {
		t.Fatalf("append result = %+v, %v", imported, err)
	}
	state = load()
	expectDraftPreserved(state)
	if state.ProjectFoundation.Facts != confirmed.Facts || state.ProjectFoundation.ConfirmedRevision != confirmed.Revision ||
		state.ProjectFoundation.Revision == confirmed.Revision || state.ProjectFoundation.AnalysisConfirmed ||
		!state.ProjectFoundation.ReviewRequired || !state.ProjectFoundation.MaterialsUpdatedForDrafts {
		t.Fatalf("addendum should preserve the facts for review and invalidate confirmation: %+v", state.ProjectFoundation)
	}
	if state.BidSectionMode != "single" {
		t.Fatalf("generation configuration after import = %s", state.BidSectionMode)
	}
	if len(state.TenderFiles) != 2 || state.TenderFiles[0].ID != legacyID || state.TenderFiles[1].ID == "" {
		t.Fatalf("new source metadata = %+v", state.TenderFiles)
	}
	extraID := state.TenderFiles[1].ID
	expectMarkdown(legacyID, merged, merged, legacy)
	expectMarkdown(extraID, merged, merged, extra)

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
	expectDraftPreserved(state)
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
	if _, err := pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = extra || '{"projectOverview":"旧项目概况"}'
WHERE project_id = $1 AND tenant_id = $2
`, projectID, tenantID); err != nil {
		t.Fatal(err)
	}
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
	expectDraftPreserved(state)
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
