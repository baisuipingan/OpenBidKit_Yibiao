package handler

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service/settings"
)

type OfficialAccount struct {
	settings      *settings.Service
	bus           *events.Bus
	allowAccounts bool
}

func NewOfficialAccount(svc *settings.Service, bus *events.Bus, allowAccounts bool) *OfficialAccount {
	return &OfficialAccount{settings: svc, bus: bus, allowAccounts: allowAccounts}
}

func (h *OfficialAccount) Register(group *echo.Group) {
	allowed := middleware.RequireRole("owner", "admin")
	group.POST("/official-account/get-state", h.state)
	group.POST("/official-account/send-email-code", h.sendEmailCode, allowed)
	group.POST("/official-account/enable-anonymous", h.enableAnonymous, allowed)
	group.POST("/official-account/login-with-email", h.emailSession(false), allowed)
	group.POST("/official-account/bind-email", h.emailSession(true), allowed)
	group.POST("/official-account/refresh-balance", h.refresh, allowed)
	group.POST("/official-account/logout", h.logout, allowed)
	h.registerBilling(group, allowed)
}

func (h *OfficialAccount) RegisterModelProxy(e *echo.Echo) {
	e.POST("/internal/official-model/v1/chat/completions", h.forwardModel)
	e.POST("/internal/official-model/v1/images/generations", h.forwardModel)
}

func (h *OfficialAccount) state(c echo.Context) error {
	if !h.allowAccounts {
		state := settings.SignedOutOfficialAccount()
		state.Error = "当前工作台未启用官方账号登录"
		return httpx.OK(c, state)
	}
	role, _ := c.Get(middleware.CtxRole).(string)
	if role != "owner" && role != "admin" {
		return httpx.OK(c, settings.SignedOutOfficialAccount())
	}
	tenant, user := identity(c)
	state, err := h.settings.OfficialAccount(c.Request().Context(), tenant, user)
	if err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(c, state)
}

func (h *OfficialAccount) sendEmailCode(c echo.Context) error {
	if !h.allowAccounts {
		return httpx.Forbidden("当前工作台未启用官方账号登录")
	}
	var input struct {
		Email   string `json:"email"`
		Purpose string `json:"purpose"`
	}
	if c.Bind(&input) != nil || input.Purpose != "LOGIN" && input.Purpose != "BIND" {
		return httpx.BadRequest("请提交邮箱和验证用途")
	}
	tenant, user := identity(c)
	if err := h.settings.SendOfficialEmailCode(c.Request().Context(), tenant, user, input.Email, input.Purpose); err != nil {
		return officialAccountFailure(c, err)
	}
	return httpx.OK(c, true)
}

func (h *OfficialAccount) enableAnonymous(c echo.Context) error {
	if !h.allowAccounts {
		return httpx.Forbidden("当前工作台未启用官方账号登录")
	}
	tenant, user := identity(c)
	state, err := h.settings.EnableOfficialAnonymous(c.Request().Context(), tenant, user)
	if err != nil {
		return officialAccountFailure(c, err)
	}
	h.publish(tenant, user, state)
	return httpx.OK(c, state)
}

func (h *OfficialAccount) emailSession(bind bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		if !h.allowAccounts {
			return httpx.Forbidden("当前工作台未启用官方账号登录")
		}
		var input struct {
			Email string `json:"email"`
			Code  string `json:"code"`
		}
		if c.Bind(&input) != nil {
			return httpx.BadRequest("请提交邮箱和验证码")
		}
		tenant, user := identity(c)
		state, err := h.settings.LoginOfficialAccount(c.Request().Context(), tenant, user, input.Email, input.Code, bind)
		if err != nil {
			return officialAccountFailure(c, err)
		}
		h.publish(tenant, user, state)
		return httpx.OK(c, state)
	}
}

func (h *OfficialAccount) refresh(c echo.Context) error {
	if !h.allowAccounts {
		return httpx.Forbidden("当前工作台未启用官方账号登录")
	}
	tenant, user := identity(c)
	state, err := h.settings.RefreshOfficialBalance(c.Request().Context(), tenant, user)
	if err != nil {
		if errors.Is(err, settings.ErrOfficialLoginRequired) {
			h.publish(tenant, user, state)
		}
		return officialAccountFailure(c, err)
	}
	h.publish(tenant, user, state)
	return httpx.OK(c, state)
}

func (h *OfficialAccount) logout(c echo.Context) error {
	if !h.allowAccounts {
		return httpx.Forbidden("当前工作台未启用官方账号登录")
	}
	tenant, user := identity(c)
	if err := h.settings.LogoutOfficialAccount(c.Request().Context(), tenant, user); err != nil {
		return httpx.Internal(err)
	}
	state, err := h.settings.OfficialAccount(c.Request().Context(), tenant, user)
	if err != nil {
		return httpx.Internal(err)
	}
	h.publish(tenant, user, state)
	return httpx.OK(c, state)
}

func (h *OfficialAccount) publish(tenant, user string, state settings.OfficialAccountState) {
	if h.bus != nil {
		h.bus.Publish("official-account", events.Scope{TenantID: tenant, UserID: user}, state)
	}
}

func officialAccountFailure(c echo.Context, err error) error {
	switch {
	case errors.Is(err, settings.ErrOfficialAccountOwner):
		return httpx.Conflict("OFFICIAL_ACCOUNT_OWNER", err.Error())
	case errors.Is(err, settings.ErrOfficialLoginRequired):
		return httpx.Conflict("OFFICIAL_LOGIN_REQUIRED", err.Error())
	case errors.Is(err, settings.ErrOfficialBindRequired):
		return httpx.Conflict("OFFICIAL_BIND_REQUIRED", err.Error())
	case errors.Is(err, settings.ErrOfficialAccountActive):
		return httpx.Conflict("OFFICIAL_ACCOUNT_ACTIVE", err.Error())
	case errors.Is(err, settings.ErrOfficialSessionChanged):
		return httpx.Conflict("OFFICIAL_SESSION_CHANGED", err.Error())
	default:
		return httpx.Fail(c, "OFFICIAL_ACCOUNT_FAILED", err.Error())
	}
}

func (h *OfficialAccount) forwardModel(c echo.Context) error {
	key, ok := strings.CutPrefix(c.Request().Header.Get("Authorization"), "Bearer ")
	if !ok || !h.allowAccounts || len(key) != len("yb-official-")+72 || !strings.HasPrefix(key, "yb-official-") {
		return c.JSON(http.StatusUnauthorized, map[string]any{"error": map[string]string{"message": "官方账号模型会话不可用"}})
	}
	const maxModelRequest = 64 << 20
	data, err := io.ReadAll(io.LimitReader(c.Request().Body, maxModelRequest+1))
	if err != nil || len(data) > maxModelRequest {
		return c.JSON(http.StatusBadRequest, map[string]any{"error": map[string]string{"message": "无法读取官方模型请求"}})
	}
	var model struct {
		Model string `json:"model"`
	}
	isImage := strings.HasSuffix(c.Path(), "/images/generations")
	if err := json.Unmarshal(data, &model); err != nil || !validOfficialProxyModel(model.Model, isImage) {
		return c.JSON(http.StatusBadRequest, map[string]any{"error": map[string]string{"message": "官方模型名称无效"}})
	}
	upstream, tenant, owner, err := h.settings.ForwardOfficialModel(c.Request().Context(), key, data, isImage)
	if err != nil {
		status := http.StatusBadGateway
		message := "无法连接官方文本模型"
		if errors.Is(err, settings.ErrOfficialLoginRequired) {
			status, message = http.StatusUnauthorized, err.Error()
		}
		return c.JSON(status, map[string]any{"error": map[string]string{"message": message}})
	}
	defer upstream.Body.Close()
	response := c.Response()
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Accel-Buffering", "no")
	if upstream.StatusCode < 200 || upstream.StatusCode >= 300 {
		code := "official_model_error"
		if officialBalanceInsufficient(upstream) {
			code = "insufficient_balance"
			if h.bus != nil {
				h.bus.Publish("ai.balance", events.Scope{TenantID: tenant, UserID: owner}, true)
			}
		}
		status := upstream.StatusCode
		if status < http.StatusBadRequest {
			status = http.StatusBadGateway
		}
		return c.JSON(status, map[string]any{"error": map[string]string{"code": code, "message": "官方文本模型请求失败"}})
	}
	contentType, _, _ := mime.ParseMediaType(upstream.Header.Get("Content-Type"))
	if contentType != "text/event-stream" && contentType != "application/json" {
		return c.JSON(http.StatusBadGateway, map[string]any{"error": map[string]string{"message": "官方文本模型响应格式无效"}})
	}
	response.Header().Set("Content-Type", contentType)
	response.WriteHeader(upstream.StatusCode)
	buffer := make([]byte, 32<<10)
	for {
		read, readErr := upstream.Body.Read(buffer)
		if read > 0 {
			if _, err := response.Write(buffer[:read]); err != nil {
				return nil
			}
			response.Flush()
		}
		if readErr != nil {
			return nil
		}
	}
}

func validOfficialProxyModel(name string, isImage bool) bool {
	if isImage {
		return name == "IMAGE_GENERATION"
	}
	return name == "TEXT_GENERATION" || name == "REASONING"
}

func officialBalanceInsufficient(response *http.Response) bool {
	if response.StatusCode != http.StatusPaymentRequired {
		return false
	}
	var payload struct {
		Error struct{ Code string }
	}
	return json.NewDecoder(io.LimitReader(response.Body, 32<<10)).Decode(&payload) == nil && payload.Error.Code == "insufficient_balance"
}
