package handler

import (
	"io"

	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/charts"
)

// Charts 处理施工进度计划图与现场总平面布置图件接口（/api/charts/*）。
type Charts struct {
	svc *charts.Service
}

// NewCharts 创建施工图件 handler。
func NewCharts(svc *charts.Service) *Charts {
	return &Charts{svc: svc}
}

// Register 注册 /api/charts/* 路由。
func (h *Charts) Register(g *echo.Group) {
	g.GET("/charts/list", h.List)
	g.POST("/charts/ai-init-schedule", h.AIInitSchedule)
	g.POST("/charts/save", h.Save)
	g.POST("/charts/:id/render", h.Render)
	g.POST("/charts/upload-basemap", h.UploadBasemap)
	g.DELETE("/charts/:id", h.Delete)
}

// List 列出当前项目全部施工图件（含缩略图 URL 与绑定章节）。
func (h *Charts) List(c echo.Context) error {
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

// AIInitSchedule 根据招标工期、工程量清单与大纲自动生成初始施工工序表。
func (h *Charts) AIInitSchedule(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	var req charts.AIInitScheduleRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	res, err := h.svc.AIInitSchedule(c.Request().Context(), tenantID, pid, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, res)
}

// Save 创建或更新施工图件 spec_json、标题、绑定章节与暗标黑白开关。
func (h *Charts) Save(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	var req charts.SaveRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	saved, err := h.svc.Save(c.Request().Context(), tenantID, pid, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"chart": saved})
}

// Render 渲染高清 PNG 并写入资产库（支持服务端 Chromium 渲染或前端画布 PNG 落库）。
func (h *Charts) Render(c echo.Context) error {
	tenantID, userID := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	id := c.Param("id")
	if id == "" {
		return httpx.BadRequest("缺少图件标识")
	}
	var req charts.RenderRequest
	if c.Request().ContentLength != 0 {
		if err := c.Bind(&req); err != nil {
			return httpx.BadRequest("请求体格式错误")
		}
	}
	res, err := h.svc.Render(c.Request().Context(), tenantID, pid, userID, id, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, res)
}

// UploadBasemap 上传现场总平面布置图本地底图（PNG/JPG/WEBP/PDF），转换并落入资产库。
func (h *Charts) UploadBasemap(c echo.Context) error {
	tenantID, userID := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	fh, err := c.FormFile("file")
	if err != nil {
		return httpx.BadRequest("请上传底图文件（字段名 file）")
	}
	const maxBasemapBytes = 40 << 20
	if fh.Size > maxBasemapBytes {
		return httpx.Fail(c, "FILE_TOO_LARGE", "底图文件不能超过 40 MB")
	}
	f, err := fh.Open()
	if err != nil {
		return httpx.Internal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBasemapBytes+1))
	if err != nil {
		return httpx.Internal(err)
	}
	if int64(len(data)) > maxBasemapBytes {
		return httpx.Fail(c, "FILE_TOO_LARGE", "底图文件不能超过 40 MB")
	}
	res, err := h.svc.UploadBasemap(c.Request().Context(), tenantID, pid, userID, fh.Filename, data)
	if err != nil {
		return err
	}
	return httpx.OK(c, res)
}

// Delete 删除指定施工图件。
func (h *Charts) Delete(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	id := c.Param("id")
	if id == "" {
		return httpx.BadRequest("缺少图件标识")
	}
	if err := h.svc.Delete(c.Request().Context(), tenantID, pid, id); err != nil {
		return err
	}
	return httpx.OK(c, map[string]bool{"success": true})
}
