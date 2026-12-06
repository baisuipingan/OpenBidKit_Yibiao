package handler

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	contentrun "github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/agent/outline"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/secret"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/taskrun"
	"github.com/patrick/yibiao-web/internal/service/workspace"
)

func TestContentCompilesRulePages(t *testing.T) {
	dsn, binary := os.Getenv("YIBIAO_CONTENT_TEST_DATABASE_URL"), os.Getenv("OPENXML_BINARY")
	if dsn == "" || binary == "" {
		t.Skip("set YIBIAO_CONTENT_TEST_DATABASE_URL and OPENXML_BINARY to run the isolated PostgreSQL and Word fixture")
	}
	for _, scenario := range []struct {
		name                            string
		mixed, pause, failure, rendered bool
	}{
		{name: "mixed technical completes before rule", mixed: true},
		{name: "mixed pause and resume before technical completes", mixed: true, pause: true},
		{name: "business only rule completes before review"},
		{name: "business only rule failure permits independent retry", failure: true},
		{name: "business only pause preserves rendered draft", pause: true, rendered: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			testContentRulePages(t, dsn, binary, scenario.mixed, scenario.pause, scenario.failure, scenario.rendered)
		})
	}
}

func testContentRulePages(t *testing.T, dsn, binary string, mixed, pause, failure, rendered bool) {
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
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug, name) VALUES ($1, 'rule fixture') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id, name) VALUES ($1, 'rule fixture') RETURNING id", tenant).Scan(&project); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	backend, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, backend, logger)
	plan := service.NewTechnicalPlanService(pool, assets, logger)
	client, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 2}, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	source := filepath.Join(t.TempDir(), "测试招标文件.docx")
	if err := os.WriteFile(source, rulePageTenderFixture(t), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.ImportTender(ctx, tenant, project, "", []string{source}); err != nil {
		t.Fatal(err)
	}
	businessID, ruleID, technicalID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	nodes := []*outline.Node{{ID: businessID, Title: "商务承诺", ContentMode: "manual-fill"},
		{ID: ruleID, Title: "条款响应表", ContentMode: "rule-page", RuleBasis: "business"}}
	if mixed {
		nodes = append(nodes, &outline.Node{ID: technicalID, Title: "技术保障", ContentMode: "ai-generate"})
	}
	if err := plan.SaveOutline(ctx, tenant, project, nodes, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := plan.ExtractBusinessTemplate(ctx, client, tenant, project, "", nil); err != nil {
		t.Fatal(err)
	}
	scoring := map[string]any{
		"scoringCriteria":       map[string]string{"status": "success", "content": "## 技术评分\n技术排除标记\n## 商务评分\n商务选用标记\n## 价格评分\n价格排除标记"},
		"technicalRequirements": map[string]string{"status": "success", "content": "技术要求排除标记"},
		"contractTerms":         map[string]string{"status": "success", "content": "原始分析排除标记"},
	}
	scoring["businessScoring"] = scoring["scoringCriteria"]
	scoringJSON, err := json.Marshal(scoring)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE technical_plan_meta SET extra=jsonb_set(extra, '{bidAnalysisTasks}', $3::jsonb)
WHERE tenant_id=$1 AND project_id=$2`, tenant, project, scoringJSON); err != nil {
		t.Fatal(err)
	}
	planState := func() *service.PlanState {
		t.Helper()
		st, err := plan.LoadState(ctx, tenant, project)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	input, err := plan.PrepareRulePage(ctx, tenant, project, planState())
	if err != nil || len(input.Tables) != 1 {
		t.Fatalf("expected one rule table in prepared fixture: %+v %v", input, err)
	}
	column, quoteColumn := -1, -1
	for i, cell := range input.Tables[0].Rows[1].Cells {
		if len(cell.Rule) > 0 {
			header := input.Tables[0].Rows[0].Cells[i].Text
			switch {
			case strings.Contains(header, "响应"):
				column = cell.Column
			case strings.Contains(header, "报价"):
				quoteColumn = cell.Column
			}
		}
	}
	if column < 0 || quoteColumn < 0 {
		t.Fatalf("missing rule fields: %+v", input.Tables)
	}
	tableResult := fmt.Sprintf(`{"tables":[{"id":"T1","rows":[{"from":1},{"from":2,"cells":[{"column":%d,"value":"依据现场验收，见 {{页码:1}}"},{"column":%d,"value":"999321.88 元"}]}]}]}`, column, quoteColumn)
	review, err := plan.BusinessFillReview(ctx, tenant, project)
	if err != nil {
		t.Fatal(err)
	}
	units := review["units"].([]map[string]any)
	if len(units) != 1 {
		t.Fatalf("unexpected review values: %+v", units)
	}
	confirmedValue := "已确认的测试项目"
	var lock sync.Mutex
	var addresses = make(map[string]string)
	finishTechnical := make(chan struct{}, 2)
	modelRequests := make(chan struct{}, 8)
	modelAnswer := make(chan string, 8)
	fixtureDone := make(chan struct{})
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, req)
			return
		}
		var body struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || len(body.Messages) != 1 {
			t.Error("model did not receive the compiled rule-page input")
		} else {
			prompt := body.Messages[0].Content
			if !strings.Contains(prompt, "编制投标文件中的规则清单表") || !strings.Contains(prompt, "商务选用标记") ||
				!strings.Contains(prompt, `"T1":{"references":["business_scoring"]}`) ||
				strings.Contains(prompt, "排除标记") || strings.Contains(prompt, `"bid_analysis"`) {
				t.Errorf("unexpected scoring references: %s", prompt)
			}
		}
		modelRequests <- struct{}{}
		select {
		case result := <-modelAnswer:
			w.Header().Set("Content-Type", "application/json")
			if result == "fail" {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":{"message":"fixture bad request"}}`)
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": result}}}})
			}
		case <-req.Context().Done():
		case <-fixtureDone:
		}
	}))
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/events") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"ready\"}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-finishTechnical:
				lock.Lock()
				dir := addresses[strings.Split(req.URL.Path, "/")[2]]
				lock.Unlock()
				manifestPath := filepath.Join(dir, contentrun.ManifestFile)
				raw, err := os.ReadFile(manifestPath)
				var manifest contentrun.Manifest
				if err != nil || json.Unmarshal(raw, &manifest) != nil || len(manifest.Generated) != 1 {
					t.Error("missing technical manifest")
					return
				}
				manifest.Generated[0].Status = "done"
				body := "<p>" + strings.Repeat("技术保障的已完成正文。", 7) + "</p>"
				if err := os.MkdirAll(filepath.Join(dir, contentrun.SectionsDir), 0700); err != nil {
					t.Error(err)
					return
				}
				if err := os.WriteFile(filepath.Join(dir, contentrun.SectionsDir, manifest.Generated[0].File), []byte(body), 0600); err != nil {
					t.Error(err)
				}
				raw, _ = json.Marshal(manifest)
				if err := os.WriteFile(manifestPath, raw, 0600); err != nil {
					t.Error(err)
				}
				fmt.Fprint(w, "data: {\"type\":\"task_end\",\"status\":\"success\"}\n\n")
				w.(http.Flusher).Flush()
			case <-req.Context().Done():
			case <-fixtureDone:
			}
			return
		}
		result := map[string]any{}
		if req.URL.Path == "/sessions" {
			var input agent.CreateSessionRequest
			if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			sessionID := uuid.NewString()
			lock.Lock()
			addresses[sessionID] = input.WorkspaceDir
			lock.Unlock()
			result["sessionId"] = sessionID
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": result})
	}))
	defer func() {
		close(fixtureDone)
		sidecar.Close()
		modelServer.Close()
	}()

	settingsSvc := settings.NewService(pool, secret.PlainCipher{}, "", logger)
	if err := settingsSvc.SaveText(ctx, tenant, settings.SaveTextRequest{
		BaseURL: modelServer.URL + "/v1", Model: "rule-fixture", APIKey: "non-secret-test-key",
	}); err != nil {
		t.Fatal(err)
	}
	work, err := workspace.NewManager(t.TempDir(), logger)
	if err != nil {
		t.Fatal(err)
	}
	agentSvc := agent.NewService(agent.NewClient(sidecar.URL, ""), work, logger)
	runSvc := taskrun.NewService(pool, logger)
	agentSvc.SetTaskRunRecorder(testContentRunRecorder{runSvc})
	// This sidecar fixture owns completion and does not execute stage callbacks.
	agentSvc.SetStageCallbackURL(sidecar.URL + AgentStageValidationPath)
	runner := contentrun.NewRunner(agentSvc, assets, logger)
	bus := events.NewBus()
	eventsID, eventsChan := bus.Subscribe(ctx, events.Scope{TenantID: tenant, ProjectID: project}, []string{"task"})
	defer bus.Unsubscribe(eventsID)
	tasks := NewTask(plan, nil, nil, runner, nil, settingsSvc, assets, bus)
	tasks.SetTextAgent(agentSvc)
	tasks.SetRulePageWord(client)
	body := NewContent(runner, plan, settingsSvc, assets, bus)
	body.SetRulePageTasks(tasks)
	body.SetBusinessWord(client)
	body.SetActiveTracker(tasks)
	body.SetTaskRunLister(runSvc)
	runner.SetOnContentDone(func(ctx context.Context, tenant, project, contentID string, agentErr, saveErr error, _ *contentrun.OriginalRestorationStats) (func(), error) {
		written, err := plan.SyncContentFromArtifacts(ctx, tenant, project, contentID, assets, logger)
		if agentErr != nil || saveErr != nil || err != nil || written != 1 {
			t.Errorf("technical generation output: %d %v %v %v", written, agentErr, saveErr, err)
		}
		return func() {
			if state, err := plan.LoadState(t.Context(), tenant, project); err == nil {
				body.publishRulePageParentState(bidScopeKey{tenant, project}, "", state)
			}
		}, err
	})
	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, tenant)
			c.Set(middleware.CtxProject, project)
			return next(c)
		}
	})
	api := e.Group("/api")
	tasks.Register(api)
	body.Register(api)
	call := func(path string, input any) map[string]any {
		t.Helper()
		payload, _ := json.Marshal(input)
		req := httptest.NewRequest(http.MethodPost, "/api"+path, bytes.NewReader(payload))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		response := httptest.NewRecorder()
		e.ServeHTTP(response, req)
		var envelope struct {
			OK   bool
			Data map[string]any
		}
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil || !envelope.OK {
			t.Fatalf("%s returned %d %s", path, response.Code, response.Body)
		}
		return envelope.Data
	}
	awaitModel := func() {
		t.Helper()
		select {
		case <-modelRequests:
		case <-time.After(5 * time.Second):
			t.Fatal("did not initiate rule-page model request")
		}
	}
	waitFor := func(parent, rule string) *service.PlanState {
		t.Helper()
		until := time.Now().Add(10 * time.Second)
		for {
			state := planState()
			if state.ContentGenerationTask["status"] == parent && state.RulePageCompileTask["status"] == rule {
				return state
			}
			if time.Now().After(until) {
				t.Fatalf("wanted parent=%s rule=%s; state=%+v %+v", parent, rule, state.ContentGenerationTask, state.RulePageCompileTask)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	start := call("/content/generate", map[string]any{"disableImages": true, "targetWordsPerSection": 40})
	contentID := start["taskId"].(string)
	awaitModel()
	running := waitFor("running", "running")
	ruleTaskID := running.RulePageCompileTask["task_id"]
	if pause {
		call("/tasks/pause-content-generation", map[string]any{})
		st := waitFor("paused", "paused")
		if st.RulePageCompileTask["task_id"] != ruleTaskID {
			t.Fatal("rule task identity changed on pause")
		}
		if rendered {
			// Recreate the committed model result and the running Word phase that
			// a stopped process would leave in PostgreSQL.
			run := *st.RulePageRun
			run.Status, run.Phase = "running", "rendering"
			run.Tables, err = businesstemplate.ReadRuleTableFills(tableResult, input.Tables, input.Outline)
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.SaveRulePageRun(ctx, tenant, project, run.TaskID, "paused", run); err != nil {
				t.Fatal(err)
			}
			if err := plan.RecoverRulePageRuns(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	if pause {
		point := call("/tasks/resume-content-generation", map[string]any{"taskId": contentID})
		if point["taskId"] != contentID {
			t.Fatalf("parent identity changed: %+v", point)
		}
		if !rendered {
			awaitModel()
			if st := waitFor("running", "running"); st.RulePageCompileTask["task_id"] != ruleTaskID {
				t.Fatal("rule task identity changed on resume")
			}
		}
	}
	confirm := func() {
		call("/tasks/confirm-business-fill-review", map[string]any{"taskId": contentID,
			"values": []map[string]any{{"key": units[0]["key"], "value": confirmedValue}}})
	}
	if mixed {
		finishTechnical <- struct{}{}
		until := time.Now().Add(8 * time.Second)
		for planState().ContentTechnicalStatus != "success" && time.Now().Before(until) {
			time.Sleep(20 * time.Millisecond)
		}
		if planState().ContentTechnicalStatus != "success" {
			t.Fatal("technical task did not finish while the rule model was pending")
		}
		confirm()
		waitFor("running", "running")
		modelAnswer <- tableResult
	} else if failure {
		modelAnswer <- fmt.Sprintf(`{"tables":[{"id":"T1","rows":[{"from":2,"cells":[{"column":%d,"value":"999321.88 元"}]}]}]}`, quoteColumn)
		awaitModel()
		modelAnswer <- "fail"
		waitFor("running", "error")
		confirm()
		waitFor("success", "error")
		manual := call("/tasks/start-rule-page-compile", map[string]any{})
		if manual["taskId"] == ruleTaskID {
			t.Fatal("manual compile should start an independent task")
		}
		awaitModel()
		modelAnswer <- tableResult
	} else {
		if !rendered {
			modelAnswer <- tableResult
		}
		waitFor("running", "success")
		if rendered {
			select {
			case <-modelRequests:
				t.Fatal("resuming a rendered checkpoint called the model again")
			default:
			}
		}
		confirm()
	}
	final := waitFor("success", "success")
	if final.RulePageRun == nil || len(final.RulePageRun.Tables) != 0 {
		t.Fatal("successful task retained private draft")
	}
	if tasks.HasRunning(contentID) {
		// The final snapshot and the live status are published separately.
		until := time.Now().Add(2 * time.Second)
		for tasks.HasRunning(contentID) && time.Now().Before(until) {
			time.Sleep(10 * time.Millisecond)
		}
		if tasks.HasRunning(contentID) {
			t.Fatal("parent task is still active")
		}
	}
	ruleWord, err := plan.PreviewBusinessChapter(ctx, client, tenant, project, ruleID)
	ruleXML := rulePageWordXML(t, ruleWord)
	if err != nil || !strings.Contains(ruleXML, "依据现场验收") || !strings.Contains(ruleXML, "商务承诺") ||
		!strings.Contains(ruleXML, "【待填写：报价金额由投标人填写】") || strings.Contains(ruleXML, "999321.88") {
		t.Fatalf("expected rendered rule value, page-reference title and manual quotation, err=%v XML=%s", err, ruleXML)
	}
	businessWord, err := plan.PreviewBusinessChapter(ctx, client, tenant, project, businessID)
	if err != nil || !strings.Contains(rulePageWordXML(t, businessWord), confirmedValue) {
		t.Fatalf("business confirmation was overwritten: %v", err)
	}
	var sawRule, sawParent bool
	drainEvents := true
	for drainEvents {
		select {
		case ev := <-eventsChan:
			var payload struct{ Task map[string]any }
			_ = json.Unmarshal(ev.Data, &payload)
			sawRule = sawRule || (payload.Task["type"] == service.RulePageTaskType && payload.Task["status"] == "success")
			sawParent = sawParent || (payload.Task["task_id"] == contentID && payload.Task["status"] == "success")
		default:
			drainEvents = false
		}
	}
	if !sawRule || !sawParent {
		t.Fatal("missing rule or parent completion event")
	}
	if rendered {
		if err := plan.ResetDocumentContent(ctx, tenant, project); err != nil {
			t.Fatal(err)
		}
		state := planState()
		if state.RulePageRun != nil || state.ContentGenerationRuntime["rule_page"] != nil || state.ContentGenerationRuntime["business_fill"] != nil {
			t.Fatalf("reset retained completed rule or business state: %+v", state.ContentGenerationRuntime)
		}
		if state.BusinessTemplateBaseID != input.BaseID() {
			t.Fatal("reset did not preserve the blank Word template")
		}
		blank, err := plan.PreviewBusinessChapter(ctx, client, tenant, project, businessID)
		if err != nil || strings.Contains(rulePageWordXML(t, blank), confirmedValue) {
			t.Fatalf("confirmed field remained in the reset Word: %v", err)
		}
	}
}

func rulePageWordXML(t *testing.T, data []byte) string {
	t.Helper()
	if len(data) == 0 {
		return ""
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	stream, err := archive.Open("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	raw, err := io.ReadAll(stream)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func rulePageTenderFixture(t *testing.T) []byte {
	t.Helper()
	const wp = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	parts := map[string]string{
		"[Content_Types].xml":          `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/></Types>`,
		"_rels/.rels":                  `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/_rels/document.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`,
		"word/styles.xml":              `<w:styles xmlns:w="` + wp + `"><w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:pPr><w:outlineLvl w:val="0"/></w:pPr></w:style></w:styles>`,
		"word/document.xml": `<w:document xmlns:w="` + wp + `"><w:body>
<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>商务承诺</w:t></w:r></w:p>
<w:p><w:r><w:t>项目名称：________</w:t></w:r></w:p>
<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>条款响应表</w:t></w:r></w:p>
<w:tbl><w:tblGrid><w:gridCol w:w="3000"/><w:gridCol w:w="4000"/><w:gridCol w:w="2000"/></w:tblGrid>
<w:tr><w:tc><w:p><w:r><w:t>采购要求</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>响应情况</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>报价金额（元）</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p><w:r><w:t>须现场验收</w:t></w:r></w:p></w:tc><w:tc><w:p/></w:tc><w:tc><w:p/></w:tc></w:tr>
</w:tbl><w:sectPr/></w:body></w:document>`,
	}
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for name, contents := range parts {
		file, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, contents); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
