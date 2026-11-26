package service

import (
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/bidsection"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestTenderMarkdownKeepsOriginalNumbers(t *testing.T) {
	loaded := tenderMarkdownLines(TenderFile{ID: "pdf-1", FileName: "格式.pdf"},
		"共同说明\r\n另一个标段\r\n\r已选标段\n", []bool{true, false, true, true, true})
	if loaded.End != 6 || !loaded.Excluded[2] || !slices.Equal(loaded.Entries, []TenderMarkdownLine{
		{Position: 1, Text: "共同说明"}, {Position: 4, Text: "已选标段"},
	}) {
		t.Fatalf("original coordinates changed: %+v", loaded)
	}
	if prompt := loaded.ModelText(); !strings.Contains(prompt, "来源 ID pdf-1  文件 格式.pdf  行号范围 [1, 6)") ||
		!strings.Contains(prompt, "L000004 | 已选标段") || strings.Contains(prompt, "另一个标段") {
		t.Fatalf("unexpected scoped model material: %s", prompt)
	}
}

func TestListTenderMarkdownLinesUsesScopedOriginalAssets(t *testing.T) {
	dsn := os.Getenv("YIBIAO_TENDER_TEST_DATABASE_URL")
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
	var tenant, project, unrelated string
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug,name) VALUES ($1,'numbered tender sources') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	for _, id := range []*string{&project, &unrelated} {
		if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id,name) VALUES ($1,'numbered tender sources') RETURNING id", tenant).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	log := slog.Default()
	local, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, local, log)
	plan := NewTechnicalPlanService(pool, assets, log)
	scope := storage.Scope{TenantID: tenant, ProjectID: project}
	parts := []string{"共同 Word 前言\n一标段 Word", "共同 PDF 前言\n二标段标题\n\n一标段的响应格式", "其他二标段 PDF", "附件标题\n附件内容"}
	files := []TenderFile{
		{ID: "word-1", FileName: "采购书.docx", SourceDocxPath: "original.docx"},
		{ID: "pdf-1", FileName: "报价.pdf"},
		{ID: "pdf-2", FileName: "报价.pdf"},
		{ID: "pdf-3", FileName: "附件.pdf"},
	}
	for i := range files {
		files[i].MarkdownPath = files[i].ID + ".md"
		files[i].ContentHash = hashString(parts[i])
		if _, err := storeMarkdownAsset(ctx, assets, scope, "", files[i].MarkdownPath, parts[i]); err != nil {
			t.Fatal(err)
		}
	}
	state := &PlanState{TenderFiles: files,
		TenderFile:        &TenderFile{OriginalContentHash: hashString(strings.Join(parts, "\n\n"))},
		SelectedSectionID: "first",
		BidSections: []bidsection.Section{
			{ID: "first", IncludeRanges: []bidsection.LineRange{{StartLine: 2, EndLine: 2}, {StartLine: 7, EndLine: 7}}},
			{ID: "second", IncludeRanges: []bidsection.LineRange{{StartLine: 5, EndLine: 5}, {StartLine: 9, EndLine: 9}}},
		}}
	sources, err := plan.ListTenderMarkdownLines(ctx, tenant, project, state)
	if err != nil || len(sources) != 2 {
		t.Fatalf("mixed source lookup returned %+v, %v", sources, err)
	}
	first, appendix := sources[0], sources[1]
	if first.SourceID != "pdf-1" || first.End != 5 || !first.Excluded[2] || len(first.Entries) != 2 ||
		first.Entries[1] != (TenderMarkdownLine{Position: 4, Text: "一标段的响应格式"}) ||
		appendix.SourceID != "pdf-3" || appendix.Entries[0].Position != 1 {
		t.Fatalf("selected lot changed original coordinates: %+v", sources)
	}
	if _, err := plan.ListTenderMarkdownLines(ctx, tenant, unrelated, state); !errors.Is(err, ErrTenderNotFound) {
		t.Fatalf("could read tender assets from another project: %v", err)
	}
	state.TenderFile.OriginalContentHash = "stale"
	if _, err := plan.ListTenderMarkdownLines(ctx, tenant, project, state); !errors.Is(err, ErrTenderSourceChanged) {
		t.Fatalf("selected lot accepted stale source documents: %v", err)
	}
	state.SelectedSectionID = ""
	unfiltered, err := plan.ListTenderMarkdownLines(ctx, tenant, project, state)
	if err != nil || len(unfiltered) != 3 || unfiltered[0].Entries[1].Position != 2 || len(unfiltered[0].Excluded) != 0 {
		t.Fatalf("unselected tender lost original sources: %+v %v", unfiltered, err)
	}
}
