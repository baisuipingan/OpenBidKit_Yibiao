package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/http/middleware"
	"milobid-web/internal/service/commercial"
)

func TestCommercialAdminRoutesRequireAdministrator(t *testing.T) {
	e := echo.New()
	e.HTTPErrorHandler = httpx.ErrorHandler

	api := e.Group("/api")
	// Inject authenticated member role (non-admin)
	api.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, "00000000-0000-0000-0000-000000000001")
			c.Set(middleware.CtxUserID, "00000000-0000-0000-0000-000000000002")
			c.Set(middleware.CtxRole, "member")
			return next(c)
		}
	})

	h := NewCommercial(&commercial.Service{})
	h.Register(api)

	adminPaths := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/commercial/config", `{"requireUnlockPay":true}`},
		{http.MethodPost, "/api/commercial/recharge", `{"delta":10}`},
		{http.MethodPost, "/api/commercial/assist-orders/order-1/update", `{"status":"assigned"}`},
		{http.MethodGet, "/api/commercial/smtp", ""},
		{http.MethodPost, "/api/commercial/smtp", `{"host":"smtp.example.com","fromEmail":"a@b.com"}`},
		{http.MethodPost, "/api/commercial/smtp/test", `{"recipientEmail":"a@b.com"}`},
	}

	for _, tc := range adminPaths {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s with member role returned status %d, want 403", tc.method, tc.path, rec.Code)
		}
	}
}
