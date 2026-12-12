package handler

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"milobid-web/internal/http/middleware"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/commercial"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/store"
)

func TestQualityTaskMetadata(t *testing.T) {
	fix := &consistencyFix{Keys: []string{"high-工期-0"}, Subjects: []string{"工期"}, Batch: true}
	if !fix.valid() || (&consistencyFix{Keys: fix.Keys}).valid() {
		t.Fatal("invalid consistency fix validation")
	}
	for _, status := range []string{"running", "error", "success"} {
		task := documentAdjustmentTask("task", status, "adjusting", 10, "调整", documentAdjustmentRequest{Fix: fix}, nil, nil, nil)
		if task["consistencyFix"] != fix {
			t.Fatalf("missing fix metadata on %s", status)
		}
	}
}

func TestDeliveryProjectChecks(t *testing.T) {
	f := newRejectionRouteFixture(t)
	ctx := t.Context()
	fs, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := artifact.NewService(f.pool, fs, slog.Default())
	assets := NewAsset(svc)
	assets.SetCommercial(commercial.NewService(f.pool, nil, nil, svc, "", "", nil))
	b := NewBlind(store.New(f.pool), nil, f.handler.uploads, t.TempDir())
	assets.BindChecks(b, f.handler)
	makeFile := func(project uuid.UUID, text string) string {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		file, err := z.Create("word/document.xml")
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(file, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>%s</w:t></w:r></w:p></w:body></w:document>`, text)
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		asset, err := svc.Put(ctx, artifact.PutRequest{Scope: storage.Scope{TenantID: f.tenant.String(), ProjectID: project.String()}, OwnerID: f.user.String(), Name: "技术标.docx", Kind: artifact.KindExport, Source: "export", MimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", Content: &buf, Size: int64(buf.Len())})
		if err != nil {
			t.Fatal(err)
		}
		return asset.ID
	}
	id := makeFile(f.project, "第一版本施工方案")
	id2 := makeFile(f.project, "第二版本商务资料")
	blindImport := func(id string) (blindWorkspaceView, error) {
		req := httptest.NewRequest("POST", "/blind-check/import-file", strings.NewReader(`{"assetId":"`+id+`"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c := f.app.NewContext(req, rec)
		c.Set(middleware.CtxTenantID, f.tenant.String())
		c.Set(middleware.CtxProject, f.project.String())
		c.Set(middleware.CtxUserID, f.user.String())
		var res struct{ Data blindWorkspaceView }
		if err := b.ImportFile(c); err != nil {
			return res.Data, err
		}
		return res.Data, json.Unmarshal(rec.Body.Bytes(), &res)
	}
	state, err := blindImport(id)
	if err != nil || state.File == nil || state.File.AssetID != id {
		t.Fatalf("blind import: %v %+v", err, state.File)
	}
	f.post(t, "import-document", fmt.Sprintf(`{"role":"bid","assetIds":["%s","%s"]}`, id, id2), 200, nil)
	docs := f.state(t).BidDocuments
	if len(docs) != 2 || docs[0].AssetID != id || docs[1].AssetID != id2 || !strings.Contains(docs[1].Content, "商务资料") {
		t.Fatalf("unexpected files: %+v", docs)
	}
	f.post(t, "import-document", fmt.Sprintf(`{"role":"bid","assetIds":["%s"],"replaceBids":true}`, id2), 200, nil)
	if docs := f.state(t).BidDocuments; len(docs) != 1 || docs[0].AssetID != id2 {
		t.Fatalf("previous file leaked into new check: %+v", docs)
	}
	f.post(t, "start-check", fmt.Sprintf(`{"expectedAssets":["%s"],"runOptions":{"rejectionCheck":true}}`, id), 400, nil)
	other := uuid.New()
	f.exec(t, "INSERT INTO projects(id,tenant_id,name) VALUES($1,$2,'other')", other, f.tenant)
	foreign := makeFile(other, "其他项目")
	if _, err := blindImport(foreign); err == nil {
		t.Fatal("foreign project file accepted")
	}
	f.post(t, "import-document", fmt.Sprintf(`{"role":"bid","assetIds":["%s"]}`, foreign), 400, nil)
	f.exec(t, "INSERT INTO tenant_commercial_config(tenant_id,require_unlock_pay) VALUES($1,true) ON CONFLICT(tenant_id) DO UPDATE SET require_unlock_pay=true", f.tenant)
	if _, err := blindImport(id); err == nil {
		t.Fatal("locked file accepted")
	}
	f.post(t, "import-document", fmt.Sprintf(`{"role":"bid","assetIds":["%s"]}`, id), 409, nil)
}

func TestQualityTaskStatus(t *testing.T) {
	f := newRejectionRouteFixture(t)
	f.exec(t, `INSERT INTO technical_plan_meta(tenant_id,project_id,extra) VALUES ($1,$2,'{"bidDocumentAdjustmentTask":{"task_id":"a","type":"bid-document-adjustment","status":"running","message":"修复","progress":10,"consistencyFix":{"batch":true}}}')`, f.tenant, f.project)
	f.exec(t, `INSERT INTO rejection_checks(tenant_id,project_id,extraction_status,extraction_progress) VALUES ($1,$2,'running',17)`, f.tenant, f.project)
	f.exec(t, `INSERT INTO bid_evaluations(tenant_id,project_id,status) VALUES ($1,$2,'success')`, f.tenant, f.project)
	items, err := f.handler.planSvc.ProjectTaskStatuses(t.Context(), f.tenant.String(), f.project.String(), false)
	if err != nil || len(items) != 2 {
		t.Fatalf("active tasks: %+v %v", items, err)
	}
	for _, item := range items {
		if item.ID == "a" && (item.Fix != "batch" || item.Message != "修复" || item.Progress == nil || *item.Progress != 10) {
			t.Fatalf("bad progress %+v", item)
		}
	}
	history, err := f.handler.planSvc.ProjectTaskStatuses(t.Context(), f.tenant.String(), f.project.String(), true)
	if err != nil || len(history) != 1 || history[0].Type != "ai-evaluation" {
		t.Fatalf("history: %+v %v", history, err)
	}
}
