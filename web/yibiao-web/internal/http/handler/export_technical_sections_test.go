package handler

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/export"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/store"
)

func TestWholeTechnicalSectionsTracksTOCAndUnfilledLeaves(t *testing.T) {
	flat := []flatEntry{
		{NodeID: "front", Number: "1", Level: 1},
		{NodeID: "front-leaf", Number: "1.1", Level: 2, Leaf: true, Mode: "template-fill"},
		{NodeID: "toc", Title: "目录", Number: "2", Level: 1, Leaf: true, Mode: "directory-generate"},
		{NodeID: "technical", Number: "3", Level: 1},
		{NodeID: "empty", Number: "3.1", Level: 2, Leaf: true, Mode: "ai-generate"},
		{NodeID: "manual", Number: "3.2", Level: 2, Leaf: true, Mode: "manual-fill"},
		{NodeID: "rule", Number: "3.3", Level: 2, Leaf: true, Mode: "rule-page", Content: "已有规则表"},
		{NodeID: "unknown", Number: "3.4", Level: 2, Leaf: true, Mode: "other", Note: "另附纸质文件"},
		{NodeID: "legacy-toc", Number: "4", Level: 1, Leaf: true, Mode: "directory-generate"},
	}
	sections, warnings := wholeTechnicalSections(flat, map[string]bool{"front-leaf": true})
	var numbers []string
	for _, section := range sections {
		numbers = append(numbers, section.Number)
	}
	if !reflect.DeepEqual(numbers, []string{"", "", "", "1", "1.1", "1.2", "1.3", "1.4", "2"}) {
		t.Fatalf("wrong whole-document heading numbers %v", numbers)
	}
	if !sections[1].Business || !sections[1].Front || sections[1].Pending != "" || !sections[2].TOC || sections[3].Pending != "" ||
		sections[4].Pending == "" || sections[5].Pending == "" || sections[6].Pending != "" || sections[6].Content != "已有规则表" ||
		sections[7].Pending != "另附纸质文件" || sections[8].TOC || len(warnings) != 2 {
		t.Fatalf("unexpected sections or warnings: %+v / %v", sections, warnings)
	}
	subtreeTOC := []flatEntry{
		{NodeID: "outer", Number: "1", Level: 1},
		{NodeID: "inner", Number: "1.1", Level: 2, Leaf: true, Mode: "directory-generate"},
		{NodeID: "end", Number: "2", Level: 1, Leaf: true},
	}
	sections, _ = wholeTechnicalSections(subtreeTOC, nil)
	if !sections[0].Front || sections[0].Number != "" || sections[1].Number != "" || sections[2].Number != "1" {
		t.Fatalf("nested TOC should renumber sections after its root: %+v", sections)
	}
}

func TestBusinessWordExportLeavesSignaturesBlank(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("requires C# OpenXmlHelper")
	}
	ctx := t.Context()
	word, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer word.Close()
	const chapterID = "contract"
	exports := export.NewService(word, nil, t.TempDir(), slog.Default())
	source, err := exports.PreviewTemplate(ctx, `<h1>签章承诺书</h1><p>项目名称：________</p><p>授权代表签字：<strong><u>________</u></strong></p><p>已登记签章：________</p>`, nil)
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(t.TempDir(), "signature.docx")
	if err := os.WriteFile(sourcePath, source.Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	base, chapters, err := businesstemplate.Extract(ctx, word, sourcePath, []businesstemplate.Chapter{{ID: chapterID, Title: "签章承诺书"}})
	if err != nil {
		t.Fatal(err)
	}
	base, fields, err := businesstemplate.Prepare(ctx, word, base, chapters)
	if err != nil {
		t.Fatal(err)
	}
	var signatures []string
	var ordinaryID string
	for _, field := range fields.Fields {
		if field.Signature {
			signatures = append(signatures, field.ID)
		} else if field.Name == "项目名称" {
			ordinaryID = field.ID
		}
	}
	if len(signatures) != 2 || ordinaryID == "" {
		t.Fatalf("unexpected signatures and ordinary field: %+v", fields.Fields)
	}
	// A legacy document can already contain a value at a signature position.
	// Build one using the common fill engine before restoring the stored signature classification.
	for index := range fields.Fields {
		if fields.Fields[index].Name == "已登记签章" {
			fields.Fields[index].Signature = false
			base, err = businesstemplate.Fill(ctx, word, base, fields, map[string]string{fields.Fields[index].ID: "已登记签章原文"})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	before := technicalExportBodyXML(t, base)
	if !strings.Contains(before, "【待填写：授权代表签字】") || !strings.Contains(before, "【待填写：项目名称】") || !strings.Contains(before, "已登记签章原文") {
		t.Fatalf("fixture is missing the expected placeholders or prior signature: %s", before)
	}
	template, ids := selectBusinessExportChapters([]flatEntry{{NodeID: chapterID, Leaf: true, Mode: "manual-fill"}},
		&service.BusinessTemplateExport{Document: base, Chapters: fields.Chapters, SignatureFieldIDs: signatures})
	if !ids[chapterID] {
		t.Fatal("business chapter was excluded")
	}
	const input, output = "business.docx", "whole.docx"
	outputPath := filepath.Join(t.TempDir(), output)
	if err := os.WriteFile(sourcePath, template.Document, 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := word.ExecuteWithFiles(ctx, map[string]any{
		"action": "render-restricted-html-docx", "export_format": map[string]any{}, "whole_document": true, "output": output,
		"html":              `<section data-yb-business-chapter="contract" data-yb-business-level="1" data-yb-business-title="签章承诺书" data-yb-export-page-template="business"></section>`,
		"business_template": map[string]any{"input": input, "chapters": template.Chapters, "signature_field_ids": template.SignatureFieldIDs},
	}, openxml.ExecuteOptions{Files: map[string]string{input: sourcePath}, CollectJobFiles: map[string]string{output: outputPath}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	body := technicalExportBodyXML(t, data)
	var diagnostic struct {
		PendingMarkCount int `json:"pendingMarkCount"`
	}
	if err := json.Unmarshal(result.Raw, &diagnostic); err != nil {
		t.Fatal(err)
	}
	if diagnostic.PendingMarkCount != 1 || strings.Contains(body, "【待填写：授权代表签字】") || !strings.Contains(body, "授权代表签字：") ||
		!strings.Contains(body, `<w:u w:val="single"`) || !strings.Contains(body, "<w:b") || !strings.Contains(body, "【待填写：项目名称】") ||
		!strings.Contains(body, "已登记签章原文") {
		t.Fatalf("expected only the unset signature to be blank with formatting intact: %s", body)
	}
	if after := technicalExportBodyXML(t, template.Document); after != before {
		t.Fatal("signature export changed the shared Word template")
	}
}

func TestTechnicalWordUsesOutlinePlaceholdersAndSelectedPreviewTemplate(t *testing.T) {
	ctx := t.Context()
	dsn, binary := os.Getenv("YIBIAO_CONTENT_TEST_DATABASE_URL"), os.Getenv("OPENXML_BINARY")
	if dsn == "" || binary == "" {
		t.Skip("requires disposable PostgreSQL and C# OpenXmlHelper")
	}
	if err := db.Migrate(ctx, config.DBConfig{URL: dsn}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tenant, project string
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug,name) VALUES ($1,'Word export fixture') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM tenants WHERE id=$1", tenant)
	if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id,name) VALUES ($1,'Word export fixture') RETURNING id", tenant).Scan(&project); err != nil {
		t.Fatal(err)
	}
	log := slog.Default()
	local, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, local, log)
	plan := service.NewTechnicalPlanService(pool, assets, log)
	queries := store.New(pool)
	word, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, log)
	if err != nil {
		t.Fatal(err)
	}
	defer word.Close()
	exports := export.NewService(word, assets, t.TempDir(), log)
	handler := NewExport(exports, plan, queries)
	tasks := NewTask(plan, nil, nil, nil, nil, nil, nil, nil)
	handler.SetTasks(tasks)
	var otherProject string
	if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id,name) VALUES ($1,'Other active bid') RETURNING id", tenant).Scan(&otherProject); err != nil {
		t.Fatal(err)
	}
	tasks.track("other-outline", "outline-generation", bidScopeKey{tenant, otherProject})
	sampleID := uuid.NewString()
	tocID := uuid.NewString()
	template := json.RawMessage(`{"page":{"paper_size":"A4","orientation":"landscape"},
"headings":[{"level":1,"numbering_format":"outline-decimal","font":"Courier New","text_color":"#CB1622"}],
"body_text":{"font":"Courier New","size":"三号"}}`)
	row, err := queries.CreateExportTemplate(ctx, store.CreateExportTemplateParams{
		TenantID: uuid.MustParse(tenant), Name: "排版验收样张", Config: template,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plan.SaveGenerationConfigPatch(ctx, tenant, project, map[string]any{"exportTemplateId": row.ID.String()}); err != nil {
		t.Fatal(err)
	}
	for index, row := range [][4]string{
		{uuid.NewString(), "封面待完善", "manual-fill", ""},
		{tocID, "目录", "directory-generate", ""},
		{sampleID, "已完成技术章", "ai-generate", openxml.RestrictedBodyPrefix + "<p>验收正文，应使用选定模板。</p>"},
		{uuid.NewString(), "未生成技术章", "ai-generate", ""},
		{uuid.NewString(), "人工签章章节", "manual-fill", ""},
		{uuid.NewString(), "尚待编制的规则", "rule-page", ""},
		{uuid.NewString(), "已有规则内容", "rule-page", openxml.RestrictedBodyPrefix + "<table><tr><td>人工填写条款</td><td>已响应</td></tr></table>"},
		{uuid.NewString(), "第二处旧目录", "directory-generate", ""},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO technical_plan_outline_nodes
(node_id,project_id,tenant_id,level,sort_order,title,content_mode,content) VALUES($1,$2,$3,1,$4,$5,$6,$7)`,
			row[0], project, tenant, index, row[1], row[2], row[3]); err != nil {
			t.Fatal(err)
		}
	}

	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, tenant)
			c.Set(middleware.CtxProject, project)
			return next(c)
		}
	})
	handler.Register(e.Group("/api"))
	e.POST("/api/technical-plan/enable-document-adjustment", tasks.EnableDocumentAdjustment)
	call := func(path, input string, result any) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api"+path, strings.NewReader(input))
		request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		response := httptest.NewRecorder()
		e.ServeHTTP(response, request)
		var reply struct {
			OK   bool
			Data json.RawMessage
		}
		if err := json.Unmarshal(response.Body.Bytes(), &reply); err != nil || !reply.OK {
			t.Fatalf("%s: %s", path, response.Body)
		}
		if err := json.Unmarshal(reply.Data, result); err != nil {
			t.Fatal(err)
		}
	}

	var preview []byte
	call("/technical-plan/preview-content-word", `{"sectionId":"`+sampleID+`"}`, &preview)
	document := technicalExportBodyXML(t, preview)
	for _, expected := range []string{"Courier New", "landscape", "验收正文，应使用选定模板。"} {
		if !strings.Contains(document, expected) {
			t.Fatalf("preview missing %q in %s", expected, document)
		}
	}

	var output wordExportResponse
	tasks.track("same-outline", "outline-generation", bidScopeKey{tenant, project})
	blocked := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/export/word", strings.NewReader("{}"))
	request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	e.ServeHTTP(blocked, request)
	if blocked.Code != http.StatusConflict || !strings.Contains(blocked.Body.String(), "TASK_RUNNING") {
		t.Fatalf("same project should block export, got %d: %s", blocked.Code, blocked.Body)
	}
	tasks.MarkDone("same-outline", "success")
	call("/export/word", "{}", &output)
	reader, _, err := assets.GetByID(ctx, tenant, output.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	document = technicalExportBodyXML(t, content)
	for _, expected := range []string{
		"封面待完善", "1 已完成技术章", "2 未生成技术章", "【待填写：本节正文（未生成完成）】",
		"3 人工签章章节", "【待填写：补充本节内容】", "4 尚待编制的规则",
		"【待填写：按招标文件要求逐项编制本节并填写页码】", "人工填写条款", "已响应",
		"6 第二处旧目录", "【待填写：生成或更新目录】", "yibiao:toc",
	} {
		if !strings.Contains(document, expected) {
			t.Fatalf("Word missing %q in %s", expected, document)
		}
	}
	if !output.Success || strings.Contains(document, "1 封面待完善") ||
		strings.Count(document, "yibiao:toc") != 1 ||
		!strings.Contains(strings.Join(output.Warnings, "\n"), "共 5 处“待填写”") {
		t.Fatalf("unexpected Word export metadata: %+v", output)
	}
	if _, err := pool.Exec(ctx, `UPDATE technical_plan_outline_nodes SET content=$1 WHERE node_id=$2`,
		openxml.RestrictedBodyPrefix+"<p>YIBIAOTOC</p><p>YIBIAOTOC</p>", sampleID); err != nil {
		t.Fatal(err)
	}
	var failed wordExportResponse
	call("/export/word", "{}", &failed)
	if failed.Success || failed.AdjustmentFailureID == "" || !strings.Contains(failed.Message, "只能生成一个目录") {
		t.Fatalf("expected a repairable helper failure, got %+v", failed)
	}
	tasks.MarkDone("other-outline", "success")
	postError := func(path, payload, code string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api"+path, strings.NewReader(payload))
		request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		response := httptest.NewRecorder()
		e.ServeHTTP(response, request)
		if !strings.Contains(response.Body.String(), `"code":"`+code+`"`) {
			t.Fatalf("%s should return %s, got %d: %s", path, code, response.Code, response.Body)
		}
	}
	postError("/technical-plan/enable-document-adjustment", `{}`, "DOCUMENT_ADJUSTMENT_UNAVAILABLE")
	postError("/technical-plan/enable-document-adjustment", `{"exportFailureId":"`+failed.AdjustmentFailureID+`"}`, "DOCUMENT_ADJUSTMENT_UNAVAILABLE")
	postError("/export/word", `{"source":"technical-plan","export_format":{"page":{"page_number_start":21}}}`, "EXPORT_FAILED")
	state, err := plan.LoadState(ctx, tenant, project)
	if err != nil {
		t.Fatal(err)
	}
	failure, err := plan.DocumentExportFailure(ctx, tenant, project, failed.AdjustmentFailureID, state)
	if err != nil {
		t.Fatal(err)
	}
	if failure.Phase != "convert" || failure.Helper == nil || failure.Helper.Action != "render-restricted-html-docx" ||
		!strings.Contains(failure.Markup, "已完成技术章") || strings.Count(failure.Markup, "YIBIAOTOC") < 2 ||
		!bytes.Contains(failure.Format, []byte(`"orientation": "landscape"`)) {
		t.Fatalf("failed to retain helper and assembled document evidence: %+v", failure)
	}
	diagnostic := failure.Helper.Diagnostic
	if diagnostic == nil || diagnostic.Action != failure.Helper.Action || !diagnostic.Request.WholeDocument ||
		!diagnostic.Request.MeasureTOC || diagnostic.Request.HTMLBytes != len(failure.Markup) || diagnostic.Result.OK ||
		diagnostic.JobID == "" || diagnostic.Stage != "result" || !diagnostic.Result.Received || diagnostic.Request.ExpectedOutputs != 2 {
		t.Fatalf("incorrect converter diagnostic: %+v", diagnostic)
	}
	if err := plan.SetDocumentAdjustmentState(ctx, tenant, project, "", true, nil); err != nil {
		t.Fatal(err)
	}
	failureInput := `{"exportFailureId":"` + failed.AdjustmentFailureID + `"}`
	postError("/technical-plan/enable-document-adjustment", failureInput, "NOT_CONFIGURED")
	if _, err := pool.Exec(ctx, `UPDATE technical_plan_outline_nodes SET title=$1 WHERE node_id=$2`, "技术章已更新", sampleID); err != nil {
		t.Fatal(err)
	}
	postError("/technical-plan/enable-document-adjustment", failureInput, "DOCUMENT_ADJUSTMENT_STALE")
	largeMarkup := "<html><body>" + strings.Repeat("合成完整导出转换现场 ", 50000) + "WEB-LARGE-EXPORT-DIAGNOSTIC-END</body></html>"
	if len(largeMarkup) <= service.DocumentExportInlineMarkupLimit {
		t.Fatal("large export fixture did not exceed inline markup limit")
	}
	largeFailure, err := plan.CaptureDocumentExportFailure(ctx, tenant, project, state,
		service.DocumentExportFailure{Message: "合成转换失败", Phase: "convert", Format: failure.Format, Scope: failure.Scope, Markup: largeMarkup})
	if err != nil || largeFailure.MarkupAssetID == "" || largeFailure.Markup != largeMarkup {
		t.Fatalf("large export failure was not archived: %+v, %v", largeFailure, err)
	}
	archived, err := plan.DocumentExportFailure(ctx, tenant, project, largeFailure.ID, state)
	if err != nil || archived.Markup != largeMarkup {
		t.Fatalf("large assembled HTML was not reloaded from its asset: %v", err)
	}
	failureAssetID := largeFailure.MarkupAssetID
	retryID := uuid.New()
	if _, err := pool.Exec(ctx, `
INSERT INTO task_runs(tenant_id, project_id, task_id, kind, status, session_id, workspace_dir)
VALUES($1,$2,$3,'outline-generation','running','fixture-session','fixture')`, tenant, project, retryID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
UPDATE technical_plan_meta SET extra = extra || jsonb_build_object(
  'bidDocumentAdjustmentTask', jsonb_build_object('task_id',$3::text,'status','running'))
WHERE tenant_id=$1 AND project_id=$2`, tenant, project, retryID); err != nil {
		t.Fatal(err)
	}
	refreshedMarkup := "<html><body>" + strings.Repeat("本轮仍失败 ", 70000) + "REFRESHED-DIAGNOSTIC-END</body></html>"
	refreshed, err := plan.RefreshDocumentExportFailure(ctx, tenant, project, retryID.String(), *largeFailure,
		service.DocumentExportFailure{Phase: "page-numbers", Format: json.RawMessage(`{"page":{"page_number_start":21}}`), Markup: refreshedMarkup})
	if err != nil || refreshed.MarkupAssetID == "" || refreshed.MarkupAssetID == failureAssetID {
		t.Fatalf("large refreshed export evidence not archived: %+v, %v", refreshed, err)
	}
	latest, err := plan.DocumentExportFailure(ctx, tenant, project, largeFailure.ID, state)
	if err != nil || latest.Markup != refreshedMarkup || latest.Phase != "page-numbers" {
		t.Fatalf("latest retry evidence is inconsistent: %+v, %v", latest, err)
	}
	refreshedFiles := make(map[string][]byte)
	if err := addDocumentExportFailureFiles(refreshedFiles, *refreshed); err != nil ||
		!bytes.Equal(refreshedFiles[exportFailureHTMLFile], []byte(refreshedMarkup)) {
		t.Fatalf("retry workspace did not receive its latest assembled HTML: %v", err)
	}
	if _, _, err := assets.GetByID(ctx, tenant, failureAssetID); !errors.Is(err, artifact.ErrAssetNotFound) {
		t.Fatalf("replaced diagnostic asset was not retired: %v", err)
	}
	staleMarkup := "<html>STALE-REFRESH</html>"
	_, err = plan.RefreshDocumentExportFailure(ctx, tenant, project, uuid.NewString(), *refreshed,
		service.DocumentExportFailure{Phase: "convert", Markup: staleMarkup})
	if !errors.Is(err, service.ErrDocumentAdjustmentStale) {
		t.Fatalf("expected stale repair rejection, got %v", err)
	}
	orphan, _, err := assets.Get(ctx, storage.Scope{TenantID: tenant, ProjectID: project},
		"document-export-failures/"+failure.ID+"/assembled.html", 0)
	if err == nil {
		orphan.Close()
		t.Fatal("rejected refresh left an unreferenced evidence asset")
	}

	// Use the same C# fixture rendering for an imported business cover and an
	// existing filled rule chapter. The final range applies heading formatting
	// to the rule title even under the AI-only style scope.
	cover, err := exports.PreviewTemplate(ctx, "<h1>商务封面</h1><p>封面内容</p><h1>商务规则表</h1><table><tr><td>人工填写的原表</td></tr></table>", json.RawMessage(`{"headings":[{"level":1,"numbering_format":"none","text_color":"#315F8D"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tender.docx")
	if err := os.WriteFile(path, cover.Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	chapterIDs := [2]string{uuid.NewString(), uuid.NewString()}
	templateWord, chapters, err := businesstemplate.Extract(ctx, word, path, []businesstemplate.Chapter{
		{ID: chapterIDs[0], Title: "商务封面"},
		{ID: chapterIDs[1], Title: "商务规则表", RulePage: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := storage.Scope{TenantID: tenant, ProjectID: project}
	asset, err := assets.Put(ctx, artifact.PutRequest{Scope: scope, Name: "business-template/fixture.docx",
		Kind: artifact.KindTemplate, Content: bytes.NewReader(templateWord), Size: int64(len(templateWord))})
	if err != nil {
		t.Fatal(err)
	}
	sections, _ := wholeTechnicalSections([]flatEntry{
		{NodeID: chapterIDs[0], Title: "商务封面", Number: "1", Level: 1, Leaf: true, Mode: "template-fill"},
		{NodeID: tocID, Title: "目录", Number: "2", Level: 1, Leaf: true, Mode: "directory-generate"},
		{NodeID: chapterIDs[1], Title: "商务规则表", Number: "3", Level: 1, Leaf: true, Mode: "rule-page"},
	}, map[string]bool{chapterIDs[0]: true, chapterIDs[1]: true})
	sections[0].BaseStyle, sections[1].BaseStyle, sections[2].BaseStyle = true, true, true
	rendered, err := exports.ExportWord(ctx, export.Request{TenantID: tenant, ProjectID: project, AIOnlyFormat: true,
		Sections: sections, Format: template, BusinessTemplate: &export.BusinessTemplate{AssetID: asset.ID, Chapters: chapters}})
	if err != nil {
		t.Fatal(err)
	}
	handle, _, err := assets.GetByID(ctx, tenant, rendered.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	content, err = io.ReadAll(handle)
	_ = handle.Close()
	if err != nil {
		t.Fatal(err)
	}
	document = technicalExportBodyXML(t, content)
	if !strings.Contains(document, "315F8D") || !strings.Contains(document, "CB1622") ||
		!strings.Contains(document, "人工填写的原表") || strings.Contains(document, "1 商务封面") ||
		!strings.Contains(document, "1 商务规则表") || strings.Contains(document, "【待填写") {
		t.Fatalf("business front-page style or rule body changed unexpectedly: %s", document)
	}
}

func technicalExportBodyXML(t *testing.T, bytesValue []byte) string {
	t.Helper()
	parts, err := zip.NewReader(bytes.NewReader(bytesValue), int64(len(bytesValue)))
	if err != nil {
		t.Fatal(err)
	}
	part, err := parts.Open("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer part.Close()
	data, err := io.ReadAll(part)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
