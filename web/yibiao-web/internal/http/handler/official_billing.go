package handler

import (
	"errors"

	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/settings"
)

func (h *OfficialAccount) registerBilling(group *echo.Group, allowed echo.MiddlewareFunc) {
	for _, action := range []string{
		"get-transactions", "get-recharge-options", "get-recharge-orders", "get-recharge-order",
		"create-recharge-order", "close-recharge-order", "get-invoice-application", "create-invoice-application",
		"get-invoice-info", "save-invoice-info", "redeem-code",
	} {
		group.POST("/official-account/"+action, func(c echo.Context) error {
			return h.billing(c, action)
		}, allowed)
	}
}

type officialBillingRequest struct {
	Code            string `json:"code"`
	Current         int    `json:"current"`
	SourceAccountID string `json:"sourceAccountId"`
	OrderNo         string `json:"orderNo"`
	ProductID       string `json:"productId"`
	InvoiceTitle    string `json:"invoiceTitle"`
	TaxpayerNo      string `json:"taxpayerNo"`
	ReceiverEmail   string `json:"receiverEmail"`
	Version         *int64 `json:"version"`
	settings.OfficialInvoiceInfo
}

func (h *OfficialAccount) billing(c echo.Context, action string) error {
	if !h.allowAccounts {
		return httpx.Forbidden("当前工作台未启用官方账号登录")
	}
	var input officialBillingRequest
	if err := c.Bind(&input); err != nil {
		return httpx.BadRequest("官方账户请求格式错误")
	}
	ctx := c.Request().Context()
	tenant, user := identity(c)
	if action == "get-invoice-info" {
		info, err := h.settings.OfficialInvoiceInfo(ctx, tenant, user)
		if err != nil {
			return httpx.Internal(err)
		}
		return httpx.OK(c, info)
	}
	if action == "save-invoice-info" {
		if err := h.settings.SaveOfficialInvoiceInfo(ctx, tenant, user, input.OfficialInvoiceInfo); err != nil {
			return officialAccountFailure(c, err)
		}
		return httpx.OKNull(c)
	}
	billing, err := h.settings.OfficialBilling(ctx, tenant, user)
	if err != nil {
		return officialAccountFailure(c, err)
	}

	var result any
	var order settings.OfficialRechargeOrder
	switch action {
	case "get-transactions":
		result, err = billing.Transactions(ctx, input.Current, input.SourceAccountID)
	case "get-recharge-options":
		result, err = billing.RechargeOptions(ctx)
	case "get-recharge-orders":
		result, err = billing.RechargeOrders(ctx, input.Current, input.SourceAccountID)
	case "get-recharge-order":
		order, err = billing.RechargeOrder(ctx, input.OrderNo)
	case "create-recharge-order":
		order, err = billing.CreateRechargeOrder(ctx, input.ProductID)
	case "close-recharge-order":
		order, err = billing.CloseRechargeOrder(ctx, input.OrderNo)
	case "get-invoice-application":
		result, err = billing.InvoiceApplication(ctx, input.OrderNo)
	case "create-invoice-application":
		err = billing.CreateInvoiceApplication(ctx, input.OrderNo, settings.OfficialInvoiceInput{
			TitleType: input.TitleType, InvoiceTitle: input.InvoiceTitle, TaxpayerNo: input.TaxpayerNo,
			ReceiverEmail: input.ReceiverEmail, Version: input.Version,
		})
	case "redeem-code":
		var point string
		point, err = billing.RedeemCode(ctx, input.Code)
		if err == nil {
			result = map[string]string{"redeemedPoint": point}
			if state, refreshErr := h.settings.RefreshOfficialBalance(ctx, tenant, user); refreshErr == nil {
				h.publish(tenant, user, state)
			}
		}
	}

	if order.OrderNo != "" {
		h.publishRechargeOrder(tenant, user, order, action == "create-recharge-order")
		result = order
		if order.Status == "PAID" {
			if state, refreshErr := h.settings.RefreshOfficialBalance(ctx, tenant, user); refreshErr == nil {
				h.publish(tenant, user, state)
			}
		}
	}
	if err != nil {
		if errors.Is(err, settings.ErrOfficialLoginRequired) {
			h.publish(tenant, user, settings.SignedOutOfficialAccount())
		}
		return officialAccountFailure(c, err)
	}
	if result == nil {
		return httpx.OKNull(c)
	}
	return httpx.OK(c, result)
}

func (h *OfficialAccount) publishRechargeOrder(tenant, user string, order settings.OfficialRechargeOrder, created bool) {
	if h.bus == nil {
		return
	}
	order.QRCode = nil
	h.bus.Publish("official-order", events.Scope{TenantID: tenant, UserID: user},
		map[string]any{"order": order, "created": created})
}
