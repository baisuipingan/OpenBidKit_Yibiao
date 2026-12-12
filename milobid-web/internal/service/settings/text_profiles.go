package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/secret"
	"milobid-web/internal/store"
)

var textProviders = []string{"official", "jinlong", "milorouter", "volcengine", "deepseek", "agnes", "custom"}

const TextKeyPlaceholder = "__CONFIGURED__"

var ErrTextKeyEndpoint = errors.New("请填写有效的文本模型服务地址后保存 API Key")

var ErrTextKeyOriginChanged = errors.New("更换文本模型服务地址时，请重新输入或清除该服务商的 API Key")

type TextProfile struct {
	BaseURL               string  `json:"base_url"`
	Model                 string  `json:"model_name"`
	MultimodalEnabled     bool    `json:"multimodal_enabled"`
	ReasoningEffort       string  `json:"reasoning_effort"`
	ContextLengthLimit    int     `json:"context_length_limit"`
	OutputTokenLimit      int     `json:"output_token_limit"`
	OutputLimitConfigured bool    `json:"output_limit_configured,omitempty"`
	ConcurrencyLimit      int     `json:"concurrency_limit"`
	TemperatureEnabled    bool    `json:"temperature_enabled"`
	Temperature           float64 `json:"temperature"`
	RequestMode           string  `json:"request_mode"`
}

type TextProfilePatch struct {
	APIKey             *string  `json:"api_key"`
	BaseURL            *string  `json:"base_url"`
	Model              *string  `json:"model_name"`
	MultimodalEnabled  *bool    `json:"multimodal_enabled"`
	ReasoningEffort    *string  `json:"reasoning_effort"`
	ContextLengthLimit *int     `json:"context_length_limit"`
	OutputTokenLimit   *int     `json:"output_token_limit"`
	ConcurrencyLimit   *int     `json:"concurrency_limit"`
	TemperatureEnabled *bool    `json:"temperature_enabled"`
	Temperature        *float64 `json:"temperature"`
	RequestMode        *string  `json:"request_mode"`
}

func NormalizeTextProvider(provider string) string {
	for _, valid := range textProviders {
		if provider == valid {
			return valid
		}
	}
	return "custom"
}

func defaultTextProfiles(officialBase string) map[string]TextProfile {
	profiles := make(map[string]TextProfile, len(textProviders))
	for _, provider := range textProviders {
		p := TextProfile{ContextLengthLimit: 400000, OutputTokenLimit: 128000, OutputLimitConfigured: true, ConcurrencyLimit: 10, Temperature: .7, RequestMode: "stream"}
		switch provider {
		case "official":
			p.BaseURL, p.Model, p.MultimodalEnabled = officialBase, "TEXT_GENERATION", true
			p.ContextLengthLimit, p.ConcurrencyLimit = 258000, 50
		case "jinlong":
			p.BaseURL, p.Model = "https://jlaudeapi.com/v1", "gpt-3.5-turbo"
		case "milorouter":
			p.BaseURL, p.Model, p.MultimodalEnabled = "https://milorouter.com/v1", "deepseek-v4.1-flash", true
			p.ContextLengthLimit, p.OutputTokenLimit, p.ReasoningEffort = 1048576, 393216, "high"
		case "volcengine":
			p.BaseURL = "https://ark.cn-beijing.volces.com/api/v3"
		case "deepseek":
			p.BaseURL = "https://api.deepseek.com"
		case "agnes":
			p.BaseURL = "https://apihub.agnes-ai.com/v1"
		}
		profiles[provider] = p
	}
	return profiles
}

func (s *Service) readTextProfiles(row store.TenantSetting) (map[string]TextProfile, error) {
	var extra struct {
		Profiles map[string]TextProfile `json:"text_model_profiles"`
	}
	if len(row.Extra) > 0 {
		if err := json.Unmarshal(row.Extra, &extra); err != nil {
			return nil, fmt.Errorf("读取文本模型档案失败：%w", err)
		}
	}
	profiles := defaultTextProfiles(s.officialModelURL())
	for provider, p := range extra.Profiles {
		if _, known := profiles[provider]; known {
			profiles[provider] = p
		}
	}
	active := NormalizeTextProvider(row.TextProvider)
	if _, saved := extra.Profiles[active]; !saved {
		p := profiles[active]
		p.BaseURL, p.Model = row.TextBaseUrl, row.TextModel
		p.MultimodalEnabled = textMultimodalEnabled(row.Extra)
		p.RequestMode = normalizeTextMode(row.TextRequestMode)
		if row.ContextLengthLimit > 0 {
			p.ContextLengthLimit = int(row.ContextLengthLimit)
		}
		p.ReasoningEffort = ""
		p.Temperature, p.OutputTokenLimit, p.ConcurrencyLimit = 1, 32768, 3
		p.OutputLimitConfigured = false
		profiles[active] = p
	}
	return profiles, nil
}

type modelProfileKey struct {
	BaseURL string `json:"base_url"`
	Key     string `json:"api_key"`
}

// loadTextSettings reads profiles and keys under the same tenant row lock as saves.
func (s *Service) loadTextSettings(ctx context.Context, tid uuid.UUID) (row store.TenantSetting, profiles map[string]TextProfile, keys map[string]modelProfileKey, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		row, err = s.q.WithTx(tx).EnsureTenantSettings(ctx, tid)
		if err != nil {
			return fmt.Errorf("读取配置失败: %w", err)
		}
		profiles, err = s.readTextProfiles(row)
		if err != nil {
			return err
		}
		keys, err = s.textProfileKeys(ctx, tx, row, profiles)
		return err
	})
	return row, profiles, keys, err
}

func (s *Service) textProfileKeys(ctx context.Context, db store.DBTX, row store.TenantSetting, profiles map[string]TextProfile) (map[string]modelProfileKey, error) {
	keys := make(map[string]modelProfileKey)
	var activeKey, profilesKey []byte
	err := db.QueryRow(ctx, `SELECT text_api_key, text_model_profile_keys FROM tenant_secrets WHERE tenant_id=$1`, row.TenantID).Scan(&activeKey, &profilesKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return keys, nil
	}
	if err != nil {
		return nil, err
	}
	if len(profilesKey) > 0 {
		plain, err := s.cipher.Decrypt(profilesKey)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(plain), &keys); err != nil {
			return nil, errors.New("文本模型档案密钥无法读取")
		}
		return keys, nil
	}
	key, err := s.cipher.Decrypt(activeKey)
	if err != nil {
		return nil, err
	}
	if key != "" {
		provider := NormalizeTextProvider(row.TextProvider)
		keys[provider] = modelProfileKey{BaseURL: s.effectiveTextBase(profiles[provider].BaseURL), Key: key}
	}
	return keys, nil
}

// TextModelListCredentials resolves draft addresses against the selected provider.
func (s *Service) TextModelListCredentials(ctx context.Context, tenantID, provider, address, key string) (string, string, error) {
	return s.ResolveTextDraftCredentials(ctx, tenantID, "", provider, address, key)
}

// ResolveTextDraftCredentials resolves draft Base URL & API Key for either a specific model preset or a legacy provider.
// When key is empty or TextKeyPlaceholder, it only releases a stored secret if the target endpoint matches the saved origin & path.
func (s *Service) ResolveTextDraftCredentials(ctx context.Context, tenantID, presetID, provider, address, key string) (string, string, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return "", "", fmt.Errorf("租户标识非法")
	}
	row, profiles, keys, err := s.loadTextSettings(ctx, tid)
	if err != nil {
		return "", "", err
	}
	if provider == "" {
		provider = row.TextProvider
	}
	provider = NormalizeTextProvider(provider)
	if provider == "official" {
		if s.official == nil {
			return "", "", ErrLegacyOfficialProvider
		}
		return "", "", errors.New("官方文本模型请在设置中选择性价比或高质量模式")
	}
	address = strings.TrimSpace(address)
	if provider == "milorouter" && address == "" {
		address = MiloRouterBaseURL
	}
	if address == "" {
		address = s.effectiveTextBase(profiles[provider].BaseURL)
	}
	if modelEndpointScope(address) == "" {
		return "", "", ErrTextKeyEndpoint
	}
	key = strings.TrimSpace(key)
	if key != "" && key != TextKeyPlaceholder {
		return address, key, nil
	}

	cleanPresetID := NormalizeModelPresetID(presetID)
	if cleanPresetID != "" {
		slot := presetSecretKeyPrefix + cleanPresetID
		if saved, ok := keys[slot]; ok {
			if usable := usableModelKey(saved, address); usable != "" {
				return address, usable, nil
			}
			if saved.Key != "" {
				return "", "", ErrTextKeyOriginChanged
			}
		}
		// 尚未独立落盘密钥的预设（如刚从旧配置迁移）：仅允许按同源校验回退到已有服务商密钥
		if usable := usableModelKey(keys[provider], address); usable != "" {
			return address, usable, nil
		}
		if usable := usableModelKey(keys[NormalizeTextProvider(row.TextProvider)], address); usable != "" {
			return address, usable, nil
		}
		if keys[provider].Key != "" {
			return "", "", ErrTextKeyOriginChanged
		}
		return "", "", errors.New("未配置该模型预设的 API Key，请先填写")
	}

	saved := keys[provider]
	if resolved := usableModelKey(saved, address); resolved != "" {
		return address, resolved, nil
	}
	if saved.Key != "" {
		return "", "", ErrTextKeyOriginChanged
	}
	return "", "", errors.New("未配置该文本模型服务商的 API Key，请先在设置中填写")
}

func (s *Service) effectiveTextBase(url string) string {
	if url == "" {
		return s.defaultBaseURL
	}
	return url
}

// modelEndpointScope keeps saved keys on the same host, port and API path.
func modelEndpointScope(raw string) string {
	value, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || value.Hostname() == "" || value.User != nil || value.Fragment != "" || value.RawQuery != "" || value.ForceQuery ||
		(value.Scheme != "https" && value.Scheme != "http") {
		return ""
	}
	port := value.Port()
	if (value.Scheme == "https" && port == "443") || (value.Scheme == "http" && port == "80") {
		port = ""
	}
	host := strings.TrimSuffix(strings.ToLower(value.Hostname()), ".")
	return value.Scheme + "|" + host + "|" + port + "|" + strings.TrimRight(value.EscapedPath(), "/")
}

func usableModelKey(saved modelProfileKey, endpoint string) string {
	scope := modelEndpointScope(endpoint)
	if scope == "" || scope != modelEndpointScope(saved.BaseURL) {
		return ""
	}
	return saved.Key
}

func normalizeTextMode(mode string) string {
	if mode == "normal" {
		return mode
	}
	return "stream"
}

func applyTextProfile(p TextProfile, patch TextProfilePatch) TextProfile {
	if patch.BaseURL != nil {
		p.BaseURL = strings.TrimSpace(*patch.BaseURL)
	}
	if patch.Model != nil {
		p.Model = strings.TrimSpace(*patch.Model)
	}
	if patch.MultimodalEnabled != nil {
		p.MultimodalEnabled = *patch.MultimodalEnabled
	}
	if patch.ReasoningEffort != nil {
		p.ReasoningEffort = strings.TrimSpace(*patch.ReasoningEffort)
	}
	if patch.ContextLengthLimit != nil && *patch.ContextLengthLimit > 0 && *patch.ContextLengthLimit <= math.MaxInt32 {
		p.ContextLengthLimit = *patch.ContextLengthLimit
	}
	if patch.OutputTokenLimit != nil && *patch.OutputTokenLimit > 0 {
		p.OutputTokenLimit = *patch.OutputTokenLimit
		p.OutputLimitConfigured = true
	}
	if patch.ConcurrencyLimit != nil && *patch.ConcurrencyLimit > 0 {
		p.ConcurrencyLimit = *patch.ConcurrencyLimit
	}
	if patch.TemperatureEnabled != nil {
		p.TemperatureEnabled = *patch.TemperatureEnabled
	}
	if patch.Temperature != nil && *patch.Temperature >= 0 && *patch.Temperature <= 2 {
		p.Temperature = *patch.Temperature
	}
	if patch.RequestMode != nil {
		p.RequestMode = normalizeTextMode(*patch.RequestMode)
	}
	return p
}

func (s *Service) applyTextKey(keys map[string]modelProfileKey, provider string, profile TextProfile, requested *string) error {
	endpoint := s.effectiveTextBase(profile.BaseURL)
	saved := keys[provider]
	if requested != nil {
		key := strings.TrimSpace(*requested)
		switch key {
		case "":
			delete(keys, provider)
			return nil
		case TextKeyPlaceholder:
			// A mask carries no authority to move a secret to a new address.
		default:
			if modelEndpointScope(endpoint) == "" {
				return ErrTextKeyEndpoint
			}
			keys[provider] = modelProfileKey{BaseURL: endpoint, Key: key}
			return nil
		}
	}
	if saved.Key != "" && usableModelKey(saved, endpoint) == "" {
		return ErrTextKeyOriginChanged
	}
	return nil
}

func activeTextView(provider string, profile TextProfile, key string) TextView {
	return TextView{
		Provider: provider, BaseURL: profile.BaseURL, Model: profile.Model,
		MultimodalEnabled: profile.MultimodalEnabled, RequestMode: profile.RequestMode,
		ContextLengthLimit: profile.ContextLengthLimit, OutputTokenLimit: profile.OutputTokenLimit,
		ConcurrencyLimit: profile.ConcurrencyLimit, ReasoningEffort: profile.ReasoningEffort,
		Temperature: profile.Temperature, TemperatureEnabled: profile.TemperatureEnabled,
		HasAPIKey: key != "", MaskedKey: secret.MaskKey(key),
	}
}

func (p TextProfile) runtime(provider string) agent.ModelConfig {
	var temperature *float64
	if p.TemperatureEnabled {
		temperature = &p.Temperature
	}
	var outputLimit int
	if p.OutputLimitConfigured {
		outputLimit = p.OutputTokenLimit
	}
	return agent.ModelConfig{
		ProfileConfigured: true,
		ProfileProvider:   provider, ContextLengthLimit: p.ContextLengthLimit,
		MultimodalEnabled: p.MultimodalEnabled, RequestMode: p.RequestMode,
		OutputTokenLimit: outputLimit, ConcurrencyLimit: p.ConcurrencyLimit,
		ReasoningEffort: p.ReasoningEffort, Temperature: temperature,
	}
}

func (s *Service) saveTextProfiles(ctx context.Context, tid uuid.UUID, req SaveTextRequest) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		row, err := q.EnsureTenantSettings(ctx, tid)
		if err != nil {
			return err
		}
		profiles, err := s.readTextProfiles(row)
		if err != nil {
			return err
		}
		keys, err := s.textProfileKeys(ctx, tx, row, profiles)
		if err != nil {
			return err
		}
		provider := NormalizeTextProvider(row.TextProvider)
		if req.Provider != "" {
			provider = NormalizeTextProvider(req.Provider)
		}
		if err := s.CheckModelProvider(provider); err != nil {
			return err
		}
		for name, patch := range req.Profiles {
			if name == provider || (name == "official" && s.official == nil) {
				continue
			}
			profile, known := profiles[name]
			if !known {
				continue
			}
			profile = applyTextProfile(profile, patch)
			if name == "official" {
				profiles[name] = s.officialTextProfile(profile)
				continue
			}
			if err := s.applyTextKey(keys, name, profile, patch.APIKey); err != nil {
				return fmt.Errorf("%s：%w", name, err)
			}
			profiles[name] = profile
		}
		flat := req.TextProfilePatch
		if flat.BaseURL == nil && req.BaseURL != "" {
			flat.BaseURL = &req.BaseURL
		}
		if flat.Model == nil && req.Model != "" {
			flat.Model = &req.Model
		}
		if flat.ContextLengthLimit == nil && req.ContextLengthLimit > 0 {
			flat.ContextLengthLimit = &req.ContextLengthLimit
		}
		if flat.RequestMode == nil && req.RequestMode != "" {
			flat.RequestMode = &req.RequestMode
		}
		if flat.MultimodalEnabled == nil {
			flat.MultimodalEnabled = req.MultimodalEnabled
		}
		if flat.APIKey == nil {
			if req.ClearAPIKey {
				empty := ""
				flat.APIKey = &empty
			} else if req.APIKey != "" {
				flat.APIKey = &req.APIKey
			}
		}
		selected := req.Profiles[provider]
		active := applyTextProfile(applyTextProfile(profiles[provider], selected), flat)
		if flat.APIKey == nil {
			flat.APIKey = selected.APIKey
		}
		if provider == "official" {
			active = s.officialTextProfile(active)
		} else {
			if err := s.applyTextKey(keys, provider, active, flat.APIKey); err != nil {
				return err
			}
		}
		profiles[provider] = active
		if s.official != nil {
			delete(keys, "official")
		}

		if err := q.UpdateTextProvider(ctx, store.UpdateTextProviderParams{
			TenantID: tid, MultimodalEnabled: pgtype.Bool{Bool: active.MultimodalEnabled, Valid: true},
			TextProvider: provider, TextBaseUrl: active.BaseURL, TextModel: active.Model,
			TextRequestMode: active.RequestMode, ContextLengthLimit: int32(active.ContextLengthLimit),
		}); err != nil {
			return err
		}
		encoded, err := json.Marshal(profiles)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE tenant_settings
SET extra=jsonb_set(extra,'{text_model_profiles}',$2::jsonb,true) WHERE tenant_id=$1`, tid, encoded); err != nil {
			return err
		}
		keyJSON, err := json.Marshal(keys)
		if err != nil {
			return err
		}
		secretProfiles, err := s.cipher.Encrypt(string(keyJSON))
		if err != nil {
			return err
		}
		var secretActive []byte
		if key := usableModelKey(keys[provider], s.effectiveTextBase(active.BaseURL)); key != "" {
			secretActive, err = s.cipher.Encrypt(key)
			if err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `
INSERT INTO tenant_secrets (tenant_id,payload,text_api_key,text_model_profile_keys)
VALUES ($1,'{}'::bytea,$2,$3)
ON CONFLICT (tenant_id) DO UPDATE SET text_api_key=EXCLUDED.text_api_key,
	text_model_profile_keys=EXCLUDED.text_model_profile_keys,updated_at=now()`, tid, secretActive, secretProfiles)
		return err
	})
}
