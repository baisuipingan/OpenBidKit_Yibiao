package knowledge

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/store"
)

func TestBidReferencesUseOnlySelectedReadyDocuments(t *testing.T) {
	dsn := os.Getenv("YIBIAO_KNOWLEDGE_TEST_DATABASE_URL")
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
	var tenant, project, other, folder uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES($1,'知识引用验收') RETURNING id`, uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), `DELETE FROM tenants WHERE id=$1`, tenant)
	for _, id := range []*uuid.UUID{&project, &other} {
		if err := pool.QueryRow(ctx, `INSERT INTO projects (tenant_id,name) VALUES($1,'合成项目') RETURNING id`, tenant).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := pool.QueryRow(ctx, `INSERT INTO knowledge_folders (tenant_id,name) VALUES($1,'合成材料') RETURNING folder_id`, tenant).Scan(&folder); err != nil {
		t.Fatal(err)
	}
	backend, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, backend, slog.Default())
	addDocument := func(file, marker, status string, owner *uuid.UUID) string {
		t.Helper()
		source := "# 混凝土养护\n\n" + marker
		scope := storage.Scope{TenantID: tenant.String()}
		if owner != nil {
			scope.ProjectID = owner.String()
		}
		asset, err := assets.Put(ctx, artifact.PutRequest{Scope: scope, Name: file + ".md", Kind: "knowledge-markdown", Content: strings.NewReader(source), Size: int64(len(source))})
		if err != nil {
			t.Fatal(err)
		}
		var doc uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO knowledge_documents(tenant_id,project_id,folder_id,file_name,status,markdown_asset_id) VALUES($1,$2,$3,$4,$5,$6) RETURNING document_id`, tenant, owner, folder, file, status, uuid.MustParse(asset.ID)).Scan(&doc); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO knowledge_items (tenant_id,document_id,item_id,title,resume,content) VALUES ($1,$2,'K0001','混凝土养护','覆盖保湿','条目摘要以外的内容')`, tenant, doc); err != nil {
			t.Fatal(err)
		}
		return doc.String()
	}
	selected := addDocument("已选资料.docx", "SELECTED-FULL-SOURCE", StatusReady, nil)
	ignored := addDocument("未选资料.docx", "UNSELECTED-FULL-SOURCE", StatusReady, nil)
	failed := addDocument("失败资料.docx", "FAILED-FULL-SOURCE", StatusError, nil)
	foreign := addDocument("其他项目.docx", "OTHER-PROJECT-SOURCE", StatusReady, &other)
	node := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO technical_plan_outline_nodes (node_id,tenant_id,project_id,level,sort_order,title,knowledge_item_ids) VALUES($1,$2,$3,1,0,'混凝土养护',jsonb_build_array($4::text,$5::text))`, node, tenant, project, ignored+"::K0001", "K0001"); err != nil {
		t.Fatal(err)
	}
	sections := []content.Section{{NodeID: node.String(), Title: "混凝土养护"}}
	matcher := NewMatcher(store.New(pool), assets)
	files, err := matcher.PrepareReferences(ctx, tenant.String(), project.String(), sections, MatchOptions{})
	if err != nil || len(files) != 0 || len(sections[0].KnowledgeRefs) != 0 {
		t.Fatalf("empty selection matched knowledge: %v", err)
	}
	for _, unavailable := range []string{failed, foreign, uuid.NewString()} {
		if _, err := matcher.PrepareReferences(ctx, tenant.String(), project.String(), sections, MatchOptions{DocumentIDs: []string{unavailable}}); err == nil {
			t.Fatal("unavailable selected document was silently ignored")
		}
	}
	files, err = matcher.PrepareReferences(ctx, tenant.String(), project.String(), sections, MatchOptions{DocumentIDs: []string{selected, selected}})
	path := "knowledge/" + selected + ".md"
	if err != nil || len(files) != 2 || !strings.Contains(string(files[path]), "SELECTED-FULL-SOURCE") ||
		!strings.Contains(string(files[content.KnowledgeCatalogFile]), selected+"::K0001") {
		t.Fatalf("unexpected material snapshot: %v, %v", files, err)
	}
	refs := sections[0].KnowledgeRefs
	if len(refs) != 1 || refs[0].ID != selected+"::K0001" || refs[0].File != path || refs[0].Content != "" {
		t.Fatalf("unexpected chapter hints: %+v", refs)
	}
}
