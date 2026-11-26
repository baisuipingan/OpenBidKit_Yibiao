package handler

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service/secret"
	"github.com/patrick/yibiao-web/internal/service/settings"
)

func TestTextProfileHTTP(t *testing.T) {
	dsn := os.Getenv("YIBIAO_TEXT_PROFILE_HTTP_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set YIBIAO_TEXT_PROFILE_HTTP_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	ctx := t.Context()
	if err := db.Migrate(ctx, config.DBConfig{URL: dsn}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tenantID string
	if err := pool.QueryRow(ctx, "INSERT INTO tenants(slug,name) VALUES($1,'Text profile HTTP') RETURNING id",
		"text-profile-http-"+uuid.NewString()).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-text-key" {
			t.Error("wrong credentials")
		}
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, "{\"data\":[{\"id\":\"fixture-model\"}]}")
		case "/v1/chat/completions":
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("invalid request: %v", err)
			}
			if payload["model"] != "fixture-model" || payload["stream"] != false || payload["max_completion_tokens"] != 8192.0 ||
				payload["reasoning_effort"] != "high" || payload["temperature"] != 0.0 {
				t.Errorf("settings were not applied: %v", payload)
			}
			fmt.Fprint(w, "{\"choices\":[{\"message\":{\"content\":\"fixture reply\"}}]}")
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	server := echo.New()
	server.HTTPErrorHandler = httpx.ErrorHandler
	group := server.Group("", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, tenantID)
			return next(c)
		}
	})
	svc := settings.NewService(pool, secret.PlainCipher{}, "", slog.Default())
	NewConfig(svc, nil).Register(group)
	NewAI(svc, nil).Register(group)
	post := func(path, body string, wantStatus int, wantOK bool) (json.RawMessage, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, req)
		var envelope struct {
			OK   bool
			Data json.RawMessage
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil || recorder.Code != wantStatus || envelope.OK != wantOK {
			t.Fatalf("%s: HTTP %d: %s (%v)", path, recorder.Code, recorder.Body.String(), err)
		}
		return envelope.Data, recorder.Body.String()
	}

	base := upstream.URL + "/v1"
	body := fmt.Sprintf("{\"text_model_provider\":\"custom\",\"text_model_profiles\":{\"custom\":{\"base_url\":%q,\"model_name\":\"fixture-model\",\"api_key\":\"fixture-text-key\",\"reasoning_effort\":\"high\",\"temperature_enabled\":true,\"temperature\":0,\"output_token_limit\":8192,\"concurrency_limit\":7,\"request_mode\":\"normal\"}}}", base)
	post("/config/save", body, http.StatusOK, true)
	post("/config/save-text", "{\"text_provider\":\"deepseek\"}", http.StatusOK, true)
	_, loaded := post("/config/load", "{}", http.StatusOK, true)
	if strings.Contains(loaded, "fixture-text-key") || !strings.Contains(loaded, "\"api_key\":\"__CONFIGURED__\"") ||
		!strings.Contains(loaded, "\"concurrency_limit\":7") {
		t.Fatalf("wrong configuration published: %s", loaded)
	}
	body = fmt.Sprintf("{\"model_list_kind\":\"text\",\"text_model_provider\":\"custom\",\"api_key\":\"__CONFIGURED__\",\"base_url\":%q,\"image_model\":{\"provider\":\"custom\",\"base_url\":\"https://image.example\",\"api_key\":\"__CONFIGURED__\"}}", base)
	data, _ := post("/config/list-models", body, http.StatusOK, true)
	if !strings.Contains(string(data), "fixture-model") {
		t.Fatalf("model list did not return the selected provider: %s", data)
	}
	body = fmt.Sprintf("{\"model_list_kind\":\"text\",\"text_model_provider\":\"custom\",\"api_key\":\"__CONFIGURED__\",\"base_url\":%q}", upstream.URL+"/different-api")
	post("/config/list-models", body, http.StatusOK, false)
	post("/config/save-text", "{\"text_provider\":\"custom\"}", http.StatusOK, true)
	data, _ = post("/ai/chat", "{\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}", http.StatusOK, true)
	if string(data) != "\"fixture reply\"" {
		t.Fatalf("unexpected reply: %s", data)
	}
}
