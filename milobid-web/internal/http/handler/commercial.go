package handler

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/http/middleware"
	"milobid-web/internal/service"
	"milobid-web/internal/service/commercial"
	"milobid-web/internal/service/settings"
)

// Commercial 处理商业化账户台账、额度解锁、工程师协助工单与成品邮件交付接口。
type Commercial struct {
	svc  *commercial.Service
	plan *service.TechnicalPlanService
}

func NewCommercial(svc *commercial.Service) *Commercial {
	return &Commercial{svc: svc}
}

func (h *Commercial) SetPlanService(plan *service.TechnicalPlanService) { h.plan = plan }

func (h *Commercial) Register(g *echo.Group) {
	g.GET("/commercial/account", h.GetAccount)
	g.POST("/commercial/config", h.UpdateConfig, middleware.RequireAdministrator)
	g.POST("/commercial/recharge", h.Recharge, middleware.RequireAdministrator)
	g.POST("/commercial/unlock-export", h.UnlockExport)

	g.GET("/commercial/assist-orders", h.ListAssistOrders)
	g.POST("/commercial/assist-orders", h.CreateAssistOrder)
	g.POST("/commercial/assist-orders/:id/update", h.UpdateAssistOrder, middleware.RequireAdministrator)

	g.GET("/commercial/smtp", h.GetSMTP, middleware.RequireAdministrator)
	g.POST("/commercial/smtp", h.SaveSMTP, middleware.RequireAdministrator)
	g.POST("/commercial/smtp/test", h.TestSMTP, middleware.RequireAdministrator)

	g.POST("/commercial/deliver-email", h.DeliverEmail)
	g.GET("/commercial/email-logs", h.ListEmailLogs)
}

func (h *Commercial) RegisterPublic(g *echo.Group) {
	g.GET("/commercial/delivery/:token", h.DownloadDeliveryAsset)
	g.HEAD("/commercial/delivery/:token", h.DownloadDeliveryAsset)
}

func resolveOptionalProjectID(c echo.Context, explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed
	}
	if q := strings.TrimSpace(c.QueryParam("projectId")); q != "" {
		return q
	}
	pid, _ := projectID(c)
	return strings.TrimSpace(pid)
}

func (h *Commercial) GetAccount(c echo.Context) error {
	tenantID, _ := identity(c)
	pid := resolveOptionalProjectID(c, "")
	view, err := h.svc.GetAccount(c.Request().Context(), tenantID, pid)
	if err != nil {
		return err
	}
	return httpx.OK(c, view)
}

func (h *Commercial) UpdateConfig(c echo.Context) error {
	tenantID, _ := identity(c)
	var req struct {
		PlanTier         *string                 `json:"planTier"`
		RequireUnlockPay *bool                   `json:"requireUnlockPay"`
		ModelPresets     *[]settings.ModelPreset `json:"modelPresets"`
		ProjectID        string                  `json:"projectId"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求参数格式错误")
	}
	pid := resolveOptionalProjectID(c, req.ProjectID)
	view, err := h.svc.UpdateConfig(c.Request().Context(), tenantID, pid, commercial.UpdateConfigRequest{
		PlanTier:         req.PlanTier,
		RequireUnlockPay: req.RequireUnlockPay,
		ModelPresets:     req.ModelPresets,
	})
	if err != nil {
		return err
	}
	return httpx.OK(c, view)
}

func (h *Commercial) Recharge(c echo.Context) error {
	tenantID, userID := identity(c)
	var req struct {
		Delta     int32  `json:"delta"`
		ProjectID string `json:"projectId"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("充值参数格式错误")
	}
	pid := resolveOptionalProjectID(c, req.ProjectID)
	view, err := h.svc.RechargeCredits(c.Request().Context(), tenantID, userID, pid, req.Delta)
	if err != nil {
		return err
	}
	return httpx.OK(c, view)
}

func (h *Commercial) UnlockExport(c echo.Context) error {
	tenantID, userID := identity(c)
	var req struct {
		ProjectID string `json:"projectId"`
	}
	_ = c.Bind(&req)
	pid := resolveOptionalProjectID(c, req.ProjectID)
	view, err := h.svc.UnlockProjectExport(c.Request().Context(), tenantID, pid, userID)
	if err != nil {
		return err
	}
	return httpx.OK(c, view)
}

func (h *Commercial) CreateAssistOrder(c echo.Context) error {
	tenantID, userID := identity(c)
	var req commercial.CreateAssistOrderRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("提交工单参数格式错误")
	}
	req.ProjectID = resolveOptionalProjectID(c, req.ProjectID)
	order, err := h.svc.CreateAssistOrder(c.Request().Context(), tenantID, userID, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"order": order})
}

func (h *Commercial) ListAssistOrders(c echo.Context) error {
	tenantID, userID := identity(c)
	role, _ := c.Get(middleware.CtxRole).(string)
	isAdmin := middleware.IsAdministrator(role)
	status := c.QueryParam("status")
	orders, err := h.svc.ListAssistOrders(c.Request().Context(), tenantID, userID, isAdmin, status)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"orders": orders})
}

func (h *Commercial) UpdateAssistOrder(c echo.Context) error {
	tenantID, _ := identity(c)
	orderID := strings.TrimSpace(c.Param("id"))
	if orderID == "" {
		return httpx.BadRequest("缺少工单 ID")
	}
	var req commercial.UpdateAssistOrderRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("更新工单参数格式错误")
	}
	order, err := h.svc.UpdateAssistOrder(c.Request().Context(), tenantID, orderID, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"order": order})
}

func (h *Commercial) GetSMTP(c echo.Context) error {
	tenantID, _ := identity(c)
	view, err := h.svc.GetSMTPView(c.Request().Context(), tenantID)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"smtp": view})
}

func (h *Commercial) SaveSMTP(c echo.Context) error {
	tenantID, _ := identity(c)
	var req commercial.SaveSMTPRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("SMTP 参数格式错误")
	}
	view, err := h.svc.SaveSMTPConfig(c.Request().Context(), tenantID, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"smtp": view})
}

func (h *Commercial) TestSMTP(c echo.Context) error {
	tenantID, _ := identity(c)
	var req struct {
		RecipientEmail string `json:"recipientEmail"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("测试邮箱参数格式错误")
	}
	if err := h.svc.TestSMTP(c.Request().Context(), tenantID, req.RecipientEmail); err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{
		"success": true,
		"message": "测试邮件发送成功，请查收邮箱",
	})
}

func (h *Commercial) DeliverEmail(c echo.Context) error {
	tenantID, _ := identity(c)
	var req commercial.DeliverEmailRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("邮件交付参数格式错误")
	}
	pid := resolveOptionalProjectID(c, req.ProjectID)
	if req.DocumentID != "" {
		if h.plan == nil || req.AssetID == "" {
			return httpx.BadRequest("请先复核本版成品并定稿")
		}
		check, err := h.plan.ReviewDelivery(c.Request().Context(), tenantID, pid, req.DocumentID, service.DeliveryConfirmation{})
		if err != nil {
			return err
		}
		if !check.Final || check.AssetID != req.AssetID {
			return httpx.BadRequest("检查稿已变化，请重新复核并定稿")
		}
	}
	res, err := h.svc.DeliverProjectExportEmail(c.Request().Context(), tenantID, pid, req)
	if err != nil {
		return err
	}
	return httpx.OK(c, res)
}

func (h *Commercial) ListEmailLogs(c echo.Context) error {
	tenantID, _ := identity(c)
	pid := resolveOptionalProjectID(c, "")
	logs, err := h.svc.ListEmailDeliveryLogs(c.Request().Context(), tenantID, pid)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{"logs": logs})
}

func (h *Commercial) DownloadDeliveryAsset(c echo.Context) error {
	token := strings.TrimSpace(c.Param("token"))
	if token == "" {
		return httpx.BadRequest("缺少下载令牌")
	}
	rc, asset, err := h.svc.OpenDeliveryAsset(c.Request().Context(), token)
	if err != nil {
		if apiErr, ok := err.(*httpx.APIError); ok {
			return c.JSON(http.StatusForbidden, map[string]any{
				"ok":    false,
				"error": apiErr,
			})
		}
		return err
	}
	defer rc.Close()
	return streamAssetResponse(c, asset, rc, false)
}
