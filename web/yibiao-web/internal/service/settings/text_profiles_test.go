package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/service/secret"
)

func TestTextProfilePersistence(t *testing.T) {
	databaseURL := os.Getenv("YIBIAO_TEXT_PROFILES_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set YIBIAO_TEXT_PROFILES_TEST_DATABASE_URL to a disposable PostgreSQL database")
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
	if err = pool.QueryRow(ctx, "INSERT INTO tenants (slug, name) VALUES ($1, 'Text profiles') RETURNING id",
		"text-profiles-"+uuid.NewString()).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	cipher, err := secret.NewCipher("fixture-only")
	if err != nil {
		t.Fatal(err)
	}
	const legacyKey = "legacy-fixture-key"
	const legacyBase = "https://legacy.example/v1"
	const secondKey = "second-fixture-key"
	const secondBase = "https://second.example/v1"
	legacyEncrypted, err := cipher.Encrypt(legacyKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO tenant_settings (tenant_id,text_provider,text_base_url,text_model) VALUES ($1,'custom',$2,'legacy')", tenantID, legacyBase); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO tenant_secrets (tenant_id,payload,text_api_key) VALUES ($1,'{}'::bytea,$2)", tenantID, legacyEncrypted); err != nil {
		t.Fatal(err)
	}

	service := NewService(pool, cipher, "", slog.Default())
	provider, cfg, err := service.Provider(ctx, tenantID)
	if err != nil || provider.APIKey != legacyKey || cfg.OutputTokenLimit != 0 {
		t.Fatalf("legacy profile was not loaded: %v", err)
	}
	err = service.SaveText(ctx, tenantID, SaveTextRequest{Provider: "deepseek", TextProfilePatch: TextProfilePatch{
		BaseURL: new(secondBase), APIKey: new(secondKey), Model: new("reasoning-model"),
		ReasoningEffort: new("high"), OutputTokenLimit: new(16192), ConcurrencyLimit: new(5),
		TemperatureEnabled: new(true), Temperature: new(0.0), RequestMode: new("normal"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	service = NewService(pool, cipher, "", slog.Default())
	provider, cfg, err = service.Provider(ctx, tenantID)
	if err != nil || provider.BaseURL != secondBase || provider.APIKey != secondKey || cfg.ProfileProvider != "deepseek" ||
		cfg.OutputTokenLimit != 16192 || cfg.ConcurrencyLimit != 5 || cfg.RequestMode != "normal" ||
		cfg.ReasoningEffort != "high" || cfg.Temperature == nil || *cfg.Temperature != 0 {
		t.Fatalf("profile values were not restored: %+v %v", cfg, err)
	}
	view, err := service.GetView(ctx, tenantID)
	if err != nil || !view.TextProfiles["custom"].HasAPIKey || !view.TextProfiles["deepseek"].HasAPIKey {
		t.Fatalf("profile view lost saved credentials: %v", err)
	}
	serialized, err := json.Marshal(view)
	if err != nil || bytes.Contains(serialized, []byte(legacyKey)) || bytes.Contains(serialized, []byte(secondKey)) {
		t.Fatal("profile view exposed a key")
	}
	var encrypted, settingsJSON []byte
	err = pool.QueryRow(ctx, "SELECT text_model_profile_keys, extra FROM tenant_settings JOIN tenant_secrets USING(tenant_id) WHERE tenant_id=$1", tenantID).Scan(&encrypted, &settingsJSON)
	if err != nil || len(encrypted) == 0 || bytes.Contains(encrypted, []byte(secondKey)) || bytes.Contains(settingsJSON, []byte(secondKey)) {
		t.Fatal("profile key was not stored encrypted")
	}
	if _, key, err := service.TextModelListCredentials(ctx, tenantID, "custom", legacyBase+"/", TextKeyPlaceholder); err != nil || key != legacyKey {
		t.Fatalf("model list resolved the wrong profile: %v", err)
	}
	if _, _, err := service.TextModelListCredentials(ctx, tenantID, "custom", secondBase, TextKeyPlaceholder); !errors.Is(err, ErrTextKeyOriginChanged) {
		t.Fatalf("model list accepted a different provider endpoint: %v", err)
	}

	if err := service.SaveText(ctx, tenantID, SaveTextRequest{Provider: "custom"}); err != nil {
		t.Fatal(err)
	}
	provider, _, err = service.Provider(ctx, tenantID)
	if err != nil || provider.APIKey != legacyKey || provider.BaseURL != legacyBase {
		t.Fatalf("provider switch lost legacy API key: %v", err)
	}
	const movedBase = "https://legacy.example/another-api"
	for _, key := range []*string{nil, new(TextKeyPlaceholder)} {
		err := service.SaveText(ctx, tenantID, SaveTextRequest{TextProfilePatch: TextProfilePatch{BaseURL: new(movedBase), APIKey: key}})
		if !errors.Is(err, ErrTextKeyOriginChanged) {
			t.Fatalf("reused key on a different endpoint: %v", err)
		}
	}
	err = service.SaveText(ctx, tenantID, SaveTextRequest{TextProfilePatch: TextProfilePatch{BaseURL: new(movedBase), APIKey: new("")}})
	if err != nil {
		t.Fatal(err)
	}
	view, err = service.GetView(ctx, tenantID)
	if err != nil || view.Text.HasAPIKey || !view.TextProfiles["deepseek"].HasAPIKey {
		t.Fatalf("clear affected the wrong profile: %v", err)
	}
	if err := service.SaveText(ctx, tenantID, SaveTextRequest{TextProfilePatch: TextProfilePatch{APIKey: new("replacement-fixture-key")}}); err != nil {
		t.Fatal(err)
	}
	provider, _, err = service.Provider(ctx, tenantID)
	if err != nil || provider.BaseURL != movedBase || provider.APIKey != "replacement-fixture-key" {
		t.Fatalf("replacement key was not saved: %v", err)
	}
}
