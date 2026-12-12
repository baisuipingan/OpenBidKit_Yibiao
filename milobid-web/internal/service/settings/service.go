// Package settings 管理租户级配置（对应桌面版 user_config.json）。
//
// 核心职责：
//   - 读写模型配置（provider、baseUrl、model）
//   - 加密存储 API Key，只向前端暴露 hasTextKey 标志
//   - 为 Agent 任务提供解密后的模型配置
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/secret"
	"milobid-web/internal/store"
)

// Cipher 是加解密接口（便于测试时替换）。
type Cipher interface {
	Encrypt(plain string) ([]byte, error)
	Decrypt(data []byte) (string, error)
}

// Service 管理租户配置。
type Service struct {
	pool   *pgxpool.Pool
	q      *store.Queries
	cipher Cipher
	log    *slog.Logger
	// defaultBaseURL 是未配置时的兜底
	defaultBaseURL       string
	official             *officialClient
	officialProxyBaseURL string
}

// NewService 创建服务。
func NewService(pool *pgxpool.Pool, cipher Cipher, defaultBaseURL string, log *slog.Logger) *Service {
	official, _ := newOfficialClient("")
	return &Service{
		pool:           pool,
		q:              store.New(pool),
		cipher:         cipher,
		log:            log,
		defaultBaseURL: defaultBaseURL,
		official:       official,
	}
}

var ErrLegacyOfficialProvider = errors.New("历史官方模型通道已停用，请联系工作区管理员配置其他模型服务商")

// DisableLegacyOfficialIntegration retains historical profiles without exposing their old account service.
func (s *Service) DisableLegacyOfficialIntegration() {
	s.official = nil
	s.officialProxyBaseURL = ""
}

func (s *Service) CheckModelProvider(provider string) error {
	if provider == "official" && s.official == nil {
		return ErrLegacyOfficialProvider
	}
	return nil
}

// TextView 是前端可见的文本模型配置（不含明文 Key）。
type TextView struct {
	MultimodalEnabled  bool    `json:"multimodal_enabled"`
	Provider           string  `json:"text_provider"`
	BaseURL            string  `json:"text_base_url"`
	Model              string  `json:"text_model"`
	RequestMode        string  `json:"text_request_mode"`
	ContextLengthLimit int     `json:"context_length_limit"`
	OutputTokenLimit   int     `json:"output_token_limit"`
	ReasoningEffort    string  `json:"reasoning_effort"`
	ConcurrencyLimit   int     `json:"concurrency_limit"`
	TemperatureEnabled bool    `json:"temperature_enabled"`
	Temperature        float64 `json:"temperature"`
	// HasAPIKey 只告诉前端「配了没有」，不返回明文
	HasAPIKey bool `json:"has_text_api_key"`
	// MaskedKey 掩码显示，便于用户确认配的是哪个 key
	MaskedKey string `json:"masked_text_api_key,omitempty"`
}

// ImageView 是生图模型配置。
type ImageView struct {
	Provider  string `json:"image_provider"`
	BaseURL   string `json:"image_base_url"`
	Model     string `json:"image_model"`
	HasAPIKey bool   `json:"has_image_api_key"`
	MaskedKey string `json:"masked_image_api_key,omitempty"`
}

// ParserView 是文档解析配置。
type ParserView struct {
	TenderParser  string `json:"tender_parser"`
	MineruBaseURL string `json:"mineru_base_url"`
	HasMineruKey  bool   `json:"has_mineru_api_key"`
}

// View 是完整配置视图（不含明文 Key）。
type View struct {
	Text                    TextView            `json:"text"`
	TextProfiles            map[string]TextView `json:"text_model_profiles"`
	ModelPresets            []ModelPreset       `json:"model_presets"`
	Image                   ImageView           `json:"image"`
	Parser                  ParserView          `json:"parser"`
	Jev                     JevView             `json:"jev"`
	DefaultExportTemplateID string              `json:"technical_plan_default_export_template_id"`
	DeveloperMode           bool                `json:"developer_mode"`
	AgentAutoAnswer         bool                `json:"agent_auto_answer_enabled"`
}

// GetView 读取配置视图。
func (s *Service) GetView(ctx context.Context, tenantID string) (*View, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, fmt.Errorf("租户标识非法")
	}

	row, profiles, profileKeys, err := s.loadTextSettings(ctx, tid)
	if errors.Is(err, secret.ErrDecryptFailed) {
		s.log.Warn("文本模型档案密钥解密失败", slog.String("tenant_id", tenantID))
	} else if err != nil {
		return nil, err
	}

	defaultTemplateID, err := s.q.GetDefaultExportTemplateID(ctx, tid)
	if err != nil {
		return nil, fmt.Errorf("读取默认模板失败: %w", err)
	}

	var general struct {
		DeveloperMode   bool `json:"developer_mode"`
		AgentAutoAnswer bool `json:"agent_auto_answer_enabled"`
	}
	if len(row.Extra) > 0 {
		if err := json.Unmarshal(row.Extra, &general); err != nil {
			return nil, fmt.Errorf("读取通用设置失败: %w", err)
		}
	}
	view := &View{
		DefaultExportTemplateID: defaultTemplateID,
		DeveloperMode:           general.DeveloperMode,
		AgentAutoAnswer:         general.AgentAutoAnswer,

		Image: ImageView{
			Provider: row.ImageProvider,
			BaseURL:  row.ImageBaseUrl,
			Model:    row.ImageModel,
		},
		Parser: ParserView{
			TenderParser:  row.TenderParser,
			MineruBaseURL: row.MineruBaseUrl,
		},
	}

	view.TextProfiles = make(map[string]TextView, len(profiles))
	for provider, profile := range profiles {
		key := usableModelKey(profileKeys[provider], s.effectiveTextBase(profile.BaseURL))
		if provider == "official" {
			key = ""
			if s.official != nil {
				profile = s.officialTextProfile(profile)
				key, err = s.officialTextKey(ctx, tenantID, false)
				if err != nil && !errors.Is(err, ErrOfficialLoginRequired) && !errors.Is(err, secret.ErrDecryptFailed) {
					return nil, err
				}
			}
		}
		textView := activeTextView(provider, profile, key)
		if provider == "official" {
			textView.MaskedKey = ""
		}
		view.TextProfiles[provider] = textView
	}
	view.Text = view.TextProfiles[NormalizeTextProvider(row.TextProvider)]

	// 读密钥：只取长度信息用于掩码
	secrets, err := s.q.GetTenantSecrets(ctx, tid)
	if err == nil {
		if key, derr := s.cipher.Decrypt(secrets.ImageApiKey); derr == nil && key != "" {
			view.Image.HasAPIKey = true
			view.Image.MaskedKey = secret.MaskKey(key)
		}
		if key, derr := s.cipher.Decrypt(secrets.MineruApiKey); derr == nil && key != "" {
			view.Parser.HasMineruKey = true
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("读取密钥失败: %w", err)
	}
	jev, err := s.JevProvider(ctx, tenantID)
	if errors.Is(err, secret.ErrDecryptFailed) {
		s.log.Warn("Jev 密钥解密失败", slog.String("tenant_id", tenantID))
	} else if err != nil {
		return nil, err
	}
	view.Jev = jev.View()
	if presets, rerr := s.GetModelPresets(ctx, tenantID); rerr == nil {
		view.ModelPresets = s.hydratePresetsForAdmin(presets, profiles, profileKeys)
		if def := findDefaultModelPreset(presets); def != nil {
			defProfile := presetToTextProfile(*def, profiles)
			defProvider := NormalizeTextProvider(def.ProfileID)
			if defProvider != "milorouter" {
				defProvider = "custom"
			}
			defKey := resolvePresetStoredKey(*def, s.effectiveTextBase(defProfile.BaseURL), profileKeys)
			view.Text = activeTextView(defProvider, defProfile, defKey)
		}
	} else if s.log != nil {
		s.log.Warn("读取模型预设列表失败", slog.String("tenant_id", tenantID), slog.String("error", rerr.Error()))
	}

	return view, nil
}

func (s *Service) SaveDeveloperMode(ctx context.Context, tenantID string, enabled bool) error {
	return s.saveExtraFlag(ctx, tenantID, "developer_mode", enabled)
}

func (s *Service) SaveAgentAutoAnswer(ctx context.Context, tenantID string, enabled bool) error {
	return s.saveExtraFlag(ctx, tenantID, "agent_auto_answer_enabled", enabled)
}

func (s *Service) AgentAutoAnswer(ctx context.Context, tenantID string) (bool, error) {
	return s.extraFlag(ctx, tenantID, "agent_auto_answer_enabled")
}

func (s *Service) DeveloperMode(ctx context.Context, tenantID string) (bool, error) {
	return s.extraFlag(ctx, tenantID, "developer_mode")
}

func (s *Service) extraFlag(ctx context.Context, tenantID, name string) (bool, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return false, err
	}
	var enabled bool
	err = s.pool.QueryRow(ctx, `
SELECT COALESCE(extra->$2::text = 'true'::jsonb, false)
FROM tenant_settings WHERE tenant_id = $1
`, tid, name).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return enabled, err
}

func (s *Service) saveExtraFlag(ctx context.Context, tenantID, name string, enabled bool) error {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return fmt.Errorf("租户标识非法")
	}
	if _, err := s.q.EnsureTenantSettings(ctx, tid); err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
UPDATE tenant_settings
SET extra = jsonb_set(extra, array[$2::text], to_jsonb($3::boolean), true), updated_at = now()
WHERE tenant_id = $1
`, tid, name, enabled)
	return err
}

// SaveTextRequest 是保存文本模型配置的请求。
type SaveTextRequest struct {
	MultimodalEnabled  *bool  `json:"multimodal_enabled"`
	Provider           string `json:"text_provider"`
	BaseURL            string `json:"text_base_url"`
	Model              string `json:"text_model"`
	RequestMode        string `json:"text_request_mode"`
	ContextLengthLimit int    `json:"context_length_limit"`
	APIKey             string `json:"text_api_key"`
	ClearAPIKey        bool
	TextProfilePatch
	Profiles map[string]TextProfilePatch
}

// SaveText 保存文本模型配置。
func (s *Service) SaveText(ctx context.Context, tenantID string, req SaveTextRequest) error {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return fmt.Errorf("租户标识非法")
	}
	return s.saveTextProfiles(ctx, tid, req)
}

// SaveImageRequest 是保存生图配置的请求。
type SaveImageRequest struct {
	Provider    string `json:"image_provider"`
	BaseURL     string `json:"image_base_url"`
	Model       string `json:"image_model"`
	APIKey      string `json:"image_api_key"`
	ClearAPIKey bool
}

// SaveImage preserves the original partial-update entry point.
func (s *Service) SaveImage(ctx context.Context, tenantID string, req SaveImageRequest) error {
	var key *string
	switch {
	case req.ClearAPIKey:
		key = new("")
	case req.APIKey != "":
		key = &req.APIKey
	}
	return s.SaveImageModel(ctx, tenantID, SaveImageModelRequest{
		Provider: req.Provider, BaseURL: req.BaseURL, Model: req.Model, APIKey: key,
	})
}

// SaveParserRequest 是保存文件解析配置的请求。
type SaveParserRequest struct {
	TenderParser  string
	MineruBaseURL string
	MineruAPIKey  string
	ClearAPIKey   bool
}

// SaveParser 保存招标文件解析配置（部分更新）。
func (s *Service) SaveParser(ctx context.Context, tenantID string, req SaveParserRequest) error {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return fmt.Errorf("租户标识非法")
	}

	if _, err := s.q.EnsureTenantSettings(ctx, tid); err != nil {
		return fmt.Errorf("初始化配置失败: %w", err)
	}

	current, err := s.q.GetTenantSettings(ctx, tid)
	if err != nil {
		return fmt.Errorf("读取当前配置失败: %w", err)
	}

	parser := req.TenderParser
	if parser == "" {
		parser = current.TenderParser
	}
	mineruURL := req.MineruBaseURL
	if mineruURL == "" {
		mineruURL = current.MineruBaseUrl
	}

	if err := s.q.UpdateTenderParser(ctx, store.UpdateTenderParserParams{
		TenantID:      tid,
		TenderParser:  parser,
		MineruBaseUrl: mineruURL,
	}); err != nil {
		return fmt.Errorf("保存文件解析配置失败: %w", err)
	}

	if req.ClearAPIKey {
		_, err := s.pool.Exec(ctx, "UPDATE tenant_secrets SET mineru_api_key = NULL, updated_at = now() WHERE tenant_id = $1", tid)
		return err
	}
	if req.MineruAPIKey != "" {
		enc, err := s.cipher.Encrypt(req.MineruAPIKey)
		if err != nil {
			return fmt.Errorf("加密密钥失败: %w", err)
		}
		if err := s.q.UpsertTenantSecrets(ctx, store.UpsertTenantSecretsParams{
			TenantID:     tid,
			MineruApiKey: enc,
		}); err != nil {
			return fmt.Errorf("保存密钥失败: %w", err)
		}
	}

	return nil
}

// Provider 返回 Agent 任务可用的模型配置（含解密后的 API Key）。
//
// 这是唯一会返回明文 Key 的地方，且只在服务端内部使用。
// ImageAPIKey 返回解密后的生图 API Key。
//
// 仅供服务端内部使用（比如测试连通性）。
// **绝不能直接返回给前端** —— 前端只能拿到 has_* 标志和掩码。
func (s *Service) ImageAPIKey(ctx context.Context, tenantID string) string {
	model, err := s.ImageModel(ctx, tenantID)
	if err != nil {
		return ""
	}
	return model.APIKey
}

func (s *Service) Provider(ctx context.Context, tenantID string) (agent.Provider, agent.ModelConfig, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return agent.Provider{}, agent.ModelConfig{}, fmt.Errorf("租户标识非法")
	}
	row, profiles, keys, err := s.loadTextSettings(ctx, tid)
	if err != nil {
		return agent.Provider{}, agent.ModelConfig{}, err
	}
	if presets, perr := s.GetModelPresets(ctx, tenantID); perr == nil {
		if def := findDefaultModelPreset(presets); def != nil {
			return s.resolvePresetProvider(ctx, tenantID, *def, profiles, keys)
		}
	}
	return s.resolveProfileProvider(ctx, tenantID, row.TextProvider, profiles, keys, "")
}

func textMultimodalEnabled(extra []byte) bool {
	var settings struct {
		Enabled bool `json:"multimodal_enabled"`
	}
	_ = json.Unmarshal(extra, &settings)
	return settings.Enabled
}

// HasProvider 快速检查是否已配置模型。
func (s *Service) HasProvider(ctx context.Context, tenantID string) bool {
	_, _, err := s.Provider(ctx, tenantID)
	return err == nil
}
