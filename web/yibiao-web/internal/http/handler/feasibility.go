package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/feasibility"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/textutil"
	"github.com/patrick/yibiao-web/internal/service/upload"
	"github.com/patrick/yibiao-web/internal/store"
)

// Feasibility 处理可行性研究报告接口。
//
// 流程（6 步）：项目资料 → 资料文件 → 资料分析 → 报告目录 → 关键参数 → 正文生成
type Feasibility struct {
	pool     *pgxpool.Pool
	q        *store.Queries
	uploads  *upload.Service
	agent    *agent.Service
	settings *settings.Service
	bus      *events.Bus
}

// NewFeasibility 创建 handler。
func NewFeasibility(pool *pgxpool.Pool, uploads *upload.Service, service *agent.Service, settings *settings.Service, bus *events.Bus) *Feasibility {
	return &Feasibility{pool: pool, q: store.New(pool), uploads: uploads, agent: service, settings: settings, bus: bus}
}

// Register 注册路由。
func (h *Feasibility) Register(g *echo.Group) {
	g.POST("/feasibility-report/load-state", h.LoadState)
	g.POST("/tasks/start-feasibility-analysis", h.StartAnalysis)
	g.POST("/tasks/start-feasibility-outline", h.StartOutline)
	g.POST("/tasks/start-feasibility-outline-adjustment", h.StartOutlineAdjustment)
	g.POST("/tasks/start-feasibility-parameters", h.StartParameters)
	g.POST("/tasks/start-feasibility-content", h.StartContent)
	g.POST("/tasks/pause-feasibility-content", h.PauseContent)
	g.POST("/feasibility-report/import-source-documents", h.ImportSources)
	g.POST("/feasibility-report/remove-source-document", h.RemoveSource)
	g.POST("/feasibility-report/read-source-markdown", h.ReadSource)
	g.POST("/feasibility-report/read-combined-source-markdown", h.ReadCombined)
	g.POST("/feasibility-report/update-step", h.UpdateStep)
	g.POST("/feasibility-report/save-project-info", h.SaveProjectInfo)
	g.POST("/feasibility-report/save-analysis", h.SaveAnalysis)
	g.POST("/feasibility-report/save-outline-config", h.SaveOutlineConfig)
	g.POST("/feasibility-report/save-outline", h.SaveOutline)
	g.POST("/feasibility-report/save-key-parameters", h.SaveParameters)
	g.POST("/feasibility-report/save-chapter-content", h.SaveChapterContent)
	g.POST("/feasibility-report/clear", h.Clear)
}

// feasibilityProjectInfo 项目基本信息（10 个字段）。
type feasibilityProjectInfo struct {
	ProjectName             string `json:"projectName"`
	ProjectType             string `json:"projectType"`
	Industry                string `json:"industry"`
	ConstructionUnit        string `json:"constructionUnit"`
	Location                string `json:"location"`
	ConstructionContent     string `json:"constructionContent"`
	ConstructionPeriodYears string `json:"constructionPeriodYears"`
	OperationPeriodYears    string `json:"operationPeriodYears"`
	TotalInvestment         string `json:"totalInvestment"`
	FundingSource           string `json:"fundingSource"`
}

// feasibilitySourceView 资料源文件视图。
type feasibilitySourceView struct {
	ID            string  `json:"id"`
	FileName      string  `json:"fileName"`
	MarkdownPath  string  `json:"markdownPath"`
	MarkdownChars int     `json:"markdownChars"`
	ContentHash   string  `json:"contentHash"`
	ParserLabel   *string `json:"parserLabel"`
	ImportedAt    string  `json:"importedAt"`
}

// feasibilityStateView 报告状态（对齐前端 FeasibilityReportState）。
type feasibilityStateView struct {
	Step                  string                  `json:"step"`
	ProjectInfo           feasibilityProjectInfo  `json:"projectInfo"`
	SourceFiles           []feasibilitySourceView `json:"sourceFiles"`
	AnalysisMarkdown      string                  `json:"analysisMarkdown"`
	OutlineTemplate       string                  `json:"outlineTemplate"`
	TargetWords           int                     `json:"targetWords"`
	ReferenceDocumentIDs  []string                `json:"referenceDocumentIds"`
	KeyParametersMarkdown string                  `json:"keyParametersMarkdown"`
	OutlineData           json.RawMessage         `json:"outlineData"`
	ContentTask           *feasibilityTask        `json:"contentTask,omitempty"`
	ParametersTask        *feasibilityTask        `json:"parametersTask,omitempty"`
	OutlineTask           *feasibilityTask        `json:"outlineTask,omitempty"`
	OutlineAdjustmentTask *feasibilityTask        `json:"outlineAdjustmentTask,omitempty"`
	AnalysisTask          *feasibilityTask        `json:"analysisTask,omitempty"`
}

// LoadState 返回报告状态（首次访问自动初始化）。
func (h *Feasibility) LoadState(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	ctx := c.Request().Context()
	row, err := h.q.EnsureFeasibilityReport(ctx, store.EnsureFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if err != nil {
		return httpx.Internal(fmt.Errorf("初始化可研报告失败: %w", err))
	}

	return httpx.OK(c, h.buildState(ctx, row))
}

// buildState 把数据库记录转成前端视图。
func (h *Feasibility) buildState(ctx context.Context, row store.FeasibilityReport) feasibilityStateView {
	view := feasibilityStateView{
		Step:                  row.Step,
		OutlineTemplate:       row.OutlineTemplate,
		TargetWords:           int(row.TargetWords),
		AnalysisMarkdown:      row.AnalysisMarkdown,
		KeyParametersMarkdown: row.KeyParametersMarkdown,
		ReferenceDocumentIDs:  row.ReferenceDocumentIds,
		SourceFiles:           []feasibilitySourceView{},
		OutlineData:           json.RawMessage("null"),
	}
	if view.ReferenceDocumentIDs == nil {
		view.ReferenceDocumentIDs = []string{}
	}

	var tasks struct {
		Analysis          *feasibilityTask `json:"analysisTask"`
		Outline           *feasibilityTask `json:"outlineTask"`
		OutlineAdjustment *feasibilityTask `json:"outlineAdjustmentTask"`
		Parameters        *feasibilityTask `json:"parametersTask"`
		Content           *feasibilityTask `json:"contentTask"`
	}
	_ = json.Unmarshal(row.Tasks, &tasks)
	view.AnalysisTask, view.OutlineTask, view.ParametersTask, view.ContentTask = tasks.Analysis, tasks.Outline, tasks.Parameters, tasks.Content
	view.OutlineAdjustmentTask = tasks.OutlineAdjustment
	for _, task := range []*feasibilityTask{view.AnalysisTask, view.OutlineTask, view.OutlineAdjustmentTask, view.ParametersTask, view.ContentTask} {
		if task != nil {
			task.expire()
		}
	}

	// 项目信息
	if len(row.ProjectInfo) > 0 {
		_ = json.Unmarshal(row.ProjectInfo, &view.ProjectInfo)
	}

	// 目录树
	if len(row.OutlineData) > 0 {
		view.OutlineData = json.RawMessage(row.OutlineData)
	}

	// 资料源
	sources, err := h.q.ListFeasibilitySources(ctx, row.ID)
	if err == nil {
		for _, s := range sources {
			v := feasibilitySourceView{
				ID:            s.ID.String(),
				FileName:      s.FileName,
				MarkdownChars: int(s.MarkdownChars),
				ContentHash:   s.ContentHash,
				ImportedAt:    s.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
				// markdownPath 是桌面版概念（本地文件路径），
				// Web 版内容在库里，用 report/source 概念路径占位
				MarkdownPath: fmt.Sprintf("db://feasibility/%s/%s", row.ID, s.ID),
			}
			if s.ParserLabel.Valid {
				label := s.ParserLabel.String
				v.ParserLabel = &label
			}
			view.SourceFiles = append(view.SourceFiles, v)
		}
	}

	return view
}

// importSourcesRequest 导入资料请求。
type importSourcesRequest struct {
	FilePaths []string `json:"filePaths"`
}

// ImportSources 导入资料文件（解析成 markdown 存库）。
func (h *Feasibility) ImportSources(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	var req importSourcesRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if len(req.FilePaths) == 0 {
		return httpx.BadRequest("没有可导入的文件")
	}

	ctx := c.Request().Context()
	row, err := h.q.EnsureFeasibilityReport(ctx, store.EnsureFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if err != nil {
		return httpx.Internal(err)
	}

	candidates := make([]store.CreateFeasibilitySourceParams, 0, len(req.FilePaths))
	seen := make(map[string]bool)
	failures := make([]string, 0)

	for _, pseudo := range req.FilePaths {
		real, resolveErr := h.uploads.Resolve(requestUploadOwner(c), pseudo)
		if resolveErr != nil {
			failures = append(failures, fmt.Sprintf("%s: 文件已过期", pseudo))
			continue
		}

		result, parseErr := h.settings.ParseDocument(ctx, tenantID.String(), real)
		if parseErr != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", fileBaseName(real), parseErr))
			continue
		}

		hash := sha256.Sum256([]byte(result.Markdown))
		hashHex := hex.EncodeToString(hash[:])

		if seen[hashHex] {
			continue
		}
		seen[hashHex] = true
		candidates = append(candidates, store.CreateFeasibilitySourceParams{
			ReportID:      row.ID,
			FileName:      fileBaseName(real),
			Markdown:      result.Markdown,
			MarkdownChars: int32(len([]rune(result.Markdown))),
			ContentHash:   hashHex,
			ParserLabel:   pgTextOrNull(result.ParserLabel),
			SortOrder:     int32(len(candidates)),
		})
	}

	added := len(candidates)
	if added > 0 {
		if err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
			if err := invalidateFeasibilityMaterials(ctx, tx, row.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM feasibility_sources WHERE report_id = $1`, row.ID); err != nil {
				return err
			}
			for _, candidate := range candidates {
				if _, err := h.q.WithTx(tx).CreateFeasibilitySource(ctx, candidate); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return httpx.Internal(fmt.Errorf("替换资料文件失败: %w", err))
		}
	}

	msg := fmt.Sprintf("已导入 %d 个文件", added)
	if len(failures) > 0 {
		msg += fmt.Sprintf("，%d 个失败", len(failures))
	}

	updated, err := h.q.GetFeasibilityReport(ctx, store.GetFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if err != nil {
		return httpx.Internal(err)
	}

	return httpx.OK(c, map[string]any{
		"success":     added > 0,
		"message":     msg,
		"errors":      failures,
		"sourceFiles": h.buildState(ctx, updated).SourceFiles,
	})
}

// removeSourceRequest 移除资料请求。
type feasibilityIDRequest struct {
	SourceID string `json:"sourceId"`
}

// RemoveSource 移除一个资料文件。
func (h *Feasibility) RemoveSource(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	var req feasibilityIDRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	sourceID, parseErr := uuid.Parse(req.SourceID)
	if parseErr != nil {
		return httpx.BadRequest("资料标识非法")
	}

	ctx := c.Request().Context()
	row, err := h.q.GetFeasibilityReport(ctx, store.GetFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if err != nil {
		return httpx.NotFound("报告不存在")
	}

	removed := false
	if err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
		var lockedID uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM feasibility_reports WHERE id = $1 FOR UPDATE`, row.ID).Scan(&lockedID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM feasibility_sources WHERE id = $1 AND report_id = $2`, sourceID, row.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		removed = true
		return invalidateFeasibilityMaterials(ctx, tx, row.ID)
	}); err != nil {
		return httpx.Internal(fmt.Errorf("移除资料失败: %w", err))
	}
	if !removed {
		return httpx.NotFound("未找到要移除的资料")
	}
	return httpx.OK(c, map[string]any{"success": true, "message": "已移除资料"})
}

func invalidateFeasibilityMaterials(ctx context.Context, tx pgx.Tx, reportID uuid.UUID) error {
	tag, err := tx.Exec(ctx, `UPDATE feasibility_reports
SET analysis_markdown = '', key_parameters_markdown = '', outline_data = NULL,
    tasks = '{}'::jsonb, updated_at = now()
WHERE id = $1`, reportID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return pgx.ErrNoRows
	}
	return nil
}

// ReadSource 读取单个资料文件的 markdown。
func (h *Feasibility) ReadSource(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	var req feasibilityIDRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	sourceID, parseErr := uuid.Parse(req.SourceID)
	if parseErr != nil {
		return httpx.BadRequest("资料标识非法")
	}

	ctx := c.Request().Context()
	row, err := h.q.GetFeasibilityReport(ctx, store.GetFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if err != nil {
		return httpx.NotFound("报告不存在")
	}

	sources, _ := h.q.ListFeasibilitySources(ctx, row.ID)
	for _, s := range sources {
		if s.ID == sourceID {
			return httpx.OK(c, s.Markdown)
		}
	}
	return httpx.NotFound("资料不存在")
}

// ReadCombined 读取所有资料的合并 markdown。
func (h *Feasibility) ReadCombined(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	ctx := c.Request().Context()
	row, err := h.q.GetFeasibilityReport(ctx, store.GetFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if err != nil {
		return httpx.NotFound("报告不存在")
	}

	sources, _ := h.q.ListFeasibilitySources(ctx, row.ID)
	var sb strings.Builder
	for i, s := range sources {
		if i > 0 {
			sb.WriteString("\n\n---\n\n")
		}
		sb.WriteString("## ")
		sb.WriteString(s.FileName)
		sb.WriteString("\n\n")
		sb.WriteString(s.Markdown)
	}

	return httpx.OK(c, sb.String())
}

// updateStepRequest 更新步骤请求。
type feasibilityStepRequest struct {
	Step string `json:"step"`
}

// UpdateStep 更新当前步骤。
func (h *Feasibility) UpdateStep(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	var req feasibilityStepRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	valid := map[string]bool{
		"materials": true, "sources": true, "analysis": true,
		"outline": true, "parameters": true, "content": true,
	}
	if !valid[req.Step] {
		return httpx.BadRequest("无效的步骤")
	}

	ctx := c.Request().Context()
	if _, err := h.q.EnsureFeasibilityReport(ctx, store.EnsureFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	}); err != nil {
		return httpx.Internal(err)
	}

	if err := h.q.UpdateFeasibilityStep(ctx, store.UpdateFeasibilityStepParams{
		TenantID: tenantID, ProjectID: projectID, Step: req.Step,
	}); err != nil {
		return httpx.Internal(fmt.Errorf("更新步骤失败: %w", err))
	}

	return httpx.OK(c, map[string]any{"success": true})
}

// SaveProjectInfo 保存项目基本信息。
func (h *Feasibility) SaveProjectInfo(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	var info feasibilityProjectInfo
	if err := c.Bind(&info); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	raw, _ := json.Marshal(info)
	ctx := c.Request().Context()

	if _, err := h.q.EnsureFeasibilityReport(ctx, store.EnsureFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	}); err != nil {
		return httpx.Internal(err)
	}

	if err := h.q.UpdateFeasibilityProjectInfo(ctx, store.UpdateFeasibilityProjectInfoParams{
		TenantID: tenantID, ProjectID: projectID, ProjectInfo: raw,
	}); err != nil {
		return httpx.Internal(fmt.Errorf("保存项目信息失败: %w", err))
	}

	return h.LoadState(c)
}

// saveAnalysisRequest 保存分析结果。
type saveAnalysisRequest struct {
	Markdown string `json:"markdown"`
}

// SaveAnalysis 保存资料分析结果。
func (h *Feasibility) SaveAnalysis(c echo.Context) error {
	return h.saveMarkdownField(c, "analysis")
}

// SaveParameters 保存关键参数。
func (h *Feasibility) SaveParameters(c echo.Context) error {
	return h.saveMarkdownField(c, "parameters")
}

// saveMarkdownField 保存 markdown 字段（分析 / 关键参数共用）。
func (h *Feasibility) saveMarkdownField(c echo.Context, field string) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	var req saveAnalysisRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	ctx := c.Request().Context()
	if _, err := h.q.EnsureFeasibilityReport(ctx, store.EnsureFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	}); err != nil {
		return httpx.Internal(err)
	}

	switch field {
	case "analysis":
		_, err = h.pool.Exec(ctx, `UPDATE feasibility_reports
SET analysis_markdown = $3, key_parameters_markdown = '', outline_data = NULL, updated_at = now(),
    tasks = tasks - ARRAY['outlineTask', 'outlineAdjustmentTask', 'parametersTask', 'contentTask', 'humanWritingTask']
WHERE tenant_id = $1 AND project_id = $2 AND analysis_markdown IS DISTINCT FROM $3`, tenantID, projectID, req.Markdown)
	case "parameters":
		err = pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
			var current json.RawMessage
			var previous string
			if err := tx.QueryRow(ctx, `SELECT outline_data, key_parameters_markdown FROM feasibility_reports
WHERE tenant_id = $1 AND project_id = $2 FOR UPDATE`, tenantID, projectID).Scan(&current, &previous); err != nil {
				return err
			}
			if previous == req.Markdown {
				return nil
			}
			clean, _, err := feasibility.OutlineWithoutContent(current)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE feasibility_reports
SET key_parameters_markdown = $3, outline_data = $4::jsonb, updated_at = now(),
    tasks = tasks - ARRAY['contentTask', 'humanWritingTask']
WHERE tenant_id = $1 AND project_id = $2`, tenantID, projectID, req.Markdown, clean)
			return err
		})
	}
	if err != nil {
		return httpx.Internal(fmt.Errorf("保存失败: %w", err))
	}

	return h.LoadState(c)
}

// saveOutlineConfigRequest 保存目录配置。
type saveOutlineConfigRequest struct {
	OutlineTemplate      string   `json:"outlineTemplate"`
	TargetWords          int      `json:"targetWords"`
	ReferenceDocumentIDs []string `json:"referenceDocumentIds"`
}

// SaveOutlineConfig 保存目录配置。
func (h *Feasibility) SaveOutlineConfig(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	var req saveOutlineConfigRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	ctx := c.Request().Context()
	row, err := h.q.EnsureFeasibilityReport(ctx, store.EnsureFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if err != nil {
		return httpx.Internal(err)
	}

	// 空值保留原值（前端可能只传部分字段）
	tpl := req.OutlineTemplate
	if tpl == "" {
		tpl = row.OutlineTemplate
	}
	words := req.TargetWords
	if words <= 0 {
		words = int(row.TargetWords)
	}
	refs := req.ReferenceDocumentIDs
	if refs == nil {
		refs = row.ReferenceDocumentIds
	}

	if err := h.q.UpdateFeasibilityOutlineConfig(ctx, store.UpdateFeasibilityOutlineConfigParams{
		TenantID: tenantID, ProjectID: projectID,
		OutlineTemplate: tpl, TargetWords: int32(words), ReferenceDocumentIds: refs,
	}); err != nil {
		return httpx.Internal(fmt.Errorf("保存目录配置失败: %w", err))
	}

	return h.LoadState(c)
}

// saveOutlineRequest 保存目录树。
type saveOutlineRequest struct {
	OutlineData     json.RawMessage `json:"outlineData"`
	Reason          string          `json:"reason"`
	AffectedNodeIDs []string        `json:"affectedNodeIds"`
}

// SaveOutline 保存目录树。
func (h *Feasibility) SaveOutline(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	var req saveOutlineRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if len(req.OutlineData) == 0 {
		return httpx.BadRequest("缺少目录数据")
	}

	ctx := c.Request().Context()
	if _, err := h.q.EnsureFeasibilityReport(ctx, store.EnsureFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	}); err != nil {
		return httpx.Internal(err)
	}

	if req.Reason == "sort" {
		err = h.q.UpdateFeasibilityOutline(ctx, store.UpdateFeasibilityOutlineParams{
			TenantID: tenantID, ProjectID: projectID, OutlineData: req.OutlineData,
		})
	} else {
		err = h.saveModifiedOutline(ctx, tenantID, projectID, req)
	}
	if err != nil {
		return httpx.Internal(fmt.Errorf("保存目录失败: %w", err))
	}

	return h.LoadState(c)
}

func (h *Feasibility) saveModifiedOutline(ctx context.Context, tenantID, projectID uuid.UUID, req saveOutlineRequest) error {
	var outline map[string]any
	if err := json.Unmarshal(req.OutlineData, &outline); err != nil {
		return err
	}
	if req.Reason == "" || req.Reason == "replace" {
		clean, _, err := feasibility.OutlineWithoutContent(req.OutlineData)
		if err != nil {
			return err
		}
		req.OutlineData = clean
	} else {
		for _, id := range req.AffectedNodeIDs {
			updateOutlineNodeContent(outline, id, "")
		}
		data, err := json.Marshal(outline)
		if err != nil {
			return err
		}
		req.OutlineData = data
	}
	_, err := h.pool.Exec(ctx, `UPDATE feasibility_reports
SET outline_data = $3::jsonb, key_parameters_markdown = '', updated_at = now(),
    tasks = tasks - ARRAY['parametersTask', 'contentTask', 'humanWritingTask']
WHERE tenant_id = $1 AND project_id = $2`, tenantID, projectID, req.OutlineData)
	return err
}

// saveChapterRequest 保存章节正文。
type saveChapterRequest struct {
	NodeID  string `json:"nodeId"`
	Content string `json:"content"`
}

// SaveChapterContent 保存某一章的正文。
//
// 目录树整体存在 outline_data 里，这里按 nodeId 定位后更新该节点的 content。
func (h *Feasibility) SaveChapterContent(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	var req saveChapterRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if req.NodeID == "" {
		return httpx.BadRequest("缺少章节标识")
	}

	ctx := c.Request().Context()
	var outline map[string]any
	err = pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
		var data, rawTask json.RawMessage
		if err := tx.QueryRow(ctx, `SELECT outline_data, tasks->'contentTask' FROM feasibility_reports
WHERE tenant_id = $1 AND project_id = $2 FOR UPDATE`, tenantID, projectID).Scan(&data, &rawTask); err != nil {
			return err
		}
		var task feasibilityTask
		_ = json.Unmarshal(rawTask, &task)
		task.expire()
		if task.Status == "running" || task.Status == "pausing" || task.Status == "paused" {
			return httpx.Conflict("TASK_RUNNING", "正文生成任务尚未结束")
		}
		if len(data) == 0 {
			return pgx.ErrNoRows
		}
		if err := json.Unmarshal(data, &outline); err != nil {
			return err
		}
		if !updateOutlineNodeContent(outline, req.NodeID, req.Content) {
			return pgx.ErrNoRows
		}
		updated, err := json.Marshal(outline)
		if err != nil {
			return err
		}
		return h.q.WithTx(tx).UpdateFeasibilityOutline(ctx, store.UpdateFeasibilityOutlineParams{
			TenantID: tenantID, ProjectID: projectID, OutlineData: updated,
		})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound("未找到该章节")
	}
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"success": true, "outlineData": outline})
}

func updateOutlineNodeContent(node map[string]any, nodeID, content string) bool {
	if node["id"] == nodeID || node["nodeId"] == nodeID {
		node["content"] = content
		return true
	}
	children, _ := node["children"].([]any)
	if roots, ok := node["outline"].([]any); ok {
		children = roots
	}
	for _, child := range children {
		if childNode, ok := child.(map[string]any); ok && updateOutlineNodeContent(childNode, nodeID, content) {
			return true
		}
	}
	return false
}

// Clear 清空报告。
func (h *Feasibility) Clear(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	if err := h.q.DeleteFeasibilityReport(c.Request().Context(), store.DeleteFeasibilityReportParams{
		TenantID: tenantID, ProjectID: projectID,
	}); err != nil {
		return httpx.Internal(fmt.Errorf("清空失败: %w", err))
	}

	return httpx.OK(c, map[string]any{"success": true, "message": "已清空"})
}

// fileBaseName 取文件名。
func fileBaseName(path string) string {
	if i := strings.LastIndexAny(path, "/\\"); i >= 0 {
		return textutil.SafeFileName(path[i+1:])
	}
	return textutil.SafeFileName(path)
}

// pgTextOrNull 转可空文本。
func pgTextOrNull(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}
