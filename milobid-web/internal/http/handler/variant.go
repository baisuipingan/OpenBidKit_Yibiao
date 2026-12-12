package handler

import (
	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/variant"
)

// Variant 处理多方案候选版本快照、批量策略生成与择优激活接口。
type Variant struct {
	svc *variant.Service
}

// NewVariant 创建多方案 handler。
func NewVariant(svc *variant.Service) *Variant {
	return &Variant{svc: svc}
}

// Register 注册 /api/variants/* 路由。
func (h *Variant) Register(g *echo.Group) {
	g.GET("/variants/list", h.List)
	g.POST("/variants/snapshot", h.Snapshot)
	g.POST("/variants/batch-generate", h.BatchGenerate)
	g.POST("/variants/:id/activate", h.Activate)
	g.DELETE("/variants/:id", h.Delete)
}

// List 列出当前项目的全部候选方案。
func (h *Variant) List(c echo.Context) error {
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

// Snapshot 将当前工作副本保存为一个候选版本。
func (h *Variant) Snapshot(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	var req struct {
		Name         string `json:"name"`
		StrategyNote string `json:"strategyNote"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	created, err := h.svc.Snapshot(c.Request().Context(), tenantID, pid, req.Name, req.StrategyNote)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"variant": created})
}

// BatchGenerate 按不同策略批量排队生成候选方案。
func (h *Variant) BatchGenerate(c echo.Context) error {
	tenantID, userID := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	var req variant.BatchGenerateRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	status, err := h.svc.StartBatchGenerate(c.Request().Context(), tenantID, pid, userID, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{
		"batchTaskId": status.BatchTaskID,
		"totalCount":  status.TotalCount,
		"batchTask":   status,
	})
}

// Activate 选定某候选版本作为当前主投标版本并写回工作副本。
func (h *Variant) Activate(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	id := c.Param("id")
	if id == "" {
		return httpx.BadRequest("缺少候选方案标识")
	}
	res, err := h.svc.Activate(c.Request().Context(), tenantID, pid, id)
	if err != nil {
		return err
	}
	return httpx.OK(c, res)
}

// Delete 删除指定候选方案。
func (h *Variant) Delete(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	id := c.Param("id")
	if id == "" {
		return httpx.BadRequest("缺少候选方案标识")
	}
	if err := h.svc.Delete(c.Request().Context(), tenantID, pid, id); err != nil {
		return err
	}
	return httpx.OK(c, map[string]bool{"success": true})
}
