package service

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/service/agent/outline"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestConfirmedWordSourceSurvivesOutlineEditAndResync(t *testing.T) {
	dsn, binary := os.Getenv("YIBIAO_TENDER_TEST_DATABASE_URL"), os.Getenv("OPENXML_BINARY")
	if dsn == "" || binary == "" {
		t.Skip("requires disposable PostgreSQL and C# OpenXmlHelper")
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
	var tenant, project string
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug,name) VALUES ($1,'Word outline sources') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id,name) VALUES ($1,'Word outline sources') RETURNING id", tenant).Scan(&project); err != nil {
		t.Fatal(err)
	}
	log := slog.Default()
	local, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, local, log)
	plan := NewTechnicalPlanService(pool, assets, log)
	client, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, log)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var paths []string
	for _, marker := range []string{"错误招标附件独有原文", "确认招标附件独有原文"} {
		path := filepath.Join(t.TempDir(), "同名招标文件.docx")
		if err := os.WriteFile(path, wordOutlineSourceFixture(t, marker), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	load := func() *PlanState {
		t.Helper()
		state, err := plan.LoadState(ctx, tenant, project)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	if _, err := plan.ImportTender(ctx, tenant, project, "", paths); err != nil {
		t.Fatal(err)
	}
	sources, err := plan.ListTenderWordBlocks(ctx, client, tenant, project, load())
	if err != nil || len(sources) != 2 {
		t.Fatalf("list Word sources failed: %+v %v", sources, err)
	}
	confirmed := sources[1]
	taskID := uuid.NewString()
	if err := plan.PersistOutlineGenerationStart(ctx, tenant, project, taskID); err != nil {
		t.Fatal(err)
	}
	selection := outline.Selection{Basis: outline.FormatBasisTemplate, SelectedIDs: []string{"business", "technology"},
		Items: []*outline.SelectionItem{
			{ID: "business", Title: "资格审查表", ContentMode: "template-fill", Source: &outline.FormatRange{
				Source: confirmed.SourceID, ContentHash: confirmed.ContentHash, Start: 0, End: 2,
			}},
			{ID: "technology", Title: "技术保障", ContentMode: "ai-generate"},
		}}
	if err := plan.StartOutlineSelection(ctx, tenant, project, taskID, selection, nil); err != nil {
		t.Fatal(err)
	}
	selection.Confirmed = true
	if err := plan.CommitOutlineSelection(ctx, tenant, project, taskID, selection, nil); err != nil {
		t.Fatal(err)
	}
	assetJSON := `{"outline":[{"title":"资格审查表","content_mode":"template-fill","source":{"source":"forged"}},{"title":"技术保障","content_mode":"ai-generate"}]}`
	scope := storage.Scope{TenantID: tenant, ProjectID: project}
	if _, err := assets.Put(ctx, artifact.PutRequest{Scope: scope, Kind: artifact.KindOutline, TaskID: taskID,
		Name: "outline.json", Source: "agent", Content: strings.NewReader(assetJSON)}); err != nil {
		t.Fatal(err)
	}
	syncOutline := func() {
		t.Helper()
		n, err := plan.SyncOutlineFromArtifacts(ctx, tenant, project, taskID, assets, log)
		if n != 2 || err != nil {
			t.Fatalf("sync applied %d rows: %v", n, err)
		}
	}
	syncOutline()
	first := load()
	business, technical := first.OutlineData.Outline[0].ID, first.OutlineData.Outline[1].ID
	anchor := first.OutlineWordSources[business]
	if anchor == nil || anchor.SourceID != confirmed.SourceID || anchor.ContentHash != confirmed.ContentHash {
		t.Fatalf("unexpected durable original Word range: %+v", first.OutlineWordSources)
	}
	if _, err := pool.Exec(ctx, "UPDATE technical_plan_outline_nodes SET content='已保存技术正文', external_id='n2' WHERE node_id=$1", technical); err != nil {
		t.Fatal(err)
	}
	edited := []*outline.Node{
		{ID: business, Title: "改名后的资格审查表", ContentMode: "template-fill"},
		{ID: technical, Title: "技术保障", ContentMode: "ai-generate"},
	}
	if err := plan.SaveEditedOutline(ctx, tenant, project, edited, "", "", "edit", []string{business}); err != nil {
		t.Fatal(err)
	}
	edited[0], edited[1] = edited[1], edited[0]
	if err := plan.SaveEditedOutline(ctx, tenant, project, edited, "", "", "sort", nil); err != nil {
		t.Fatal(err)
	}
	syncOutline()
	state := load()
	if items := state.OutlineData.Outline; items[0].ID != technical || items[0].Content != "已保存技术正文" ||
		items[1].ID != business || items[1].Title != "改名后的资格审查表" || state.OutlineWordSources[business] == nil {
		t.Fatalf("edit, sort, or replay lost saved state: %+v", state)
	}
	if err := plan.ExtractBusinessTemplate(ctx, client, tenant, project, "", nil); err != nil {
		t.Fatal(err)
	}
	data, err := plan.PreviewBusinessChapter(ctx, client, tenant, project, business)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	part, err := doc.Open("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(part)
	part.Close()
	if err != nil || !strings.Contains(string(raw), "确认招标附件独有原文") || strings.Contains(string(raw), "错误招标附件独有原文") ||
		strings.Contains(string(raw), "相邻未确认格式页") {
		t.Fatalf("unexpected extracted chapter: %v %s", err, raw)
	}
	if _, err := plan.RemoveTender(ctx, tenant, project, "", confirmed.SourceID); err != nil {
		t.Fatal(err)
	}
	if state := load(); len(state.OutlineWordSources) != 0 || len(state.Outline) != 0 {
		t.Fatalf("the removed source still has directory nodes: %+v", state.OutlineWordSources)
	}
	if _, err := plan.SyncOutlineFromArtifacts(ctx, tenant, project, taskID, assets, log); err == nil {
		t.Fatal("obsolete task replay restored directory for an old source version")
	}
}

func wordOutlineSourceFixture(t *testing.T, marker string) []byte {
	t.Helper()
	return wordOutlineFixtureDocument(t, fmt.Sprintf(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>资格审查表</w:t></w:r></w:p><w:p><w:r><w:t>%s</w:t></w:r></w:p>
<w:p><w:r><w:t>相邻未确认格式页</w:t></w:r></w:p><w:sectPr/></w:body></w:document>`, marker))
}

func wordOutlineFixtureDocument(t *testing.T, document string) []byte {
	t.Helper()
	parts := map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels":         `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml":   document,
	}
	var buffer bytes.Buffer
	doc := zip.NewWriter(&buffer)
	for name, data := range parts {
		part, err := doc.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(part, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := doc.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
