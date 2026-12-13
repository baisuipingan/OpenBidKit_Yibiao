package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/store"
)

// Project 处理项目管理。
//
// 为什么需要：
//
//	Web 版是多项目环境，前端所有业务接口都需要 X-Project-Id。
//	桌面版单机单项目，没有这个概念。
//
//	前端启动时调 /projects/current 读取当前项目，
//	之后所有请求都带上这个 ID。
type Project struct {
	q    *store.Queries
	pool *pgxpool.Pool
}

// NewProject 创建 handler。
func NewProject(pool *pgxpool.Pool) *Project {
	return &Project{q: store.New(pool), pool: pool}
}

// Serialize project deletion for the same workspace.
func (p *Project) withProjectListLock(ctx context.Context, tenantID uuid.UUID, run func(*store.Queries) error) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT id FROM tenants WHERE id = $1 FOR NO KEY UPDATE", tenantID); err != nil {
			return err
		}
		return run(p.q.WithTx(tx))
	})
}

// Register 注册路由。
func (p *Project) Register(g *echo.Group) {
	g.POST("/projects/current", p.Current)
	g.POST("/projects/list", p.List)
	g.POST("/projects/create", p.Create)
	g.POST("/projects/select", p.Select)
	g.POST("/projects/rename", p.Rename)
	g.POST("/projects/delete", p.Delete)
	// 前端方法名是 projects.remove，bridge 会映射成 /projects/remove
	g.POST("/projects/remove", p.Delete)
}

// projectView 是项目视图。
//
// 带进度摘要：多项目场景下用户需要一眼看出「哪个项目在做什么、
// 做到哪一步了」，否则只能靠项目名猜。
type projectView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	TenantID  string    `json:"tenantId"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`

	// 进度摘要
	TenderFileName           string `json:"tenderFileName,omitempty"`
	TenderFileCount          int    `json:"tenderFileCount"`
	OutlineNodeCount         int    `json:"outlineNodeCount"`
	AiSectionCount           int    `json:"aiSectionCount"`
	ContentCount             int    `json:"contentCount"`
	TotalWords               int    `json:"totalWords"`
	BidAnalysisDoneCount     int    `json:"bidAnalysisDoneCount"`
	GlobalFactsCount         int    `json:"globalFactsCount"`
	ScoringPointCount        int    `json:"scoringPointCount"`
	ConsistencyIssueCount    int    `json:"consistencyIssueCount"`
	ConsistencyHighRiskCount int    `json:"consistencyHighRiskCount"`
	HasExportedWord          bool   `json:"hasExportedWord"`
	// Step 当前步骤（document-analysis / bid-analysis / outline-generation / global-facts / content-edit / review-delivery …）
	Step string `json:"step,omitempty"`
	// RunningTasks 运行中的任务数
	RunningTasks int `json:"runningTasks"`
	// DocumentCount 项目内方案与文本总数
	DocumentCount      int    `json:"documentCount"`
	ActiveDocumentID   string `json:"activeDocumentId,omitempty"`
	ActiveDocumentName string `json:"activeDocumentName,omitempty"`
}

// Current returns the selected or most recent project. An empty workspace returns null.
func (p *Project) Current(c echo.Context) error {
	tenantStr, _ := identity(c)
	tenantID, err := uuid.Parse(tenantStr)
	if err != nil {
		return httpx.Unauthorized("租户标识非法")
	}

	// 请求指定了项目
	var req struct {
		ProjectID string `json:"projectId"`
	}
	_ = c.Bind(&req)
	if req.ProjectID != "" {
		pid, parseErr := uuid.Parse(req.ProjectID)
		if parseErr == nil {
			if proj, getErr := p.q.GetProject(c.Request().Context(), store.GetProjectParams{
				ID: pid, TenantID: tenantID,
			}); getErr == nil {
				return httpx.OK(c, p.toProjectViewWithProgress(c.Request().Context(), proj))
			}
		}
	}

	// 取该租户最新的项目
	ctx := c.Request().Context()
	latest := store.ListProjectsByTenantParams{
		TenantID: tenantID,
		Limit:    1,
	}
	list, err := p.q.ListProjectsByTenant(ctx, latest)
	if err != nil {
		return httpx.Internal(fmt.Errorf("查询项目失败: %w", err))
	}
	if len(list) > 0 {
		return httpx.OK(c, p.toProjectViewWithProgress(c.Request().Context(), list[0]))
	}

	return httpx.OKNull(c)
}

// List 列出该租户的全部项目。
func (p *Project) List(c echo.Context) error {
	tenantStr, _ := identity(c)
	tenantID, err := uuid.Parse(tenantStr)
	if err != nil {
		return httpx.Unauthorized("租户标识非法")
	}

	list, err := p.q.ListProjectsByTenant(c.Request().Context(), store.ListProjectsByTenantParams{
		TenantID: tenantID,
		Limit:    50,
		Offset:   0,
	})
	if err != nil {
		return httpx.Internal(fmt.Errorf("查询项目失败: %w", err))
	}

	items := make([]projectView, 0, len(list))
	for _, proj := range list {
		items = append(items, p.toProjectViewWithProgress(c.Request().Context(), proj))
	}

	return httpx.OK(c, map[string]any{
		"items": items,
		"count": len(items),
	})
}

// createProjectRequest 是创建项目的请求。
type createProjectRequest struct {
	Name string `json:"name"`
}

// Create 创建项目。
func (p *Project) Create(c echo.Context) error {
	tenantStr, userStr := identity(c)
	userID, err := uuid.Parse(userStr)
	if err != nil {
		return httpx.Unauthorized("账号标识非法")
	}
	tenantID, err := uuid.Parse(tenantStr)
	if err != nil {
		return httpx.Unauthorized("租户标识非法")
	}

	var req createProjectRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = fmt.Sprintf("项目 %s", time.Now().Format("2006-01-02 15:04"))
	}
	if len([]rune(name)) > 100 {
		name = string([]rune(name)[:100])
	}

	created, err := p.q.CreateProject(c.Request().Context(), store.CreateProjectParams{
		TenantID:  tenantID,
		Name:      name,
		CreatedBy: &userID,
	})
	if err != nil {
		return httpx.Internal(fmt.Errorf("创建项目失败: %w", err))
	}

	return httpx.OK(c, toProjectView(created))
}

// selectProjectRequest 是选择项目的请求。
type selectProjectRequest struct {
	ProjectID string `json:"projectId"`
}

// Select 校验项目存在并返回（前端拿到后写入 localStorage）。
func (p *Project) Select(c echo.Context) error {
	tenantStr, _ := identity(c)
	tenantID, err := uuid.Parse(tenantStr)
	if err != nil {
		return httpx.Unauthorized("租户标识非法")
	}

	var req selectProjectRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	pid, err := uuid.Parse(req.ProjectID)
	if err != nil {
		return httpx.BadRequest("项目标识非法")
	}

	proj, err := p.q.GetProject(c.Request().Context(), store.GetProjectParams{
		ID: pid, TenantID: tenantID,
	})
	if err != nil {
		return httpx.NotFound("项目不存在")
	}

	return httpx.OK(c, toProjectView(proj))
}

// renameProjectRequest 是重命名请求。
type renameProjectRequest struct {
	ProjectID string `json:"projectId"`
	Name      string `json:"name"`
}

// Rename 重命名项目。
func (p *Project) Rename(c echo.Context) error {
	tenantStr, _ := identity(c)
	tenantID, err := uuid.Parse(tenantStr)
	if err != nil {
		return httpx.Unauthorized("租户标识非法")
	}

	var req renameProjectRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if req.ProjectID == "" {
		return httpx.BadRequest("缺少 projectId")
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		return httpx.BadRequest("项目名不能为空")
	}
	if len([]rune(name)) > 100 {
		name = string([]rune(name)[:100])
	}

	pid, err := uuid.Parse(req.ProjectID)
	if err != nil {
		return httpx.BadRequest("项目标识非法")
	}

	// 先读原值，保留 code / description（UpdateProject 要求全字段）
	proj, err := p.q.GetProject(c.Request().Context(), store.GetProjectParams{
		ID: pid, TenantID: tenantID,
	})
	if err != nil {
		return httpx.NotFound("项目不存在")
	}

	if err := p.q.UpdateProject(c.Request().Context(), store.UpdateProjectParams{
		ID:          pid,
		TenantID:    tenantID,
		Name:        name,
		Code:        proj.Code,
		Description: proj.Description,
	}); err != nil {
		return httpx.Internal(fmt.Errorf("重命名失败: %w", err))
	}

	return httpx.OK(c, map[string]any{"renamed": true, "name": name})
}

// deleteProjectRequest 是删除请求。
type deleteProjectRequest struct {
	ProjectID string `json:"projectId"`
}

var errLastProject = errors.New("不能删除最后一个项目")

// Delete 删除项目（软删除）。
//
// 只标记删除，不物理清除数据 —— 误删还能恢复。
// 物理清理交给定时任务（按软删除时间超过 N 天）。
func (p *Project) Delete(c echo.Context) error {
	tenantStr, _ := identity(c)
	tenantID, err := uuid.Parse(tenantStr)
	if err != nil {
		return httpx.Unauthorized("租户标识非法")
	}

	var req deleteProjectRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	pid, err := uuid.Parse(req.ProjectID)
	if err != nil {
		return httpx.BadRequest("项目标识非法")
	}

	ctx := c.Request().Context()
	err = p.withProjectListLock(ctx, tenantID, func(q *store.Queries) error {
		count, err := q.CountProjectsByTenant(ctx, tenantID)
		if err != nil {
			return err
		}
		if count <= 1 {
			return errLastProject
		}
		return q.SoftDeleteProject(ctx, store.SoftDeleteProjectParams{ID: pid, TenantID: tenantID})
	})
	if errors.Is(err, errLastProject) {
		return httpx.Fail(c, "LAST_PROJECT", errLastProject.Error())
	}
	if err != nil {
		return httpx.Internal(fmt.Errorf("删除失败: %w", err))
	}

	return httpx.OK(c, map[string]any{"deleted": true})
}

// toProjectView 转视图（不带进度，列表批量查询时用）。
func toProjectView(p store.Project) projectView {
	return projectView{
		ID:        p.ID.String(),
		Name:      p.Name,
		TenantID:  p.TenantID.String(),
		CreatedAt: p.CreatedAt,
		UpdatedAt: p.UpdatedAt,
	}
}

// toProjectViewWithProgress 转视图并附带进度摘要。
//
// 每个项目要查两次（目录节点、运行中任务），
// 列表接口限制 50 个项目，开销可接受。
func (p *Project) toProjectViewWithProgress(ctx context.Context, proj store.Project) projectView {
	v := toProjectView(proj)
	projectID := proj.ID

	// 技术方案元信息（招标文件名 + 当前步骤 + 扩展进度指标）
	var extraMap map[string]any
	var runtimeSectionWords map[string]float64
	if meta, err := p.q.GetTechnicalPlanMeta(ctx, store.GetTechnicalPlanMetaParams{
		ProjectID: projectID,
		TenantID:  proj.TenantID,
	}); err == nil {
		if meta.Step != "" {
			v.Step = meta.Step
		}
		v.TenderFileName = firstTenderFile(meta.TenderFiles)
		v.TenderFileCount = countTenderFiles(meta.TenderFiles)
		if len(meta.Extra) > 0 {
			_ = json.Unmarshal(meta.Extra, &extraMap)
		}
		if len(meta.ContentGenerationRuntime) > 0 {
			var rt struct {
				SectionWords map[string]float64 `json:"section_words"`
			}
			if json.Unmarshal(meta.ContentGenerationRuntime, &rt) == nil && len(rt.SectionWords) > 0 {
				runtimeSectionWords = rt.SectionWords
			}
		}
	}

	// 目录节点数 + AI 可成文小节数 + 正文完成数（对齐正文工作台口径）
	if nodes, err := p.q.ListOutlineNodes(ctx, store.ListOutlineNodesParams{
		ProjectID: projectID,
		TenantID:  proj.TenantID,
	}); err == nil {
		v.OutlineNodeCount = len(nodes)
		hasChildren := make(map[uuid.UUID]bool, len(nodes))
		for _, n := range nodes {
			if n.ParentNodeID != nil {
				hasChildren[*n.ParentNodeID] = true
			}
		}

		// 同步查询 content_sections 状态，避免正文存储在 HTML/runtime 时漏计
		sectionStatus := make(map[uuid.UUID]string)
		if secs, secErr := p.q.ListContentSections(ctx, store.ListContentSectionsParams{
			ProjectID: projectID,
			TenantID:  proj.TenantID,
		}); secErr == nil {
			for _, s := range secs {
				sectionStatus[s.NodeID] = s.Status
			}
		}
		extraSections, _ := extraMap["contentGenerationSections"].(map[string]any)

		nodeWords := 0
		for _, n := range nodes {
			if hasChildren[n.NodeID] {
				continue
			}
			mode := strings.TrimSpace(n.ContentMode.String)
			if mode != "" && mode != "ai-generate" && mode != "technical" {
				continue
			}
			v.AiSectionCount++
			completed := strings.TrimSpace(n.Content) != "" || sectionStatus[n.NodeID] == "success"
			if !completed && extraSections != nil {
				for _, candidateID := range []string{n.ExternalID, n.NodeID.String()} {
					if candidateID == "" {
						continue
					}
					if rawSec, ok := extraSections[candidateID].(map[string]any); ok {
						statusStr, _ := rawSec["status"].(string)
						contentStr, _ := rawSec["content"].(string)
						if statusStr == "success" || strings.TrimSpace(contentStr) != "" {
							completed = true
							break
						}
					}
				}
			}
			if completed {
				v.ContentCount++
			}
			if n.Content != "" {
				nodeWords += len([]rune(n.Content))
			}
		}

		if len(runtimeSectionWords) > 0 {
			sumWords := 0
			for _, w := range runtimeSectionWords {
				if w > 0 {
					sumWords += int(w)
				}
			}
			v.TotalWords = sumWords
		} else {
			v.TotalWords = nodeWords
		}
	}

	// 从 extra 提取阶段 2/3/5 关键可视化指标
	if extraMap != nil {
		if tasks, ok := extraMap["bidAnalysisTasks"].(map[string]any); ok {
			for _, rawTask := range tasks {
				if tm, ok := rawTask.(map[string]any); ok {
					if st, _ := tm["status"].(string); st == "success" {
						v.BidAnalysisDoneCount++
					}
				}
			}
		}
		if facts, ok := extraMap["globalFacts"].([]any); ok {
			v.GlobalFactsCount = len(facts)
		}
		if points, ok := extraMap["scoringPoints"].([]any); ok {
			v.ScoringPointCount = len(points)
		}
		resolvedMap, _ := extraMap["resolvedConsistencyIssues"].(map[string]any)
		if contentTask, ok := extraMap["contentGenerationTask"].(map[string]any); ok {
			if stats, ok := contentTask["stats"].(map[string]any); ok {
				if cStats, ok := stats["content"].(map[string]any); ok {
					if v.TotalWords == 0 {
						if cw, ok := cStats["current_words"].(float64); ok && cw > 0 {
							v.TotalWords = int(cw)
						}
					}
					if details, ok := cStats["consistency_issue_details"].([]any); ok && len(details) > 0 {
						for idx, rawIssue := range details {
							im, ok := rawIssue.(map[string]any)
							if !ok {
								continue
							}
							sev, _ := im["severity"].(string)
							subj, _ := im["subject"].(string)
							key := fmt.Sprintf("%s-%s-%d", sev, subj, idx)
							if resolvedMap != nil {
								if service.ClosedConsistencyRecord(resolvedMap[key]) {
									continue
								}
							}
							v.ConsistencyIssueCount++
							if sev == "high" {
								v.ConsistencyHighRiskCount++
							}
						}
					} else if fallback, ok := cStats["consistency_remaining_issues"].([]any); ok && len(fallback) > 0 {
						for idx := range fallback {
							key := fmt.Sprintf("fallback-%d", idx)
							if resolvedMap != nil {
								if service.ClosedConsistencyRecord(resolvedMap[key]) {
									continue
								}
							}
							v.ConsistencyIssueCount++
						}
					}
				}
			}
		}
	}

	// 检查是否已有导出的成品 Word
	pidCopy := projectID
	if assets, err := p.q.ListAssetsByProject(ctx, store.ListAssetsByProjectParams{
		TenantID:  proj.TenantID,
		ProjectID: &pidCopy,
		Kind:      "export",
		OffsetVal: 0,
		LimitVal:  1,
	}); err == nil && len(assets) > 0 {
		v.HasExportedWord = true
	}

	// 运行中任务
	if n, err := p.q.CountRunningTasksByProject(ctx, store.CountRunningTasksByProjectParams{
		ProjectID: projectID,
		TenantID:  proj.TenantID,
	}); err == nil {
		v.RunningTasks = int(n)
	}

	// 项目内方案与文本统计
	if docCount, err := p.q.CountBidDocumentsByProject(ctx, proj.TenantID, projectID); err == nil {
		v.DocumentCount = int(docCount)
	}
	if activeID, err := p.q.GetActiveDocumentID(ctx, proj.TenantID, projectID); err == nil && activeID != nil {
		if doc, dErr := p.q.GetBidDocument(ctx, proj.TenantID, projectID, *activeID); dErr == nil {
			v.ActiveDocumentID = doc.ID.String()
			v.ActiveDocumentName = doc.Name
		}
	}

	return v
}

// 确保 context 被使用
var _ = context.Background

// firstTenderFile 从招标文件 JSON 取第一个文件名。
//
// 数据库存的是 [{"fileName":"x.docx","chars":1234,...}]。
// 这里只取名字用于列表展示，不做完整解析。
func firstTenderFile(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var arr []struct {
		FileName string `json:"fileName"`
	}
	if err := json.Unmarshal(raw, &arr); err != nil || len(arr) == 0 {
		return ""
	}
	return arr[0].FileName
}

func countTenderFiles(raw []byte) int {
	if len(raw) == 0 {
		return 0
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return 0
	}
	return len(arr)
}
