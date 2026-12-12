package handler

import (
	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/evaluation"
)

// Evaluation 处理独立 AI 模拟评标接口。
type Evaluation struct {
	svc   *evaluation.Service
	tasks *Task
}

// NewEvaluation 创建模拟评标 handler。
func NewEvaluation(svc *evaluation.Service, tasks *Task) *Evaluation {
	return &Evaluation{svc: svc, tasks: tasks}
}

// Register 注册 /api/evaluation/* 路由。
func (h *Evaluation) Register(g *echo.Group) {
	g.POST("/evaluation/start", h.Start)
	g.GET("/evaluation/list", h.List)
	g.GET("/evaluation/:id", h.Get)
	g.POST("/evaluation/:id/apply-fix", h.ApplyFix)
}

// Start 对当前工作副本或指定候选方案发起统一 AI 模拟评标。
func (h *Evaluation) Start(c echo.Context) error {
	tenantID, userID := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	var req evaluation.StartRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	res, err := h.svc.Start(c.Request().Context(), tenantID, pid, userID, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, res)
}

// List 获取当前项目历史评标记录与多版本横向对比矩阵。
func (h *Evaluation) List(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	res, err := h.svc.List(c.Request().Context(), tenantID, pid)
	if err != nil {
		return err
	}
	return httpx.OK(c, res)
}

// Get 获取单次模拟评标的完整逐项得分明细。
func (h *Evaluation) Get(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	id := c.Param("id")
	if id == "" {
		return httpx.BadRequest("缺少评标记录标识")
	}
	res, err := h.svc.GetDetail(c.Request().Context(), tenantID, pid, id)
	if err != nil {
		return err
	}
	return httpx.OK(c, res)
}

// ApplyFix 采纳某条评标改进建议，直接触发对应小节 AI 修订。
func (h *Evaluation) ApplyFix(c echo.Context) error {
	if h.tasks == nil {
		return httpx.Fail(c, "NOT_CONFIGURED", "小节调整服务尚未就绪")
	}
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	evalID := c.Param("id")
	if evalID == "" {
		return httpx.BadRequest("缺少评标记录标识")
	}
	var req struct {
		ItemID     string `json:"itemId"`
		SectionID  string `json:"sectionId"`
		CustomNote string `json:"customNote"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if req.ItemID == "" {
		return httpx.BadRequest("缺少评分项标识 itemId")
	}
	fixInput, err := h.svc.PrepareApplyFix(c.Request().Context(), tenantID, pid, evalID, req.ItemID, req.SectionID, req.CustomNote)
	if err != nil {
		return err
	}
	return h.tasks.LaunchSectionAdjustment(c, fixInput.SectionID, fixInput.Requirement)
}
