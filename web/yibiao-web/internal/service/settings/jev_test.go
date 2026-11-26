package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/service/secret"
)

type jevRoundTripper func(*http.Request) (*http.Response, error)

func (f jevRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestJevProtocol(t *testing.T) {
	for _, scenario := range []struct {
		name, body string
		status     int
		wantError  string
	}{
		{"valid", `{"answers":{"result":{"noul":0.9}}}`, 200, ""},
		{"missing", `{"answers":{"result":{}}}`, 200, errJevInvalidAnswer.Error()},
		{"invalid", `{"answers":{"result":{"noul":1.2}}}`, 200, errJevInvalidAnswer.Error()},
		{"unauthorized", `provider private data`, 401, "Jev 请求失败（HTTP 401）"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			client := &http.Client{Transport: jevRoundTripper(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodPost || req.URL.String() != defaultJevURL {
					t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				}
				if req.Header.Get("Authorization") != "Bearer dummy-key" ||
					req.Header.Get("TypeSafe-Danger-Zone-Long-Context") != "true" {
					t.Fatal("missing Jev authentication or protocol header")
				}
				var payload struct {
					Model     string
					State     string
					Questions map[string]struct{ Instructions, Type string }
				}
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				if payload.Model != defaultJevModel || payload.State != "fixture" ||
					payload.Questions["result"].Type != "noul" || payload.Questions["result"].Instructions != "question" {
					t.Fatal("unexpected Jev request structure")
				}
				return &http.Response{StatusCode: scenario.status, Body: io.NopCloser(strings.NewReader(scenario.body))}, nil
			})}
			value, err := requestJevNoul(context.Background(), client, JevProvider{defaultJevURL, defaultJevModel, "dummy-key"}, "fixture", "question")
			if scenario.wantError != "" {
				if err == nil || err.Error() != scenario.wantError {
					t.Fatalf("error = %v, want %s", err, scenario.wantError)
				}
			} else if err != nil || value != 0.9 {
				t.Fatalf("probability = %v, error = %v", value, err)
			}
		})
	}
}

func TestJevStoredKeyStaysWithOrigin(t *testing.T) {
	saved := JevProvider{defaultJevURL, defaultJevModel, "saved-key"}
	same := "https://api.typesafe.ai:443/another-path"
	different := "https://example.com/jev"
	if provider, err := mergeJevDraft(saved, SaveJevRequest{BaseURL: &same}); err != nil || provider.APIKey != saved.APIKey {
		t.Fatal("changing path within the same origin should retain key")
	}
	if _, err := mergeJevDraft(saved, SaveJevRequest{BaseURL: &different}); !errors.Is(err, ErrJevKeyOriginChange) {
		t.Fatalf("origin change returned %v", err)
	}
	explicit := "  new-key  "
	if provider, err := mergeJevDraft(saved, SaveJevRequest{BaseURL: &different, APIKey: &explicit}); err != nil || provider.APIKey != "new-key" {
		t.Fatal("a draft key should be used for the new origin")
	}
}

func TestJevEndpointValidation(t *testing.T) {
	for _, address := range []string{
		"file:///tmp/jev", "http://localhost/jev", "http://127.0.0.1/jev",
		"http://[::ffff:127.0.0.1]/jev", "http://10.0.0.1/jev",
		"http://service.internal/jev", "https://example.com:99999/jev",
	} {
		if _, err := parseJevEndpoint(address); !errors.Is(err, ErrJevEndpoint) {
			t.Errorf("accepted unsuitable address %q", address)
		}
	}
	if _, err := parseJevEndpoint(defaultJevURL); err != nil {
		t.Fatalf("rejected built-in Jev endpoint: %v", err)
	}
}

func TestJevSettingsPersistence(t *testing.T) {
	databaseURL := os.Getenv("YIBIAO_JEV_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set YIBIAO_JEV_TEST_DATABASE_URL to a disposable empty PostgreSQL database")
	}
	ctx := t.Context()
	if err := db.Migrate(ctx, config.DBConfig{URL: databaseURL}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tenantID string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ($1, 'Jev contract') RETURNING id`, "jev-contract-"+uuid.NewString()).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	cipher, err := secret.NewCipher("local-test-only")
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(pool, cipher, "", slog.Default())
	view, err := service.GetView(ctx, tenantID)
	if err != nil || view.Jev.BaseURL != defaultJevURL || view.Jev.ModelName != defaultJevModel || view.Jev.HasAPIKey {
		t.Fatalf("unexpected defaults: %v", err)
	}
	url := "  https://example.com/jev "
	key := " testing-only-secret "
	if err := service.SaveJev(ctx, tenantID, SaveJevRequest{BaseURL: &url, APIKey: &key}); err != nil {
		t.Fatal(err)
	}
	model := "  custom-model  "
	if err := service.SaveJev(ctx, tenantID, SaveJevRequest{ModelName: &model}); err != nil {
		t.Fatal(err)
	}
	view, err = service.GetView(ctx, tenantID)
	if err != nil || !view.Jev.HasAPIKey || view.Jev.MaskedKey != "test****cret" {
		t.Fatalf("unexpected saved key view: %v", err)
	}
	provider, err := service.JevProvider(ctx, tenantID)
	if err != nil || provider.ModelName != "custom-model" || provider.BaseURL != "https://example.com/jev" || provider.APIKey != "testing-only-secret" {
		t.Fatalf("failed to read authenticated provider: %v", err)
	}
	var encrypted []byte
	if err := pool.QueryRow(ctx, `SELECT jev_api_key FROM tenant_secrets WHERE tenant_id = $1`, tenantID).Scan(&encrypted); err != nil {
		t.Fatal(err)
	}
	serialized, err := json.Marshal(provider)
	if err != nil || len(encrypted) == 0 || bytes.Contains(encrypted, []byte(provider.APIKey)) || bytes.Contains(serialized, []byte(provider.APIKey)) {
		t.Fatal("stored and serialized configurations must not expose key")
	}
	if err := service.SaveJev(ctx, tenantID, SaveJevRequest{BaseURL: new(defaultJevURL)}); !errors.Is(err, ErrJevKeyOriginChange) {
		t.Fatalf("origin change returned %v", err)
	}
	if err := service.SaveJev(ctx, tenantID, SaveJevRequest{BaseURL: new(defaultJevURL), APIKey: new("")}); err != nil {
		t.Fatal(err)
	}
	view, err = service.GetView(ctx, tenantID)
	if err != nil || view.Jev.HasAPIKey || view.Jev.BaseURL != defaultJevURL {
		t.Fatalf("key was not cleared: %v", err)
	}
}
