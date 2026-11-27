package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	stdimage "image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/export"
	"github.com/patrick/yibiao-web/internal/service/image"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/render"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestSectionAdjustmentFigureValidation(t *testing.T) {
	var rendered atomic.Int32
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rendered.Add(1)
		var request struct {
			HTML        string `json:"html"`
			FrameSize   string `json:"frameSize"`
			Static      bool   `json:"static"`
			CheckLayout bool   `json:"checkLayout"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || r.URL.Path != "/render/html" ||
			request.FrameSize != "square" || !request.Static || !request.CheckLayout {
			t.Errorf("unexpected render request: %+v, %v", request, err)
			http.Error(w, "unexpected render request", http.StatusBadRequest)
			return
		}
		if strings.Contains(request.HTML, "12px") {
			_, _ = w.Write([]byte(`{"ok":true,"data":{"layoutIssues":["文字过小"]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"data":{"png":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/l4sAAAAASUVORK5CYII="}}`))
	}))
	defer renderer.Close()
	images := image.NewService(render.NewClient(renderer.URL, ""), nil, nil, slog.Default(), nil)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	write := func(name, body string) {
		t.Helper()
		if err := root.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	original := "original-images/" + strings.Repeat("a", 64) + ".png"
	oldFigure := `<figure data-yb-size="wide" data-yb-fit="contain"><img data-yb-asset-ref="` + original + `" alt="原方案图"></figure>`
	current := openxml.RestrictedBodyPrefix + "<p>原有正文</p>" + oldFigure
	adjusted := "<p>调整正文</p>" + oldFigure + `<figure data-yb-size="square" data-yb-fit="contain"><img data-yb-asset-ref="adjustment-figures/check.png" alt="检验流程"></figure>`
	write(content.SectionAdjustmentOutputFile, adjusted)
	taskID := uuid.NewString()
	prepare := func(kinds map[string]bool, limit int) (*SectionAdjustmentCandidate, error) {
		return PrepareSectionAdjustment(t.Context(), root, current, images, storage.Scope{}, taskID, kinds, limit, true)
	}
	kinds := map[string]bool{image.GenerationHTML: true}
	if _, err := prepare(kinds, 1); err == nil || !strings.Contains(err.Error(), "不存在的配图") {
		t.Fatalf("undeclared reference: %v", err)
	}
	manifest := `{"figures":[{"name":"check","kind":"htmlImage","frame_size":"square","html":"<p style=\"font-size:12px\">检验</p>"}]}`
	write(content.SectionAdjustmentFiguresFile, manifest)
	if _, err := prepare(nil, 1); err == nil || !strings.Contains(err.Error(), "未启用") {
		t.Fatalf("disabled figure kind: %v", err)
	}
	if _, err := prepare(kinds, 0); err == nil || !strings.Contains(err.Error(), "超过配图设置") {
		t.Fatalf("disabled figure quantity: %v", err)
	}
	write(content.SectionAdjustmentOutputFile, oldFigure)
	if _, err := prepare(kinds, 1); err == nil || !strings.Contains(err.Error(), "未引用") {
		t.Fatalf("unused figure declaration: %v", err)
	}
	if rendered.Load() != 0 {
		t.Fatalf("invalid submissions triggered rendering %d times", rendered.Load())
	}
	write(content.SectionAdjustmentOutputFile, adjusted)
	if _, err := prepare(kinds, 1); !errors.As(err, new(*render.LayoutIssues)) {
		t.Fatalf("missing actionable layout feedback: %v", err)
	}
	write(content.SectionAdjustmentFiguresFile, strings.Replace(manifest, "12px", "24px", 1))
	candidate, err := prepare(kinds, 1)
	if err != nil {
		t.Fatal(err)
	}
	stable := "figures/" + taskID + "/check.png"
	if refs := openxml.RestrictedBodyAssetReferences(candidate.body.Content); !slices.Equal(refs, []string{original, stable}) {
		t.Fatalf("image references after validation = %v", refs)
	}
	if len(candidate.figures) != 1 || candidate.figures[stable].Format.MimeType != "image/png" || rendered.Load() != 2 {
		t.Fatalf("unexpected staged figures: %v, renders = %d", candidate.figures, rendered.Load())
	}
}

func TestSectionAdjustmentFigureCommit(t *testing.T) {
	dsn := os.Getenv("YIBIAO_CONTENT_TEST_DATABASE_URL")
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
	tenant, project, section, other := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, "INSERT INTO tenants (id, slug, name) VALUES ($1,$2,'section adjustment fixture')", tenant, tenant); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM tenants WHERE id=$1", tenant)
	if _, err := pool.Exec(ctx, "INSERT INTO projects (id,tenant_id,name) VALUES ($1,$2,'section adjustment fixture')", project, tenant); err != nil {
		t.Fatal(err)
	}
	fs, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, fs, slog.Default())
	svc := NewTechnicalPlanService(pool, assets, slog.Default())
	scope := storage.Scope{TenantID: tenant, ProjectID: project}
	tender := filepath.Join(t.TempDir(), "tender.md")
	if err := os.WriteFile(tender, []byte("# 招标要求"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ImportTender(ctx, tenant, project, "", []string{tender}); err != nil {
		t.Fatal(err)
	}
	const originalFigure = `<figure data-yb-size="wide" data-yb-fit="contain"><img data-yb-asset-ref="ORIGINAL" alt="原方案图"><figcaption>导入图注</figcaption></figure>`
	var picture bytes.Buffer
	if err := png.Encode(&picture, stdimage.NewRGBA(stdimage.Rect(0, 0, 40, 30))); err != nil {
		t.Fatal(err)
	}
	originalRef := "original-images/" + storage.HashBytes(picture.Bytes()) + ".png"
	original := strings.Replace(originalFigure, "ORIGINAL", originalRef, 1)
	if _, err := assets.Put(ctx, artifact.PutRequest{
		Scope: scope, Name: originalRef, Kind: artifact.KindImage, Content: &picture, MimeType: "image/png",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO technical_plan_outline_nodes (node_id,project_id,tenant_id,sort_order,level,title,content)
VALUES ($1,$3,$4,0,1,'待调整小节',$5),($2,$3,$4,1,1,'其他小节','其他正文')`,
		section, other, project, tenant, openxml.RestrictedBodyPrefix+"<p>原有正文</p>"+original); err != nil {
		t.Fatal(err)
	}
	state, err := svc.LoadState(ctx, tenant, project)
	if err != nil {
		t.Fatal(err)
	}
	before, err := svc.SectionAdjustmentInput(ctx, tenant, project, section, state)
	if err != nil {
		t.Fatal(err)
	}
	taskID := uuid.NewString()
	if err := svc.SaveSectionAdjustmentTask(ctx, tenant, project, "", map[string]any{"task_id": taskID, "status": "running"}); err != nil {
		t.Fatal(err)
	}
	ref := "figures/" + taskID + "/check.png"
	proposed := "<p>调整正文</p>" + original + `<figure data-yb-size="wide" data-yb-fit="contain"><img data-yb-asset-ref="adjustment-figures/check.png" alt="检验流程"><figcaption>新增图注</figcaption></figure>`
	candidate := &SectionAdjustmentCandidate{
		body: content.NormalizedSectionBody{
			Content: openxml.RestrictedBodyPrefix + strings.Replace(proposed, "adjustment-figures/check.png", ref, 1),
			Text:    "调整正文", Words: 4,
		},
		figures: map[string]*image.RenderedFigure{
			ref: {Data: []byte("fixture bytes"), Format: image.ImageFormat{MimeType: "image/png", Extension: "png"}},
		},
	}
	binary, renderURL := os.Getenv("OPENXML_BINARY"), os.Getenv("YIBIAO_LAYOUT_TEST_RENDERER_URL")
	if binary != "" && renderURL != "" {
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if err := root.WriteFile(content.SectionAdjustmentOutputFile, []byte(proposed), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest := `{"figures":[{"name":"check","kind":"htmlImage","html":"<p style=\"font-size:32px\">检验流程</p>"}]}`
		if err := root.WriteFile(content.SectionAdjustmentFiguresFile, []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		images := image.NewService(render.NewClient(renderURL, os.Getenv("AGENT_INTERNAL_TOKEN")), nil, assets, slog.Default(), nil)
		candidate, err = PrepareSectionAdjustment(ctx, root, before.Content, images, scope, taskID, map[string]bool{image.GenerationHTML: true}, 1, true)
		if err != nil {
			t.Fatal(err)
		}
		if refs := openxml.RestrictedBodyAssetReferences(candidate.body.Content); !slices.Equal(refs, []string{originalRef, ref}) {
			t.Fatalf("image references after rendering = %v", refs)
		}
	}
	finished := map[string]any{"task_id": taskID, "status": "success"}
	if err := svc.ApplySectionAdjustment(ctx, tenant, project, uuid.NewString(), taskID, before, candidate, finished); err == nil {
		t.Fatal("asset registration unexpectedly accepted a nonexistent owner")
	}
	check := func(wantBody, wantStatus string, wantAssets int) {
		t.Helper()
		latest, err := svc.LoadState(ctx, tenant, project)
		if err != nil {
			t.Fatal(err)
		}
		body := sectionAdjustmentInput(latest, section)
		unrelated := sectionAdjustmentInput(latest, other)
		if body == nil || unrelated == nil || body.Content != wantBody || unrelated.Content != "其他正文" ||
			latest.SectionAdjustmentTask["status"] != wantStatus {
			t.Fatalf("unexpected committed state: section=%+v other=%+v task=%v", body, unrelated, latest.SectionAdjustmentTask)
		}
		list, err := assets.ListByTask(ctx, tenant, taskID)
		if err != nil || len(list) != wantAssets {
			t.Fatalf("assets=%v, err=%v", list, err)
		}
		if wantAssets > 0 && list[0].Name != ref {
			t.Fatalf("saved image reference = %s, want %s", list[0].Name, ref)
		}
	}
	check(before.Content, "running", 0)
	if err := svc.ApplySectionAdjustment(ctx, tenant, project, "", taskID, before, candidate, finished); err != nil {
		t.Fatal(err)
	}
	check(candidate.body.Content, "success", 1)
	t.Run("preview and export contain both figures", func(t *testing.T) {
		if binary == "" || renderURL == "" {
			t.Skip("requires C# OpenXmlHelper and a Chromium render sidecar")
		}
		latest, err := svc.LoadState(ctx, tenant, project)
		if err != nil {
			t.Fatal(err)
		}
		word, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		defer word.Close()
		exports := export.NewService(word, assets, t.TempDir(), slog.Default())
		body := sectionAdjustmentInput(latest, section).Content
		preview, err := exports.PreviewSection(ctx, scope, section, body, nil)
		if err != nil {
			t.Fatal(err)
		}
		assertSectionAdjustmentWord(t, preview)
		result, err := exports.ExportWord(ctx, export.Request{
			TenantID: tenant, ProjectID: project, ProjectName: "单节配图验收",
			Sections: []export.Section{{NodeID: section, Content: body, Title: "检验", Level: 1}},
		})
		if err != nil {
			t.Fatal(err)
		}
		file, _, err := assets.GetByID(ctx, tenant, result.AssetID)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil {
			t.Fatal(err)
		}
		assertSectionAdjustmentWord(t, data)
	})
}

func assertSectionAdjustmentWord(t *testing.T, data []byte) {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	document, err := archive.Open("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer document.Close()
	markup, err := io.ReadAll(document)
	if err != nil {
		t.Fatal(err)
	}
	for _, phrase := range []string{"调整正文", "导入图注", "新增图注"} {
		if !bytes.Contains(markup, []byte(phrase)) {
			t.Fatalf("Word is missing %q", phrase)
		}
	}
	rels, err := archive.Open("word/_rels/document.xml.rels")
	if err != nil {
		t.Fatal(err)
	}
	defer rels.Close()
	var relationships struct {
		Items []struct {
			ID     string `xml:"Id,attr"`
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := xml.NewDecoder(rels).Decode(&relationships); err != nil {
		t.Fatal(err)
	}
	images := 0
	for _, rel := range relationships.Items {
		if !strings.HasSuffix(rel.Type, "/image") {
			continue
		}
		if !bytes.Contains(markup, []byte(`r:embed="`+rel.ID+`"`)) {
			t.Fatalf("Word does not embed image relationship %s", rel.ID)
		}
		target, absolute := strings.CutPrefix(rel.Target, "/")
		if !absolute {
			target = path.Join("word", target)
		}
		file, err := archive.Open(target)
		if err != nil {
			t.Fatal(err)
		}
		_, err = png.DecodeConfig(file)
		file.Close()
		if err != nil {
			t.Fatalf("image part %s: %v", target, err)
		}
		images++
	}
	if images != 2 || bytes.Count(markup, []byte("<w:drawing")) != 2 {
		t.Fatalf("Word contains %d embedded images and %d drawing references", images, bytes.Count(markup, []byte("<w:drawing")))
	}
}
