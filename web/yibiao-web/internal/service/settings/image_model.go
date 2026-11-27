package settings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patrick/yibiao-web/internal/service/secret"
	"github.com/patrick/yibiao-web/internal/store"
)

type ImageModel struct {
	Provider         string
	BaseURL          string
	Model            string
	APIKey           string `json:"-"`
	Size             string
	Ratio            string
	Watermark        bool
	RequestMode      string
	ConcurrencyLimit int
	Workflow         string
	Test             ImageModelTest
	Revision         uuid.UUID
}

type ImageModelTest struct {
	Status    string    `json:"status"`
	TestedAt  time.Time `json:"tested_at"`
	LastError string    `json:"last_error,omitempty"`
}

type imageProfile struct {
	BaseURL          string         `json:"base_url"`
	Model            string         `json:"model_name"`
	Size             string         `json:"size"`
	Ratio            string         `json:"ratio"`
	Watermark        bool           `json:"watermark"`
	RequestMode      string         `json:"request_mode"`
	ConcurrencyLimit int            `json:"concurrency_limit"`
	Workflow         string         `json:"workflow,omitempty"`
	Test             ImageModelTest `json:"test"`
	Revision         uuid.UUID      `json:"revision"`
	Verification     string         `json:"verification,omitempty"`
}

type ImageProfilePatch struct {
	BaseURL          *string
	Model            *string
	APIKey           *string
	Size             *string
	Ratio            *string
	Watermark        *bool
	RequestMode      *string
	ConcurrencyLimit *int
	Workflow         *string
}

type SaveImageModelRequest struct {
	Provider string
	BaseURL  string
	Model    string
	APIKey   *string
	Size     string
	ImageProfilePatch
	Profiles map[string]ImageProfilePatch
}

var ErrImageModelKeyChange = errors.New("更换生图服务地址时，请重新输入或清除该服务商的 API Key")
var ErrImageModelEndpoint = errors.New("请填写有效的生图服务地址后保存 API Key")

var compatibleImageSize = regexp.MustCompile(`^(?:[1-9][0-9]{1,4}x[1-9][0-9]{1,4}|[1-4]K|512|auto)$`)
var imageRatios = map[string]bool{"1:1": true, "3:4": true, "4:3": true, "16:9": true, "9:16": true, "2:3": true, "3:2": true, "21:9": true}

const readImageSettingsSQL = `
SELECT c.image_provider, c.image_base_url, c.image_model, c.extra->'image_model_options',
       c.extra->'image_model_profiles', s.image_api_key, s.image_model_profile_keys
FROM tenant_settings c LEFT JOIN tenant_secrets s USING (tenant_id)
WHERE c.tenant_id = $1
`

func NormalizeImageProvider(name string) string {
	switch name {
	case "official", "jinlong", "milorouter", "volcengine", "agnes", "google-ai-studio", "comfyui":
		return name
	default:
		return "custom"
	}
}

func (s *Service) defaultImageProfiles() map[string]imageProfile {
	profiles := map[string]imageProfile{
		"official":         {BaseURL: s.officialModelURL(), Model: "IMAGE_GENERATION", ConcurrencyLimit: 50},
		"jinlong":          {BaseURL: "https://img-api.jlaudeapi.com/v1", Model: "gpt-image-2"},
		"milorouter":       {BaseURL: "https://milorouter.com/v1", Model: "gpt-image-2"},
		"volcengine":       {BaseURL: "https://ark.cn-beijing.volces.com/api/v3", Watermark: true},
		"agnes":            {BaseURL: "https://apihub.agnes-ai.com/v1"},
		"google-ai-studio": {BaseURL: "https://generativelanguage.googleapis.com/v1beta", Model: "gemini-3.1-flash-image-preview", Size: "1K"},
		"custom":           {},
		"comfyui":          {BaseURL: "http://127.0.0.1:8188", Model: "z-image-turbo", ConcurrencyLimit: 1},
	}
	for provider, profile := range profiles {
		profile.Size = firstImageSetting(profile.Size, "1024x1024")
		profile.Ratio = "1:1"
		profile.RequestMode = "normal"
		if provider == "official" {
			profile.RequestMode = "stream"
		}
		if profile.ConcurrencyLimit == 0 {
			profile.ConcurrencyLimit = 2
		}
		profile.Test.Status = "untested"
		profiles[provider] = profile
	}
	return profiles
}

type imageSettings struct {
	active   string
	profiles map[string]imageProfile
	keys     map[string]modelProfileKey
}

func (s *Service) readImageSettings(ctx context.Context, db store.DBTX, tenant uuid.UUID) (imageSettings, error) {
	cfg := imageSettings{active: "custom", profiles: s.defaultImageProfiles(), keys: make(map[string]modelProfileKey)}
	var provider, baseURL, model string
	var legacyOptions, profiles, legacyKey, secrets []byte
	err := db.QueryRow(ctx, readImageSettingsSQL, tenant).Scan(&provider, &baseURL, &model, &legacyOptions, &profiles, &legacyKey, &secrets)
	if errors.Is(err, pgx.ErrNoRows) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	cfg.active = NormalizeImageProvider(provider)
	if len(profiles) > 0 {
		var saved map[string]imageProfile
		if err := json.Unmarshal(profiles, &saved); err != nil {
			return cfg, err
		}
		for name, profile := range saved {
			if _, exists := cfg.profiles[name]; exists {
				cfg.profiles[name] = profile
			}
		}
	} else if provider != "" || baseURL != "" || model != "" {
		legacy := cfg.profiles[cfg.active]
		_ = json.Unmarshal(legacyOptions, &legacy)
		legacy.BaseURL, legacy.Model = baseURL, model
		// The old image protocol never sent a watermark and always used normal requests.
		legacy.Watermark = false
		legacy.RequestMode = "normal"
		legacy.ConcurrencyLimit = 1
		cfg.profiles[cfg.active] = legacy
	}
	if len(secrets) > 0 {
		plain, err := s.cipher.Decrypt(secrets)
		if err != nil {
			return cfg, err
		}
		if err := json.Unmarshal([]byte(plain), &cfg.keys); err != nil {
			return cfg, errors.New("生图模型档案密钥无法读取")
		}
	} else if len(legacyKey) > 0 {
		plain, err := s.cipher.Decrypt(legacyKey)
		if err != nil {
			return cfg, err
		}
		cfg.keys[cfg.active] = modelProfileKey{BaseURL: baseURL, Key: plain}
		legacy := cfg.profiles[cfg.active]
		if legacy.Verification == legacyImageVerification(provider, legacy, legacyKey) {
			legacy.Verification = imageVerification(cfg.active, legacy)
		}
		cfg.profiles[cfg.active] = legacy
	}
	return cfg, nil
}

func (cfg imageSettings) model(provider string) ImageModel {
	p := cfg.profiles[provider]
	key := usableModelKey(cfg.keys[provider], p.BaseURL)
	test := p.Test
	if test.Status == "" || (provider != "comfyui" && provider != "official" && key == "") || p.Verification != imageVerification(provider, p) {
		test = ImageModelTest{Status: "untested"}
	}
	return ImageModel{
		Provider: provider, BaseURL: p.BaseURL, Model: p.Model, APIKey: key,
		Size: p.Size, Ratio: p.Ratio, Watermark: p.Watermark, RequestMode: p.RequestMode,
		ConcurrencyLimit: p.ConcurrencyLimit, Workflow: p.Workflow, Test: test, Revision: p.Revision,
	}
}

func (s *Service) ImageModel(ctx context.Context, tenantID string) (ImageModel, error) {
	model, _, err := s.ImageModels(ctx, tenantID)
	return model, err
}

func (s *Service) ImageModelForGeneration(ctx context.Context, tenantID string) (ImageModel, error) {
	model, err := s.ImageModel(ctx, tenantID)
	if err != nil {
		return ImageModel{}, err
	}
	return s.OfficialImageRequestModel(ctx, tenantID, model)
}

func (s *Service) ImageModels(ctx context.Context, tenantID string) (ImageModel, map[string]ImageModel, error) {
	id, err := uuid.Parse(tenantID)
	if err != nil {
		return ImageModel{}, nil, err
	}
	cfg, err := s.readImageSettings(ctx, s.pool, id)
	if err != nil && !errors.Is(err, secret.ErrDecryptFailed) {
		return ImageModel{}, nil, err
	}
	models := make(map[string]ImageModel, len(cfg.profiles))
	for provider := range cfg.profiles {
		models[provider] = cfg.model(provider)
	}
	official, err := s.effectiveOfficialImage(ctx, tenantID, models["official"])
	if err != nil {
		return ImageModel{}, nil, err
	}
	models["official"] = official
	return models[cfg.active], models, nil
}

func (s *Service) effectiveOfficialImage(ctx context.Context, tenantID string, model ImageModel) (ImageModel, error) {
	if s.official == nil {
		model.APIKey = ""
		model.Test = ImageModelTest{Status: "unavailable", LastError: ErrLegacyOfficialProvider.Error()}
		return model, nil
	}
	model.BaseURL, model.Model, model.RequestMode = s.officialModelURL(), "IMAGE_GENERATION", "stream"
	key, err := s.officialTextKey(ctx, tenantID, true)
	if err != nil && !errors.Is(err, ErrOfficialLoginRequired) {
		return ImageModel{}, err
	}
	if key == "" || s.officialProxyBaseURL == "" {
		model.APIKey, model.Test = "", ImageModelTest{Status: "untested"}
		return model, nil
	}
	model.APIKey = key
	return model, nil
}

func (s *Service) OfficialImageRequestModel(ctx context.Context, tenantID string, model ImageModel) (ImageModel, error) {
	if model.Provider != "official" {
		return model, nil
	}
	if s.official == nil {
		return ImageModel{}, ErrLegacyOfficialProvider
	}
	model, err := s.effectiveOfficialImage(ctx, tenantID, model)
	if err != nil {
		return ImageModel{}, err
	}
	if model.APIKey == "" {
		return ImageModel{}, ErrOfficialLoginRequired
	}
	model.BaseURL = s.officialProxyBaseURL
	return model, nil
}

func (s *Service) ImageModelListCredentials(ctx context.Context, tenantID, provider, address, key string) (string, string, error) {
	active, profiles, err := s.ImageModels(ctx, tenantID)
	if err != nil {
		return "", "", err
	}
	selected := active
	if provider != "" {
		selected = profiles[NormalizeImageProvider(provider)]
	}
	if selected.Provider == "official" {
		if s.official == nil {
			return "", "", ErrLegacyOfficialProvider
		}
		return "", "", errors.New("官方生图使用固定模型 IMAGE_GENERATION")
	}
	address = firstImageSetting(address, selected.BaseURL)
	if modelEndpointScope(address) == "" {
		return "", "", ErrImageModelEndpoint
	}
	if key != "" && key != TextKeyPlaceholder {
		return address, key, nil
	}
	if selected.APIKey == "" {
		return "", "", errors.New("未配置该生图服务商的 API Key")
	}
	if !SameImageEndpoint(selected.BaseURL, address) {
		return "", "", ErrImageModelKeyChange
	}
	return address, selected.APIKey, nil
}

func (cfg *imageSettings) apply(provider string, patch ImageProfilePatch) error {
	old := cfg.profiles[provider]
	next := old
	for _, field := range []struct {
		value *string
		dest  *string
	}{
		{patch.BaseURL, &next.BaseURL}, {patch.Model, &next.Model}, {patch.Size, &next.Size},
		{patch.Ratio, &next.Ratio}, {patch.RequestMode, &next.RequestMode}, {patch.Workflow, &next.Workflow},
	} {
		if field.value != nil {
			*field.dest = strings.TrimSpace(*field.value)
		}
	}
	if patch.Watermark != nil {
		next.Watermark = *patch.Watermark
	}
	if patch.ConcurrencyLimit != nil && *patch.ConcurrencyLimit > 0 {
		next.ConcurrencyLimit = *patch.ConcurrencyLimit
	}
	if provider == "official" {
		next.RequestMode = "stream"
	} else if provider == "agnes" || provider == "milorouter" || provider == "comfyui" || next.RequestMode != "stream" {
		next.RequestMode = "normal"
	}
	if !imageRatios[next.Ratio] {
		next.Ratio = "1:1"
	}
	next.Size = firstImageSetting(next.Size, old.Size)
	key := cfg.keys[provider]
	previous := key
	if patch.APIKey != nil && strings.TrimSpace(*patch.APIKey) != TextKeyPlaceholder {
		if value := strings.TrimSpace(*patch.APIKey); value == "" {
			key = modelProfileKey{}
		} else {
			if modelEndpointScope(next.BaseURL) == "" {
				return ErrImageModelEndpoint
			}
			key = modelProfileKey{BaseURL: next.BaseURL, Key: value}
		}
	}
	if key.Key != "" && usableModelKey(key, next.BaseURL) == "" {
		return ErrImageModelKeyChange
	}
	if key.Key == previous.Key && usableModelKey(previous, next.BaseURL) != "" {
		key = previous
	}
	// A new endpoint is allowed only with an explicitly re-entered or cleared key.
	if next != old || key != previous {
		next.Test = ImageModelTest{Status: "untested"}
		next.Revision = uuid.New()
		next.Verification = ""
	}
	if key.Key == "" {
		delete(cfg.keys, provider)
	} else {
		cfg.keys[provider] = key
	}
	cfg.profiles[provider] = next
	return nil
}

func (s *Service) SaveImageModel(ctx context.Context, tenantID string, req SaveImageModelRequest) error {
	id, err := uuid.Parse(tenantID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := s.q.WithTx(tx)
		if _, err := queries.EnsureTenantSettings(ctx, id); err != nil {
			return err
		}
		cfg, err := s.readImageSettings(ctx, tx, id)
		if err != nil {
			return err
		}
		if req.Provider != "" {
			cfg.active = NormalizeImageProvider(req.Provider)
		}
		if err := s.CheckModelProvider(cfg.active); err != nil {
			return err
		}
		for provider, patch := range req.Profiles {
			if _, known := cfg.profiles[provider]; !known || provider == cfg.active || (provider == "official" && s.official == nil) {
				continue
			}
			if provider == "official" {
				patch = s.fixedOfficialImagePatch(patch)
			}
			if err := cfg.apply(provider, patch); err != nil {
				return fmt.Errorf("%s：%w", provider, err)
			}
		}
		patch := req.Profiles[cfg.active]
		overrides := req.ImageProfilePatch
		if overrides.BaseURL == nil && req.BaseURL != "" {
			overrides.BaseURL = &req.BaseURL
		}
		if overrides.Model == nil && req.Model != "" {
			overrides.Model = &req.Model
		}
		if overrides.Size == nil && req.Size != "" {
			overrides.Size = &req.Size
		}
		if overrides.APIKey == nil {
			overrides.APIKey = req.APIKey
		}
		patch = mergeImagePatch(patch, overrides)
		if cfg.active == "official" {
			patch = s.fixedOfficialImagePatch(patch)
		}
		if err := cfg.apply(cfg.active, patch); err != nil {
			return err
		}
		return s.writeImageSettings(ctx, tx, id, cfg)
	})
}

func (s *Service) fixedOfficialImagePatch(patch ImageProfilePatch) ImageProfilePatch {
	baseURL, model, key := s.officialModelURL(), "IMAGE_GENERATION", ""
	patch.BaseURL, patch.Model, patch.APIKey = &baseURL, &model, &key
	return patch
}

func mergeImagePatch(base, override ImageProfilePatch) ImageProfilePatch {
	for _, field := range []struct {
		src *string
		dst **string
	}{
		{override.BaseURL, &base.BaseURL}, {override.Model, &base.Model}, {override.APIKey, &base.APIKey},
		{override.Size, &base.Size}, {override.Ratio, &base.Ratio}, {override.RequestMode, &base.RequestMode},
		{override.Workflow, &base.Workflow},
	} {
		if field.src != nil {
			*field.dst = field.src
		}
	}
	if override.Watermark != nil {
		base.Watermark = override.Watermark
	}
	if override.ConcurrencyLimit != nil {
		base.ConcurrencyLimit = override.ConcurrencyLimit
	}
	return base
}

func (s *Service) writeImageSettings(ctx context.Context, tx pgx.Tx, id uuid.UUID, cfg imageSettings) error {
	active := cfg.profiles[cfg.active]
	if err := s.q.WithTx(tx).UpdateImageProvider(ctx, store.UpdateImageProviderParams{
		TenantID: id, ImageProvider: cfg.active, ImageBaseUrl: active.BaseURL, ImageModel: active.Model,
	}); err != nil {
		return err
	}
	profiles, err := json.Marshal(cfg.profiles)
	if err != nil {
		return err
	}
	secretProfiles, err := json.Marshal(cfg.keys)
	if err != nil {
		return err
	}
	encryptedProfiles, err := s.cipher.Encrypt(string(secretProfiles))
	if err != nil {
		return err
	}
	activeKey, err := s.cipher.Encrypt(usableModelKey(cfg.keys[cfg.active], active.BaseURL))
	if err != nil {
		return err
	}
	active.Test = cfg.model(cfg.active).Test
	active.Verification = legacyImageVerification(cfg.active, active, activeKey)
	legacy, err := json.Marshal(active)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
UPDATE tenant_settings SET extra = extra || jsonb_build_object('image_model_profiles', $2::jsonb, 'image_model_options', $3::jsonb)
WHERE tenant_id=$1`, id, profiles, legacy); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
INSERT INTO tenant_secrets (tenant_id, payload, image_api_key, image_model_profile_keys)
VALUES ($1, '{}'::bytea, $2, $3)
ON CONFLICT (tenant_id) DO UPDATE SET image_api_key=excluded.image_api_key,
image_model_profile_keys=excluded.image_model_profile_keys, updated_at=now()`, id, activeKey, encryptedProfiles)
	return err
}

// RecordImageModelTest updates the tested profile only if its saved options still match.
func (s *Service) RecordImageModelTest(ctx context.Context, tenantID string, tested ImageModel, result ImageModelTest) (bool, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return false, err
	}
	var recorded bool
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.q.WithTx(tx).EnsureTenantSettings(ctx, tid); err != nil {
			return err
		}
		cfg, err := s.readImageSettings(ctx, tx, tid)
		if err != nil {
			return err
		}
		provider := NormalizeImageProvider(tested.Provider)
		current := cfg.model(provider)
		if provider == "official" {
			current, err = s.effectiveOfficialImage(ctx, tenantID, current)
			if err != nil {
				return err
			}
		}
		current.Test, tested.Test = ImageModelTest{}, ImageModelTest{}
		p := cfg.profiles[provider]
		if current != tested || result.TestedAt.Before(p.Test.TestedAt) {
			return nil
		}
		p.Test = result
		if tested.APIKey != "" {
			p.Test.LastError = strings.ReplaceAll(p.Test.LastError, tested.APIKey, "（已隐藏）")
		}
		p.Verification = imageVerification(provider, p)
		cfg.profiles[provider] = p
		if err := s.writeImageSettings(ctx, tx, tid, cfg); err != nil {
			return err
		}
		recorded = true
		return nil
	})
	return recorded, err
}

func legacyImageVerification(provider string, profile imageProfile, encrypted []byte) string {
	fingerprint, _ := json.Marshal([]string{provider, profile.BaseURL, profile.Model, profile.Size, string(encrypted)})
	hash := sha256.Sum256(fingerprint)
	return hex.EncodeToString(hash[:])
}

func imageVerification(provider string, profile imageProfile) string {
	profile.Test = ImageModelTest{}
	profile.Verification = ""
	model, _ := json.Marshal(profile)
	hash := sha256.Sum256([]byte(provider + "\n" + string(model)))
	return hex.EncodeToString(hash[:])
}

func firstImageSetting(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}

func SameImageEndpoint(left, right string) bool {
	scope := modelEndpointScope(left)
	return scope != "" && scope == modelEndpointScope(right)
}

func (p ImageModel) Validate() error {
	switch p.Provider {
	case "", "official", "custom", "jinlong", "milorouter", "volcengine", "agnes", "google-ai-studio", "comfyui":
	default:
		return errors.New("该生图服务商尚未接入 Web")
	}
	if p.BaseURL == "" {
		return errors.New("未配置生图服务地址")
	}
	if modelEndpointScope(p.BaseURL) == "" {
		return errors.New("生图服务地址必须是有效的 HTTP 或 HTTPS Base URL")
	}
	if p.Provider == "comfyui" {
		return nil
	}
	if p.APIKey == "" {
		return errors.New("未配置生图 API Key")
	}
	if p.Model == "" {
		return errors.New("未配置生图模型名称")
	}
	if p.Size != "" && !compatibleImageSize.MatchString(p.Size) {
		return errors.New("当前生图接口不支持该图片尺寸")
	}
	return nil
}
