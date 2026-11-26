package handler

import (
	"errors"
	"mime"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func (h *Export) PreviewWordPDF(c echo.Context) error {
	if h.svc == nil {
		return httpx.Fail(c, "EXPORT_PREVIEW_FAILED", "Word 分页预览尚未就绪")
	}
	tenant, _ := identity(c)
	project, err := projectUUID(c)
	if err != nil {
		return err
	}
	var request struct {
		AssetID string `json:"assetId"`
	}
	if err := c.Bind(&request); err != nil || uuid.Validate(request.AssetID) != nil {
		return httpx.BadRequest("缺少有效的 Word 导出文件标识")
	}
	preview, err := h.svc.PreviewWordPDF(c.Request().Context(), storage.Scope{
		TenantID: tenant, ProjectID: project.String(),
	}, request.AssetID)
	if errors.Is(err, artifact.ErrAssetNotFound) {
		return httpx.NotFound("当前项目中没有这个 Word 导出文件")
	}
	if err != nil {
		return httpx.Fail(c, "EXPORT_PREVIEW_FAILED", "无法生成 Word 分页预览，请稍后重试")
	}
	defer preview.Close()
	header := c.Response().Header()
	header.Set(echo.HeaderCacheControl, "private, no-store")
	header.Set(echo.HeaderContentDisposition, mime.FormatMediaType("inline", map[string]string{"filename": preview.FileName}))
	header.Set(echo.HeaderContentLength, strconv.FormatInt(preview.Size, 10))
	return c.Stream(http.StatusOK, "application/pdf", preview.File)
}
