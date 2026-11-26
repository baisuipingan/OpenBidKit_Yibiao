package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/service/secret"
)

func TestImageModelProfilePersistence(t *testing.T) {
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
	if err := pool.QueryRow(ctx, "INSERT INTO tenants(slug,name) VALUES($1,'Image profiles') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	cipher, err := secret.NewCipher("local-image-profiles-test-only")
	if err != nil {
		t.Fatal(err)
	}
	const legacyBase = "https://milorouter.example/v1"
	const legacyKey = "legacy-milorouter-placeholder-fixture"
	encrypted, err := cipher.Encrypt(legacyKey)
	if err != nil {
		t.Fatal(err)
	}
	legacy := imageProfile{BaseURL: legacyBase, Model: "image", Size: "1024x1024", Revision: uuid.New(),
		Test: ImageModelTest{Status: "available", TestedAt: time.Now().UTC()}}
	legacy.Verification = legacyImageVerification("milorouter", legacy, encrypted)
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO tenant_settings(tenant_id,image_provider,image_base_url,image_model,extra) VALUES($1,'milorouter',$2,'image',jsonb_build_object('image_model_options',$3::jsonb))", tenant, legacyBase, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO tenant_secrets(tenant_id,payload,image_api_key) VALUES($1,'{}'::bytea,$2)", tenant, encrypted); err != nil {
		t.Fatal(err)
	}
	service := NewService(pool, cipher, "", slog.Default())
	model, err := service.ImageModel(ctx, tenant)
	if err != nil || model.Provider != "milorouter" || model.APIKey != legacyKey || model.Test.Status != "available" {
		t.Fatalf("legacy image model failed to load: %s, %s, %v", model.Provider, model.Test.Status, err)
	}

	const agnesKey = "agnes-placeholder-fixture"
	const agnesBase = "https://agnes.example/v1"
	err = service.SaveImageModel(ctx, tenant, SaveImageModelRequest{Provider: "agnes", Profiles: map[string]ImageProfilePatch{
		"agnes": {
			BaseURL: new(agnesBase), APIKey: new(agnesKey), Model: new("agnes-image-2.1-flash"),
			Size: new("2K"), Ratio: new("16:9"), RequestMode: new("stream"), ConcurrencyLimit: new(3),
		},
		"volcengine": {Watermark: new(false), RequestMode: new("stream")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	service = NewService(pool, cipher, "", slog.Default())
	model, profiles, err := service.ImageModels(ctx, tenant)
	if err != nil || model.Provider != "agnes" || model.Size != "2K" || model.Ratio != "16:9" ||
		model.RequestMode != "normal" || model.ConcurrencyLimit != 3 || model.APIKey != agnesKey ||
		profiles["milorouter"].Test.Status != "available" || profiles["volcengine"].Watermark || profiles["volcengine"].RequestMode != "stream" {
		t.Fatalf("image profile options were not restored: %s, %v", model.Provider, err)
	}
	var storedSettings, storedKeys []byte
	err = pool.QueryRow(ctx, "SELECT extra, image_model_profile_keys FROM tenant_settings JOIN tenant_secrets USING(tenant_id) WHERE tenant_id=$1", tenant).
		Scan(&storedSettings, &storedKeys)
	public, jsonErr := json.Marshal(profiles)
	if err != nil || jsonErr != nil || len(storedKeys) == 0 {
		t.Fatalf("cannot inspect stored profiles: %v, %v", err, jsonErr)
	}
	for _, plain := range []string{legacyKey, agnesKey} {
		if bytes.Contains(storedSettings, []byte(plain)) || bytes.Contains(storedKeys, []byte(plain)) || bytes.Contains(public, []byte(plain)) {
			t.Fatal("image key was exposed")
		}
	}
	if _, key, err := service.ImageModelListCredentials(ctx, tenant, "milorouter", legacyBase+"/", TextKeyPlaceholder); err != nil || key != legacyKey {
		t.Fatalf("inactive profile key was not resolved: %v", err)
	}
	if _, _, err := service.ImageModelListCredentials(ctx, tenant, "milorouter", legacyBase+"/different", TextKeyPlaceholder); !errors.Is(err, ErrImageModelKeyChange) {
		t.Fatalf("different API path was accepted: %v", err)
	}
	result := ImageModelTest{Status: "available", TestedAt: time.Now().UTC()}
	if ok, err := service.RecordImageModelTest(ctx, tenant, model, result); err != nil || !ok {
		t.Fatalf("image test was not recorded: %v", err)
	}
	if err := service.SaveImageModel(ctx, tenant, SaveImageModelRequest{Provider: "milorouter"}); err != nil {
		t.Fatal(err)
	}
	active, profiles, err := service.ImageModels(ctx, tenant)
	if err != nil || active.Provider != "milorouter" || active.APIKey != legacyKey ||
		profiles["agnes"].Test.Status != "available" {
		t.Fatalf("switch discarded a profile or test: %v", err)
	}
	change := SaveImageModelRequest{Provider: "agnes", ImageProfilePatch: ImageProfilePatch{
		BaseURL: new(agnesBase + "/changed"), APIKey: new(TextKeyPlaceholder),
	}}
	if err := service.SaveImageModel(ctx, tenant, change); !errors.Is(err, ErrImageModelKeyChange) {
		t.Fatalf("moving a saved key got %v", err)
	}
	change.ImageProfilePatch.APIKey = new("")
	if err := service.SaveImageModel(ctx, tenant, change); err != nil {
		t.Fatal(err)
	}
	if ok, err := service.RecordImageModelTest(ctx, tenant, model, result); err != nil || ok {
		t.Fatalf("stale image test was accepted: %v", err)
	}
	active, profiles, err = service.ImageModels(ctx, tenant)
	if err != nil || active.APIKey != "" || active.Test.Status != "untested" || profiles["milorouter"].APIKey != legacyKey {
		t.Fatalf("clearing active key affected another profile: %v", err)
	}
}
