package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/http/middleware"
	"milobid-web/internal/service"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/document"
	"milobid-web/internal/service/export"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/store"
)

func TestDeliveryFieldRoundTripWord(t *testing.T) {
	helper := os.Getenv("OPENXML_BINARY")
	if helper == "" {
		t.Skip("requires OpenXmlHelper")
	}
	f := newRejectionRouteFixture(t)
	ctx := t.Context()
	log := slog.Default()
	fs, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(f.pool, fs, log)
	word, err := openxml.NewClient(ctx, openxml.Config{Binary: helper, PoolSize: 1}, log)
	if err != nil {
		t.Fatal(err)
	}
	defer word.Close()
	plan := service.NewTechnicalPlanService(f.pool, assets, log)
	docs := document.NewService(f.pool, plan, log)
	tenant, pid := f.tenant.String(), f.project.String()
	d, err := docs.Create(ctx, tenant, pid, "", document.CreateRequest{DocType: document.DocTypeTechnicalPlan, Name: "交付联调"})
	if err != nil {
		t.Fatal(err)
	}
	did := d.Document.ID
	tasks := map[string]any{}
	for _, k := range []string{"projectOverview", "projectInfo", "partAInfo", "deliveryAndServiceRequirements", "responseFileRequirements", "techRequirements", "businessScoring", "discardedBids"} {
		tasks[k] = map[string]string{"status": "success", "content": "验收依据"}
	}
	extra, _ := json.Marshal(map[string]any{"bidAnalysisTasks": tasks, "projectFoundation": map[string]any{"": map[string]string{"facts": "项目名称：验收道路"}}})
	f.exec(t, `UPDATE technical_plan_meta SET tender_markdown_path='test.md',extra=extra||$2::jsonb WHERE project_id=$1`, pid, extra)
	state, err := plan.LoadState(ctx, tenant, pid)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE technical_plan_meta SET extra=jsonb_set(extra,'{projectFoundation,"",confirmedRevision}',to_jsonb($2::text)) WHERE project_id=$1`, pid, state.ProjectFoundation.Revision)
	node := uuid.NewString()
	f.exec(t, `INSERT INTO technical_plan_outline_nodes(node_id,project_id,tenant_id,document_id,level,sort_order,title,content_mode,content) VALUES($1,$2,$3,$4,1,1,'施工部署','ai-generate',$5)`, node, pid, tenant, did, openxml.RestrictedBodyPrefix+"<p>项目名称：待填写</p><p>施工组织安排。</p>")
	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, tenant)
			c.Set(middleware.CtxProject, pid)
			c.Set(middleware.CtxUserID, f.user.String())
			return next(c)
		}
	})
	g := e.Group("/api")
	NewTechnicalPlan(plan, nil).Register(g)
	NewExport(export.NewService(word, assets, t.TempDir(), log), plan, store.New(f.pool)).Register(g)
	call := func(path string, data any, result any) {
		t.Helper()
		buf, _ := json.Marshal(data)
		req := httptest.NewRequest("POST", "/api/"+path, strings.NewReader(string(buf)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		var res struct {
			OK   bool
			Data json.RawMessage
		}
		if json.Unmarshal(rec.Body.Bytes(), &res) != nil || !res.OK || json.Unmarshal(res.Data, result) != nil {
			t.Fatalf("%s: %.700s", path, rec.Body.String())
		}
	}
	review := func() service.DeliveryCheck {
		t.Helper()
		var c service.DeliveryCheck
		call("technical-plan/review-delivery", map[string]string{"documentId": did}, &c)
		return c
	}
	build := func() service.DeliveryCheck {
		t.Helper()
		var r wordExportResponse
		call("export/word", map[string]any{"source": "technical-plan", "checkOnly": true}, &r)
		c := review()
		if c.Stale || c.AssetID == "" || c.AssetID != r.AssetID || !c.FieldsScanned {
			t.Fatalf("invalid export: %+v %+v", r, c)
		}
		return c
	}
	first := build()
	if len(first.Fields) != 1 || first.Fields[0].WordLocation == "" || first.Final {
		t.Fatal(first)
	}
	req := service.FieldRequest{Document: did, Field: first.Fields[0].ID}
	var choices struct{ Choices []service.FieldChoice }
	call("technical-plan/delivery-field", req, &choices)
	if len(choices.Choices) == 0 || choices.Choices[0].Value != "验收道路" {
		t.Fatal(choices)
	}
	req.Confirm = true
	req.Value = choices.Choices[0].Value
	call("technical-plan/delivery-field", req, &state)
	if !review().Stale {
		t.Fatal("edit must invalidate previous asset")
	}
	next := build()
	if next.AssetID == first.AssetID || len(next.Fields) != 0 || len(next.Blockers) > 0 {
		t.Fatal(next)
	}
	r, _, err := assets.GetByID(ctx, tenant, next.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(r)
	r.Close()
	if err != nil || !strings.Contains(technicalExportBodyXML(t, data), "验收道路") {
		t.Fatal("written source missing from regenerated docx", err)
	}
	ids := []string{"layout"}
	for i := range next.Warnings {
		ids = append(ids, fmt.Sprintf("warning%d", i))
	}
	var final service.DeliveryCheck
	call("technical-plan/review-delivery", map[string]any{"documentId": did, "confirmAsset": next.AssetID, "verified": ids}, &final)
	if !final.Final || !review().Final {
		t.Fatal(final)
	}
	f.exec(t, `UPDATE technical_plan_outline_nodes SET content=content||' ' WHERE node_id=$1`, node)
	if changed := review(); !changed.Stale || changed.Final {
		t.Fatal(changed)
	}
}
