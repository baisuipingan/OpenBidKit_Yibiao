package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/auth"
	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service/agent/globalfacts"
)

func TestAdministratorRoutesRejectMember(t *testing.T) {
	mgr := auth.NewManager(config.AuthConfig{
		JWTSecret: "fixture-signing-key", AccessTokenTTL: time.Hour,
	})
	memberToken, _, err := mgr.IssueAccessToken(uuid.NewString(), uuid.NewString(), "member")
	if err != nil {
		t.Fatal(err)
	}
	server := echo.New()
	server.HTTPErrorHandler = httpx.ErrorHandler
	group := server.Group("/api", middleware.Auth(mgr, nil), middleware.ProjectScope())
	(&Config{}).Register(group)
	(&AI{}).Register(group)
	(&Agent{}).Register(group)
	(&AgentTool{}).RegisterClient(group)
	(&Credential{}).Register(group)
	(&DeveloperLayout{}).Register(group)
	(&StorageUsage{}).Register(group)
	(&Event{}).Register(group)
	(&Outline{}).Register(group)
	(&BidAnalysis{}).Register(group)
	(&Task{globalFacts: &globalfacts.Runner{}}).Register(group)
	(&Content{}).Register(group)
	(&Consistency{}).Register(group)

	for _, path := range []string{
		"/config/load",
		"/config/save",
		"/config/save-text",
		"/config/save-image",
		"/config/list-models",
		"/config/get-model-info",
		"/config/web-pet/update",
		"/auto-confirmation/set-enabled",
		"/ai/chat",
		"/ai/request-json",
		"/ai/developer-expansion-json",
		"/ai/test-image-model",
		"/ai/test-jev",
		"/ai/generate-image",
		"/agent/self-check",
		"/agent/health",
		"/agent/monitor",
		"/agent/monitor-task",
		"/agent/test-push-question",
		"/developer-token-stats/get",
		"/developer-token-stats/reset",
		"/developer-layout-figure/reset",
		"/developer-layout-figure/render",
		"/developer-layout-figure/render-preview",
		"/credential-library/import-test-data",
		"/storage/get-usage",
		"/storage/clean",
		"/outline/generate",
		"/bid-analysis/start",
	} {
		t.Run(path, func(t *testing.T) {
			assertAdministratorRoute(t, server, http.MethodPost, path, memberToken)
		})
	}
	for _, path := range []string{
		"/agent/monitor-task/task/outputs/asset/download",
		"/events?topics=agent.monitor",
		"/events?topics=task,agent.monitor",
	} {
		t.Run(path, func(t *testing.T) {
			assertAdministratorRoute(t, server, http.MethodGet, path, memberToken)
		})
	}

	for _, path := range []string{
		"/tasks/start-outline-generation",
		"/tasks/start-bid-analysis",
		"/tasks/start-global-facts-generation",
		"/tasks/start-content-generation",
		"/content/generate",
		"/consistency/check",
		"/consistency/repair",
	} {
		t.Run(path+"/override", func(t *testing.T) {
			body := strings.NewReader(`{"provider":{"baseUrl":"https://fixture.example","apiKey":"fixture","model":"fixture"}}`)
			request := httptest.NewRequest(http.MethodPost, "/api"+path, body)
			request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			request.Header.Set(echo.HeaderAuthorization, "Bearer "+memberToken)
			request.Header.Set("X-Project-Id", uuid.NewString())
			response := httptest.NewRecorder()
			server.ServeHTTP(response, request)
			if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "请联系工作区管理员配置模型") {
				t.Fatalf("%s override returned %d: %s", path, response.Code, response.Body)
			}
		})
	}
}

func assertAdministratorRoute(t *testing.T, server *echo.Echo, method, path, memberToken string) {
	t.Helper()
	for _, check := range []struct {
		token string
		code  int
	}{
		{"", http.StatusUnauthorized},
		{memberToken, http.StatusForbidden},
	} {
		request := httptest.NewRequest(method, "/api"+path, strings.NewReader(`{}`))
		request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		request.Header.Set("X-Role", "owner")
		if check.token != "" {
			request.Header.Set(echo.HeaderAuthorization, "Bearer "+check.token)
		}
		response := httptest.NewRecorder()
		server.ServeHTTP(response, request)
		if response.Code != check.code {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.Code, check.code, response.Body)
		}
	}
}
