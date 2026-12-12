package handler

import (
	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/document"
)

// Document 处理同一投标项目下的多方案 / 多文本 CRUD、克隆派生、切换与设为主方案接口。
type Document struct {
	svc *document.Service
}

// NewDocument 创建项目内文档 handler。
func NewDocument(svc *document.Service) *Document {
	return &Document{svc: svc}
}

// Register 注册 /api/documents/* 路由。
func (h *Document) Register(g *echo.Group) {
	g.GET("/documents", h.List)
	g.POST("/documents/list", h.List)
	g.POST("/documents", h.Create)
	g.POST("/documents/create", h.Create)
	g.PATCH("/documents/:id", h.Update)
	g.POST("/documents/:id/activate", h.Activate)
	g.POST("/documents/:id/set-primary", h.SetPrimary)
	g.DELETE("/documents/:id", h.Delete)
}

// List 列出当前项目内的全部方案与文本（可按 docType / status 过滤）。
func (h *Document) List(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	docType := c.QueryParam("docType")
	status := c.QueryParam("status")
	if docType == "" && status == "" && c.Request().Method == echo.POST {
		var req struct {
			DocType string `json:"docType"`
			Status  string `json:"status"`
		}
		_ = c.Bind(&req)
		docType = req.DocType
		status = req.Status
	}
	res, err := h.svc.List(c.Request().Context(), tenantID, pid, docType, status)
	if err != nil {
		return err
	}
	return httpx.OK(c, res)
}

// Create 在当前项目内新建或克隆一份方案/文本（不设硬上限）。
func (h *Document) Create(c echo.Context) error {
	tenantID, userID := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	var req document.CreateRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	res, err := h.svc.Create(c.Request().Context(), tenantID, pid, userID, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, res)
}

// Update 修改方案/文本名称、分类、策略说明、版式或状态。
func (h *Document) Update(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	id := c.Param("id")
	if id == "" {
		return httpx.BadRequest("缺少方案标识")
	}
	var req document.UpdateRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	updated, err := h.svc.Update(c.Request().Context(), tenantID, pid, id, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"document": updated})
}

// Activate 切换工作台当前聚焦编辑的方案/文本（自动保存原活跃方案快照）。
func (h *Document) Activate(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	id := c.Param("id")
	if id == "" {
		return httpx.BadRequest("缺少方案标识")
	}
	res, err := h.svc.Activate(c.Request().Context(), tenantID, pid, id)
	if err != nil {
		return err
	}
	return httpx.OK(c, res)
}

// SetPrimary 将指定方案设为本项目主投标版本。
func (h *Document) SetPrimary(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	id := c.Param("id")
	if id == "" {
		return httpx.BadRequest("缺少方案标识")
	}
	updated, err := h.svc.SetPrimary(c.Request().Context(), tenantID, pid, id)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"document": updated})
}

// Delete 软删除指定方案/文本。
func (h *Document) Delete(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	id := c.Param("id")
	if id == "" {
		return httpx.BadRequest("缺少方案标识")
	}
	if err := h.svc.Delete(c.Request().Context(), tenantID, pid, id); err != nil {
		return err
	}
	return httpx.OK(c, map[string]bool{"success": true})
}
