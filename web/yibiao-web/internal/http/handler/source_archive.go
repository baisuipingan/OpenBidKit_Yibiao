package handler

import (
	"mime"
	"net/http"
	"os"

	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
)

func (h *Root) sourceFilename() string {
	return "openbidkit-" + h.version + "-source.tar.gz"
}

func (h *Root) SourceStatus(c echo.Context) error {
	info, err := os.Stat(h.sourceArchive)
	return httpx.OK(c, map[string]any{
		"available": err == nil && info.Mode().IsRegular() && info.Size() > 0,
		"fileName":  h.sourceFilename(),
	})
}

func (h *Root) DownloadSource(c echo.Context) error {
	file, err := os.Open(h.sourceArchive)
	if err != nil {
		return httpx.NotFound("当前版本未配置源码归档")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return httpx.NotFound("当前版本未配置源码归档")
	}
	header := c.Response().Header()
	header.Set(echo.HeaderContentType, "application/gzip")
	header.Set(echo.HeaderContentDisposition, mime.FormatMediaType("attachment", map[string]string{"filename": h.sourceFilename()}))
	header.Set(echo.HeaderCacheControl, "private, no-store")
	http.ServeContent(c.Response(), c.Request(), h.sourceFilename(), info.ModTime(), file)
	return nil
}
