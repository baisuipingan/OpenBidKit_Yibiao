package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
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

func TestImageProfileHTTP(t *testing.T) {
	dsn := os.Getenv("YIBIAO_IMAGE_PROFILES_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set YIBIAO_IMAGE_PROFILES_TEST_DATABASE_URL to a disposable PostgreSQL database")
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
	var tenant string
	if err := pool.QueryRow(ctx, "INSERT INTO tenants(slug,name) VALUES($1,'Image HTTP') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/comfy/history":
			fmt.Fprint(w, "{}")
			return
		case "/comfy/object_info":
			fmt.Fprint(w, `{"CheckpointLoaderSimple":{"input":{"required":{"ckpt_name":[["fixture.safetensors"],{}]}}}}`)
			return
		case "/comfy/prompt":
			if r.Header.Get("Authorization") != "" || r.Method != http.MethodPost {
				t.Error("unexpected ComfyUI authorization or method")
			}
			fmt.Fprint(w, `{"prompt_id":"job-id"}`)
			return
		case "/comfy/history/job-id":
			fmt.Fprint(w, `{"job-id":{"status":{"status_str":"success","completed":true},"outputs":{"7":{"images":[{"filename":"fixture.png","type":"output"}]}}}}`)
			return
		case "/comfy/view":
			_, _ = w.Write(imageBytes.Bytes())
			return
		}
		if r.URL.Path != "/v1/models/gemini-fixture:generateContent" || r.Header.Get("x-goog-api-key") != "fixture-google-key" {
			t.Errorf("unexpected image endpoint %s", r.URL)
		}
		fmt.Fprintf(w, "{\"candidates\":[{\"content\":{\"parts\":[{\"inlineData\":{\"data\":%q}}]}}]}", base64.StdEncoding.EncodeToString(imageBytes.Bytes()))
	}))
	defer upstream.Close()
	server := echo.New()
	server.HTTPErrorHandler = httpx.ErrorHandler
	group := server.Group("", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, tenant)
			c.Set(middleware.CtxRole, "owner")
			return next(c)
		}
	})
	svc := settings.NewService(pool, secret.PlainCipher{}, "", slog.Default())
	if err := svc.SaveText(ctx, tenant, settings.SaveTextRequest{Provider: "official", Model: "REASONING"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveImageModel(ctx, tenant, settings.SaveImageModelRequest{Provider: "official"}); err != nil {
		t.Fatal(err)
	}
	legacyProfiles := func() string {
		t.Helper()
		var previous string
		if err := pool.QueryRow(ctx, `SELECT jsonb_build_array(extra #> '{text_model_profiles,official}',
extra #> '{image_model_profiles,official}')::text FROM tenant_settings WHERE tenant_id=$1`, tenant).Scan(&previous); err != nil {
			t.Fatal(err)
		}
		return previous
	}
	previousProfiles := legacyProfiles()
	svc.DisableLegacyOfficialIntegration()
	NewConfig(svc, nil).Register(group)
	NewAI(svc, nil).Register(group)
	post := func(path, body string, status int, ok bool) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		var response struct{ OK bool }
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || rec.Code != status || response.OK != ok {
			t.Fatalf("%s: HTTP %d: %s (%v)", path, rec.Code, rec.Body.String(), err)
		}
		return rec.Body.String()
	}
	for _, check := range []struct {
		path, body string
		status     int
	}{
		{"/config/save", `{"developer_mode":true,"text_model_provider":"official"}`, 400},
		{"/config/save-text", `{"provider":"official"}`, 400},
		{"/config/save-image", `{"image_model":{"provider":"official"}}`, 400},
		{"/config/list-models", `{}`, 200},
		{"/config/list-models", `{"model_list_kind":"image"}`, 200},
		{"/ai/chat", `{"messages":[{"role":"user","content":"fixture"}]}`, 200},
		{"/ai/test-image-model", `{}`, 200},
		{"/ai/generate-image", `{}`, 200},
	} {
		response := post(check.path, check.body, check.status, false)
		if !strings.Contains(response, settings.ErrLegacyOfficialProvider.Error()) {
			t.Fatalf("%s did not offer a provider change: %s", check.path, response)
		}
	}
	response := post("/config/load", `{}`, 200, true)
	if !strings.Contains(response, `"text_model_provider":"official"`) || !strings.Contains(response, `"developer_mode":false`) {
		t.Fatalf("legacy settings could not be loaded or a rejected request changed the settings: %s", response)
	}
	response = post("/config/status", `{}`, 200, true)
	if !strings.Contains(response, `"imageReady":false`) || !strings.Contains(response, `"textReady":false`) {
		t.Fatalf("legacy model unexpectedly ready: %s", response)
	}
	post("/config/save", `{"text_model_provider":"custom","text_model_profiles":{"official":{"model_name":"ignored"}},"image_model":{"provider":"milorouter"},"image_model_profiles":{"official":{"model_name":"ignored"}}}`, 200, true)
	if currentProfiles := legacyProfiles(); currentProfiles != previousProfiles {
		t.Fatal("switching providers changed the legacy profile data")
	}
	base := upstream.URL + "/v1"
	body := fmt.Sprintf("{\"image_model\":{\"provider\":\"google-ai-studio\"},\"image_model_profiles\":{\"google-ai-studio\":{\"base_url\":%q,\"api_key\":\"fixture-google-key\",\"model_name\":\"gemini-fixture\",\"image_size\":\"1K\",\"request_mode\":\"normal\"}}}", base)
	post("/config/save", body, 200, true)
	post("/ai/test-image-model", "{}", 200, true)
	post("/config/save-image", "{\"image_provider\":\"volcengine\"}", 200, true)
	response = post("/config/load", "{}", 200, true)
	if strings.Contains(response, "fixture-google-key") || !strings.Contains(response, "\"api_key\":\"__CONFIGURED__\"") {
		t.Fatal("image profiles did not expose masked state")
	}
	body = fmt.Sprintf("{\"image_model\":{\"provider\":\"google-ai-studio\",\"base_url\":%q,\"api_key\":\"__CONFIGURED__\",\"model_name\":\"gemini-fixture\",\"image_size\":\"1K\"}}", base)
	post("/ai/test-image-model", body, 200, true)
	body = fmt.Sprintf("{\"image_model\":{\"provider\":\"google-ai-studio\",\"base_url\":%q,\"api_key\":\"__CONFIGURED__\",\"model_name\":\"gemini-fixture\",\"image_size\":\"1K\"}}", base+"/changed")
	post("/ai/test-image-model", body, 200, false)
	post("/config/save-image", "{\"image_provider\":\"google-ai-studio\"}", 200, true)
	if response := post("/config/status", "{}", 200, true); !strings.Contains(response, "\"imageReady\":true") {
		t.Fatal("switching profiles did not restore the last test status")
	}

	body = fmt.Sprintf(`{"image_model":{"provider":"comfyui","base_url":%q,"api_key":"","model_name":"","comfyui_workflow":"","image_size":"1024x1024"}}`, upstream.URL+"/comfy")
	post("/config/save", body, 200, true)
	post("/ai/test-image-model", "{}", 200, true)
	response = post("/config/status", "{}", 200, true)
	if !strings.Contains(response, `"imageReady":true`) || !strings.Contains(response, `"hasImageKey":false`) {
		t.Fatal("ComfyUI did not persist its test state without an API key")
	}
	post("/config/save-image", `{"image_provider":"google-ai-studio"}`, 200, true)
	post("/config/save-image", `{"image_provider":"comfyui"}`, 200, true)
	response = post("/config/status", "{}", 200, true)
	if !strings.Contains(response, `"imageReady":true`) {
		t.Fatal("switching providers lost ComfyUI test state")
	}
	post("/ai/generate-image", `{"prompt":"Fixture ComfyUI"}`, 200, true)
}
