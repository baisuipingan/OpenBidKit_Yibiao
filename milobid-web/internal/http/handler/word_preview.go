package handler

import (
	"errors"
	"strings"

	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/export"
	"milobid-web/internal/service/storage"
)

type wordPreviewRequest struct {
	SectionID string `json:"sectionId"`
	NodeID    string `json:"nodeId"`
	Value     string `json:"value"`
}

func previewNodeID(c echo.Context) (string, error) {
	var req wordPreviewRequest
	if err := c.Bind(&req); err != nil {
		return "", httpx.BadRequest("请求体格式错误")
	}
	id := strings.TrimSpace(firstNonEmpty(req.SectionID, req.NodeID, req.Value))
	if id == "" {
		return "", httpx.BadRequest("缺少预览小节")
	}
	return id, nil
}

// PreviewContentWord returns the current saved section as an in-memory DOCX.
func (h *Export) PreviewContentWord(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	sectionID, err := previewNodeID(c)
	if err != nil {
		return err
	}

	ctx := c.Request().Context()
	content, err := h.planSvc.ReadSectionPreviewContent(ctx, tenantID, pid, sectionID)
	if err != nil {
		return httpx.Internal(err)
	}
	figures, figureData := h.resolveSingleSectionCharts(ctx, tenantID, pid, sectionID)
	c.Response().Header().Set("Cache-Control", "no-store")
	if content == "" && len(figures) == 0 {
		return httpx.OKNull(c)
	}
	if h.svc == nil {
		return httpx.Fail(c, "PREVIEW_UNAVAILABLE", "Word 预览助手尚未部署")
	}
	templateID, err := h.planSvc.SelectedPreviewTemplate(ctx, tenantID, pid)
	if err != nil {
		return httpx.Internal(err)
	}
	format, err := h.technicalExportFormat(ctx, tenantID, templateID)
	if err != nil {
		return err
	}
	state, err := h.planSvc.LoadState(ctx, tenantID, pid)
	if err != nil {
		return httpx.Internal(err)
	}
	format = state.CompilationFormat(format)
	data, err := h.svc.PreviewSectionWithFigures(ctx, storage.Scope{TenantID: tenantID, ProjectID: pid}, sectionID, content, format, figures, figureData)
	if errors.Is(err, export.ErrInvalidSectionBody) {
		return httpx.Fail(c, "INVALID_SECTION_BODY", err.Error())
	}
	if err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(c, data)
}
