package handler

import (
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/wordconvert"
)

func RegisterWordConversion(group *echo.Group, svc *wordconvert.Service) {
	group = group.Group("/dual-layer-pdf")
	group.POST("/get-environment", func(c echo.Context) error {
		backends := make([]map[string]string, 0, 1)
		if wordconvert.Available() {
			backends = append(backends, map[string]string{"type": "libreoffice", "label": "LibreOffice"})
		}
		return httpx.OK(c, map[string]any{"backends": backends, "ocrDependencyId": "", "serverOcr": wordconvert.OCRAvailable()})
	})
	for _, action := range []string{"get-state", "add-files", "remove-item", "clear", "set-outputs", "start", "cancel", "retry-item"} {
		group.POST("/"+action, func(c echo.Context) error {
			tenantID, userID := identity(c)
			project, err := projectID(c)
			if err != nil {
				return err
			}
			var input wordconvert.Command
			if err := c.Bind(&input); err != nil {
				return httpx.BadRequest("请求体格式错误")
			}
			state, err := svc.Execute(c.Request().Context(), events.Scope{TenantID: tenantID, UserID: userID, ProjectID: project}, action, input)
			if err != nil {
				return httpx.Fail(c, "WORD_CONVERSION_FAILED", err.Error())
			}
			return httpx.OK(c, state)
		})
	}
}
