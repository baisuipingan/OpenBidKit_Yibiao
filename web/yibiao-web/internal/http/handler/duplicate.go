package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/duplicate"
	"github.com/patrick/yibiao-web/internal/service/upload"
	"github.com/patrick/yibiao-web/internal/service/xlsx"
	"github.com/patrick/yibiao-web/internal/store"
)

// Duplicate 处理标书查重接口。
type Duplicate struct {
	q       *store.Queries
	svc     *duplicate.Service
	uploads *upload.Service
	assets  *artifact.Service
	pool    *pgxpool.Pool
	running sync.Map
}

// NewDuplicate 创建 handler。
func NewDuplicate(pool *pgxpool.Pool, svc *duplicate.Service, uploads *upload.Service, assets *artifact.Service) *Duplicate {
	return &Duplicate{q: store.New(pool), pool: pool, svc: svc, uploads: uploads, assets: assets}
}

// Register 注册路由。
func (h *Duplicate) Register(g *echo.Group) {
	g.POST("/duplicate-check/load-state", h.LoadState)
	g.POST("/duplicate-check/save-files", h.SaveFiles)
	g.POST("/duplicate-check/save-ui-state", h.SaveUIState)
	g.POST("/duplicate-check/clear", h.Clear)
	g.POST("/duplicate-check/export-excel", h.ExportExcel)
	// 在进入结果页后开始分析。
	g.POST("/duplicate-check/analyze", h.Analyze)
}

// workspaceState 查重工作区状态（对齐前端 DuplicateCheckWorkspaceState）。
type workspaceState struct {
	TenderFile        *fileSelection  `json:"tenderFile"`
	TenderFiles       []fileSelection `json:"tenderFiles"`
	BidFiles          []fileSelection `json:"bidFiles"`
	Step              string          `json:"step"`
	ActiveAnalysisTab string          `json:"activeAnalysisTab"`
	AnalysisTask      map[string]any  `json:"analysisTask,omitempty"`
	Signature         string          `json:"signature,omitempty"`
	MetadataAnalysis  map[string]any  `json:"metadataAnalysis,omitempty"`
	OutlineAnalysis   map[string]any  `json:"outlineAnalysis,omitempty"`
	ContentAnalysis   map[string]any  `json:"contentAnalysis,omitempty"`
	ImageAnalysis     map[string]any  `json:"imageAnalysis,omitempty"`
}

// LoadState 返回查重工作区状态。
func (h *Duplicate) LoadState(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	ctx := c.Request().Context()

	check, err := h.q.GetDuplicateCheck(ctx, store.GetDuplicateCheckParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if err != nil {
		// 没有工作区 → 返回空状态（前端会展示上传界面）
		return httpx.OK(c, workspaceState{
			TenderFiles:       []fileSelection{},
			BidFiles:          []fileSelection{},
			Step:              "upload",
			ActiveAnalysisTab: "metadata",
		})
	}

	files, err := h.loadFiles(ctx, check)
	if err != nil {
		return httpx.Internal(err)
	}
	state := workspaceState{
		TenderFiles:       files.TenderFiles,
		BidFiles:          files.BidFiles,
		Step:              check.Step,
		ActiveAnalysisTab: check.ActiveTab,
		Signature:         files.Signature,
	}
	if run, ok := h.running.Load(projectID); ok {
		state.AnalysisTask, _ = run.(map[string]any)
	}
	if len(state.TenderFiles) > 0 {
		f := state.TenderFiles[0]
		state.TenderFile = &f
	}

	// 读四个维度的分析结果
	analyses, err := h.q.ListDuplicateAnalyses(ctx, check.ID)
	if err == nil {
		for _, a := range analyses {
			view := toAnalysisView(a, files.Signature)
			switch a.Dimension {
			case duplicate.DimMetadata:
				state.MetadataAnalysis = view
			case duplicate.DimOutline:
				state.OutlineAnalysis = view
			case duplicate.DimContent:
				state.ContentAnalysis = view
			case duplicate.DimImage:
				state.ImageAnalysis = view
			}
		}
	}

	return httpx.OK(c, state)
}

// SaveFiles stores the selected sources and invalidates analysis for a changed file set.
func (h *Duplicate) SaveFiles(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	var req fileSelections
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if _, loaded := h.running.LoadOrStore(projectID, nil); loaded {
		return httpx.Conflict("TASK_RUNNING", "标书查重分析正在运行")
	}
	defer h.running.Delete(projectID)
	ctx := c.Request().Context()
	scope := store.GetDuplicateCheckParams{TenantID: tenantID, ProjectID: projectID}
	check, err := h.q.GetDuplicateCheck(ctx, scope)
	if err != nil && err != pgx.ErrNoRows {
		return httpx.Internal(err)
	}
	existing := fileSelections{}
	if err == nil {
		existing, err = h.loadFiles(ctx, check)
		if err != nil {
			return httpx.Internal(err)
		}
	}
	owner := requestUploadOwner(c)
	if err := h.persistFiles(ctx, owner, projectID, &req, existing); err != nil {
		return httpx.Fail(c, "SAVE_FILES_FAILED", err.Error())
	}
	if err := h.updateFiles(ctx, scope, req, existing); err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(c, map[string]any{"success": true})
}

// SaveUIState 保存界面状态（步骤/页签）。
func (h *Duplicate) SaveUIState(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	var req struct {
		Step              string `json:"step"`
		ActiveAnalysisTab string `json:"activeAnalysisTab"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	ctx := c.Request().Context()
	check, err := h.q.GetDuplicateCheck(ctx, store.GetDuplicateCheckParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if err != nil {
		// 没工作区就算了（UI 状态不值得报错）
		return httpx.OK(c, map[string]any{"success": true})
	}

	step := req.Step
	if step == "" {
		step = check.Step
	}
	tab := req.ActiveAnalysisTab
	if tab == "" {
		tab = check.ActiveTab
	}

	if err := h.q.UpdateDuplicateCheckUI(ctx, store.UpdateDuplicateCheckUIParams{
		TenantID: tenantID, ProjectID: projectID,
		Step: step, ActiveTab: tab,
	}); err != nil {
		return httpx.Internal(err)
	}

	return httpx.OK(c, map[string]any{"success": true})
}

// Clear 清空查重工作区。
func (h *Duplicate) Clear(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	if _, loaded := h.running.LoadOrStore(projectID, nil); loaded {
		return httpx.Conflict("TASK_RUNNING", "标书查重分析正在运行")
	}
	defer h.running.Delete(projectID)
	if err := h.q.DeleteDuplicateCheck(c.Request().Context(), store.DeleteDuplicateCheckParams{
		TenantID: tenantID, ProjectID: projectID,
	}); err != nil {
		return httpx.Internal(err)
	}

	return httpx.OK(c, map[string]any{"success": true, "message": "已清空"})
}

// Analyze starts analysis of the current saved documents.
func (h *Duplicate) Analyze(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	var req struct {
		Signature string `json:"signature"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	task := map[string]any{"task_id": uuid.NewString(), "type": "duplicate-analysis", "status": "running", "progress": 0,
		"logs": []string{"开始处理文件"}, "started_at": now, "updated_at": now}
	if _, loaded := h.running.LoadOrStore(projectID, task); loaded {
		return httpx.Conflict("TASK_RUNNING", "标书查重分析正在运行")
	}
	begun := false
	defer func() {
		if !begun {
			h.running.Delete(projectID)
		}
	}()

	ctx := c.Request().Context()
	check, err := h.q.GetDuplicateCheck(ctx, store.GetDuplicateCheckParams{TenantID: tenantID, ProjectID: projectID})
	if err != nil {
		return httpx.NotFound("请先选择投标文件")
	}
	files, err := h.loadFiles(ctx, check)
	if err != nil {
		return httpx.Internal(err)
	}
	if len(files.BidFiles) == 0 {
		return httpx.BadRequest("请先选择投标文件")
	}
	if req.Signature != "" && req.Signature != files.Signature {
		return httpx.Conflict("FILES_CHANGED", "文件清单已变更，请重新加载")
	}
	if err := h.q.UpdateDuplicateCheckUI(ctx, store.UpdateDuplicateCheckUIParams{
		TenantID: tenantID, ProjectID: projectID, Step: "analysis", ActiveTab: check.ActiveTab,
	}); err != nil {
		return httpx.Internal(err)
	}
	begun = true
	go func() {
		defer h.running.Delete(projectID)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := h.analyzeDocuments(ctx, check, files); err != nil {
			slog.Warn("查重分析失败", "project", projectID, "error", err)
			failureCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			h.recordFailure(failureCtx, check.ID, err)
		}
	}()
	return httpx.OK(c, map[string]any{"success": true, "message": "已开始分析"})
}

// ExportExcel returns the current persisted analysis as an Excel workbook.
func (h *Duplicate) ExportExcel(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	var req struct {
		Signature string `json:"signature"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if _, loaded := h.running.LoadOrStore(projectID, nil); loaded {
		return httpx.Conflict("TASK_RUNNING", "查重正在运行，请稍后导出")
	}
	defer h.running.Delete(projectID)
	ctx := c.Request().Context()
	check, err := h.q.GetDuplicateCheck(ctx, store.GetDuplicateCheckParams{TenantID: tenantID, ProjectID: projectID})
	if err != nil {
		return httpx.NotFound("查重工作区不存在")
	}
	files, err := h.loadFiles(ctx, check)
	if err != nil {
		return httpx.Internal(err)
	}
	if req.Signature != "" && req.Signature != files.Signature {
		return httpx.Conflict("FILES_CHANGED", "文件清单已变更，请重新加载")
	}
	results, err := h.q.ListDuplicateAnalyses(ctx, check.ID)
	if err != nil {
		return httpx.Internal(err)
	}
	exportable := false
	for _, result := range results {
		if result.Status == duplicate.StatusSuccess {
			exportable = true
			break
		}
	}
	if !exportable {
		return httpx.Fail(c, "NO_RESULTS", "没有可导出的当前查重结果")
	}
	sheets, err := h.reportSheets(ctx, check.ID, files, results)
	if err != nil {
		return httpx.Internal(err)
	}
	var workbook bytes.Buffer
	if err := xlsx.Write(&workbook, sheets); err != nil {
		return httpx.Internal(err)
	}
	c.Response().Header().Set("Content-Disposition", `attachment; filename="duplicate-check-report.xlsx"; filename*=UTF-8''%E6%A0%87%E4%B9%A6%E6%9F%A5%E9%87%8D%E7%BB%93%E6%9E%9C.xlsx`)
	return c.Blob(200, xlsx.MIME, workbook.Bytes())
}

// 辅助函数

func tenantUUID(c echo.Context) (uuid.UUID, error) {
	tenantStr, _ := identity(c)
	id, err := uuid.Parse(tenantStr)
	if err != nil {
		return uuid.Nil, httpx.Unauthorized("租户标识非法")
	}
	return id, nil
}

func projectUUID(c echo.Context) (uuid.UUID, error) {
	projectStr, err := projectID(c)
	if err != nil {
		return uuid.Nil, err
	}
	id, err := uuid.Parse(projectStr)
	if err != nil {
		return uuid.Nil, httpx.BadRequest("项目标识非法")
	}
	return id, nil
}

func toAnalysisView(analysis store.DuplicateAnalysis, signature string) map[string]any {
	view := map[string]any{}
	_ = json.Unmarshal(analysis.Detail, &view)
	if view == nil {
		view = map[string]any{}
	}
	view["signature"] = signature
	view["status"] = analysis.Status
	view["progress"] = analysis.Progress
	view["message"] = analysis.Message
	view["updated_at"] = analysis.UpdatedAt.Format(time.RFC3339)
	if analysis.Error.Valid {
		view["error"] = analysis.Error.String
		view["message"] = analysis.Error.String
	}
	if analysis.StartedAt.Valid {
		view["started_at"] = analysis.StartedAt.Time.Format(time.RFC3339)
	}
	if analysis.Dimension == duplicate.DimContent {
		view["tenderSentenceCount"] = analysis.TenderCount
		view["totalSentenceCount"] = analysis.TotalCount
		if _, ok := view["tenderMatchedSentenceCount"]; !ok {
			view["tenderMatchedSentenceCount"] = 0
		}
	}
	return view
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func csvEscape(s string) string {
	needQuote := false
	for _, r := range s {
		if r == ',' || r == '"' || r == '\n' || r == '\r' {
			needQuote = true
			break
		}
	}
	if !needQuote {
		return s
	}
	out := make([]byte, 0, len(s)+2)
	out = append(out, '"')
	for _, r := range s {
		if r == '"' {
			out = append(out, '"', '"')
			continue
		}
		out = append(out, []byte(string(r))...)
	}
	out = append(out, '"')
	return string(out)
}
