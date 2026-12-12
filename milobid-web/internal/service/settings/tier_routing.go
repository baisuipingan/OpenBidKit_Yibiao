package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/secret"
	"milobid-web/internal/store"
)

const (
	MaxModelPresets            = 20
	MiloRouterBaseURL          = "https://milorouter.com/v1"
	presetSecretKeyPrefix      = "preset:"
	defaultPresetContextLimit  = 400000
	defaultPresetOutputLimit   = 128000
	defaultPresetConcurrency   = 10
	defaultPresetTemperature   = 0.7
	miloRouterDefaultContext   = 1048576
	miloRouterDefaultOutput    = 393216
	miloRouterDefaultReasoning = "high"
)

// ModelPreset 描述管理员配置的一条可选文本模型预设。
// 每条预设独立持有接口类型（milorouter / custom）、Base URL、模型名与高级参数；
// 真实 API Key 仅加密保存在 tenant_secrets.text_model_profile_keys["preset:"+ID] 中，绝不落盘到 tier_model_routing JSONB。
type ModelPreset struct {
	ID                 string   `json:"id"`
	Label              string   `json:"label"`
	Description        string   `json:"description,omitempty"`
	ProfileID          string   `json:"profileId"`
	ModelName          string   `json:"modelName,omitempty"`
	IsDefault          bool     `json:"isDefault,omitempty"`
	BaseURL            string   `json:"baseUrl,omitempty"`
	APIKey             string   `json:"apiKey,omitempty"`
	HasAPIKey          bool     `json:"hasApiKey,omitempty"`
	MaskedAPIKey       string   `json:"maskedApiKey,omitempty"`
	MultimodalEnabled  *bool    `json:"multimodalEnabled,omitempty"`
	ReasoningEffort    string   `json:"reasoningEffort,omitempty"`
	ContextLengthLimit int      `json:"contextLengthLimit,omitempty"`
	OutputTokenLimit   int      `json:"outputTokenLimit,omitempty"`
	ConcurrencyLimit   int      `json:"concurrencyLimit,omitempty"`
	TemperatureEnabled *bool    `json:"temperatureEnabled,omitempty"`
	Temperature        *float64 `json:"temperature,omitempty"`
	RequestMode        string   `json:"requestMode,omitempty"`
}

// PublicModelPreset 是面向普通成员/工作台展示的脱敏模型预设视图。
type PublicModelPreset struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	Description    string `json:"description,omitempty"`
	ProfileID      string `json:"profileId"`
	ModelName      string `json:"modelName,omitempty"`
	EffectiveModel string `json:"effectiveModel,omitempty"`
	IsDefault      bool   `json:"isDefault,omitempty"`
	Available      bool   `json:"available"`
}

// modelPresetsStorage 存储在 tenant_commercial_config.tier_model_routing (JSONB) 中，
// 同时向后兼容历史 {"silver":{...},"gold":{...}} 结构。
type modelPresetsStorage struct {
	Presets []ModelPreset    `json:"presets,omitempty"`
	Silver  *legacyTierRoute `json:"silver,omitempty"`
	Gold    *legacyTierRoute `json:"gold,omitempty"`
}

type legacyTierRoute struct {
	ProfileID string `json:"profileId"`
	ModelName string `json:"modelName,omitempty"`
}

var presetIDUnsafeRe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// NormalizeModelPresetID 规范化项目/方案选中的模型预设 ID（空串表示跟随工作区默认模型）。
func NormalizeModelPresetID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 64 {
		return ""
	}
	return trimmed
}

// knownTextProfileID 仅在 raw 明确命中受支持的文本模型服务商时返回规范名称，避免把空值默认成其他服务商。
func knownTextProfileID(raw string) (string, bool) {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	if cleaned == "" {
		return "", false
	}
	for _, p := range textProviders {
		if cleaned == p {
			return p, true
		}
	}
	switch cleaned {
	case "milo", "milorouter":
		return "milorouter", true
	case "doubao", "ark", "火山", "火山引擎":
		return "volcengine", true
	default:
		return "", false
	}
}

// NormalizeModelPresets 清理、去重并校验管理员配置的模型预设列表。
func NormalizeModelPresets(in []ModelPreset) []ModelPreset {
	if len(in) == 0 {
		return []ModelPreset{}
	}
	out := make([]ModelPreset, 0, min(len(in), MaxModelPresets))
	seen := make(map[string]bool, len(in))
	hasDefault := false
	for i, item := range in {
		if len(out) >= MaxModelPresets {
			break
		}
		pid, ok := knownTextProfileID(item.ProfileID)
		if !ok {
			continue
		}
		label := strings.TrimSpace(item.Label)
		model := strings.TrimSpace(item.ModelName)
		if label == "" {
			if model != "" {
				label = model
			} else {
				label = pid
			}
		}
		if len([]rune(label)) > 48 {
			label = string([]rune(label)[:48])
		}
		desc := strings.TrimSpace(item.Description)
		if len([]rune(desc)) > 160 {
			desc = string([]rune(desc)[:160])
		}

		id := strings.TrimSpace(item.ID)
		id = presetIDUnsafeRe.ReplaceAllString(id, "-")
		id = strings.Trim(id, "-_")
		if id == "" {
			id = fmt.Sprintf("preset-%d", i+1)
		}
		if len(id) > 64 {
			id = id[:64]
		}
		baseID := id
		for suffix := 2; seen[id]; suffix++ {
			id = fmt.Sprintf("%s-%d", baseID, suffix)
		}
		seen[id] = true

		baseURL := strings.TrimSpace(item.BaseURL)
		if pid == "milorouter" {
			baseURL = MiloRouterBaseURL
		}

		isDefault := item.IsDefault && !hasDefault
		if isDefault {
			hasDefault = true
		}

		ctxLimit := item.ContextLengthLimit
		if ctxLimit < 0 {
			ctxLimit = 0
		} else if ctxLimit > math.MaxInt32 {
			ctxLimit = math.MaxInt32
		}
		outLimit := item.OutputTokenLimit
		if outLimit < 0 {
			outLimit = 0
		}
		concLimit := item.ConcurrencyLimit
		if concLimit < 0 {
			concLimit = 0
		}
		var tempPtr *float64
		if item.Temperature != nil && *item.Temperature >= 0 && *item.Temperature <= 2 {
			v := *item.Temperature
			tempPtr = &v
		}
		reqMode := strings.TrimSpace(item.RequestMode)
		if reqMode != "normal" && reqMode != "stream" {
			reqMode = ""
		}

		var multimodalPtr *bool
		if item.MultimodalEnabled != nil {
			v := *item.MultimodalEnabled
			multimodalPtr = &v
		}
		var tempEnabledPtr *bool
		if item.TemperatureEnabled != nil {
			v := *item.TemperatureEnabled
			tempEnabledPtr = &v
		}

		out = append(out, ModelPreset{
			ID:                 id,
			Label:              label,
			Description:        desc,
			ProfileID:          pid,
			ModelName:          model,
			IsDefault:          isDefault,
			BaseURL:            baseURL,
			APIKey:             strings.TrimSpace(item.APIKey),
			MultimodalEnabled:  multimodalPtr,
			ReasoningEffort:    strings.TrimSpace(item.ReasoningEffort),
			ContextLengthLimit: ctxLimit,
			OutputTokenLimit:   outLimit,
			ConcurrencyLimit:   concLimit,
			TemperatureEnabled: tempEnabledPtr,
			Temperature:        tempPtr,
			RequestMode:        reqMode,
		})
	}
	if len(out) > 0 && !hasDefault {
		out[0].IsDefault = true
	}
	return out
}

func stripPresetSecrets(in []ModelPreset) []ModelPreset {
	out := make([]ModelPreset, len(in))
	for i, item := range in {
		item.APIKey = ""
		item.HasAPIKey = false
		item.MaskedAPIKey = ""
		out[i] = item
	}
	return out
}

func findDefaultModelPreset(presets []ModelPreset) *ModelPreset {
	if len(presets) == 0 {
		return nil
	}
	for i := range presets {
		if presets[i].IsDefault {
			return &presets[i]
		}
	}
	return &presets[0]
}

func presetDefaultProfile(provider string) TextProfile {
	if provider == "milorouter" {
		return TextProfile{
			BaseURL:               MiloRouterBaseURL,
			Model:                 "deepseek-v4.1-flash",
			MultimodalEnabled:     true,
			ReasoningEffort:       miloRouterDefaultReasoning,
			ContextLengthLimit:    miloRouterDefaultContext,
			OutputTokenLimit:      miloRouterDefaultOutput,
			OutputLimitConfigured: true,
			ConcurrencyLimit:      defaultPresetConcurrency,
			TemperatureEnabled:    false,
			Temperature:           defaultPresetTemperature,
			RequestMode:           "stream",
		}
	}
	return TextProfile{
		ContextLengthLimit:    defaultPresetContextLimit,
		OutputTokenLimit:      defaultPresetOutputLimit,
		OutputLimitConfigured: true,
		ConcurrencyLimit:      defaultPresetConcurrency,
		TemperatureEnabled:    false,
		Temperature:           defaultPresetTemperature,
		RequestMode:           "stream",
	}
}

// presetToTextProfile 将预设配置与历史服务商档案合并为完整运行时 TextProfile。
func presetToTextProfile(p ModelPreset, profiles map[string]TextProfile) TextProfile {
	provider := NormalizeTextProvider(p.ProfileID)
	base, ok := profiles[provider]
	if !ok {
		base = presetDefaultProfile(provider)
	}
	// 当预设已有独立配置（如 custom 填写了自己的 BaseURL）时，若档案默认值为零则兜底默认值
	if base.ContextLengthLimit <= 0 {
		base.ContextLengthLimit = presetDefaultProfile(provider).ContextLengthLimit
	}
	if base.OutputTokenLimit <= 0 {
		base.OutputTokenLimit = presetDefaultProfile(provider).OutputTokenLimit
		base.OutputLimitConfigured = true
	}
	if base.ConcurrencyLimit <= 0 {
		base.ConcurrencyLimit = defaultPresetConcurrency
	}
	if base.RequestMode == "" {
		base.RequestMode = "stream"
	}

	if provider == "milorouter" {
		base.BaseURL = MiloRouterBaseURL
	} else if u := strings.TrimSpace(p.BaseURL); u != "" {
		base.BaseURL = u
	}
	if m := strings.TrimSpace(p.ModelName); m != "" {
		base.Model = m
	} else if strings.TrimSpace(p.BaseURL) != "" {
		// 独立预设未填模型名时不要借用不相关的默认模型名
		base.Model = ""
	}
	if p.MultimodalEnabled != nil {
		base.MultimodalEnabled = *p.MultimodalEnabled
	}
	if p.ReasoningEffort != "" || p.MultimodalEnabled != nil || p.ContextLengthLimit > 0 || p.RequestMode != "" {
		// 预设处于新结构时，尊重预设自身的思考强度（包括留空）
		base.ReasoningEffort = strings.TrimSpace(p.ReasoningEffort)
	}
	if p.ContextLengthLimit > 0 {
		base.ContextLengthLimit = p.ContextLengthLimit
	}
	if p.OutputTokenLimit > 0 {
		base.OutputTokenLimit = p.OutputTokenLimit
		base.OutputLimitConfigured = true
	}
	if p.ConcurrencyLimit > 0 {
		base.ConcurrencyLimit = p.ConcurrencyLimit
	}
	if p.TemperatureEnabled != nil {
		base.TemperatureEnabled = *p.TemperatureEnabled
	}
	if p.Temperature != nil && *p.Temperature >= 0 && *p.Temperature <= 2 {
		base.Temperature = *p.Temperature
	}
	if p.RequestMode == "normal" || p.RequestMode == "stream" {
		base.RequestMode = p.RequestMode
	}
	return base
}

func resolvePresetStoredKey(p ModelPreset, endpoint string, keys map[string]modelProfileKey) string {
	slot := presetSecretKeyPrefix + p.ID
	if saved, ok := keys[slot]; ok {
		return usableModelKey(saved, endpoint)
	}
	// 兼容旧数据：尚未保存独立预设密钥时，按同源校验回退到对应服务商密钥
	return usableModelKey(keys[NormalizeTextProvider(p.ProfileID)], endpoint)
}

func (s *Service) hydratePresetsForAdmin(presets []ModelPreset, profiles map[string]TextProfile, keys map[string]modelProfileKey) []ModelPreset {
	if len(presets) == 0 {
		return []ModelPreset{}
	}
	out := make([]ModelPreset, 0, len(presets))
	for _, p := range presets {
		profile := presetToTextProfile(p, profiles)
		endpoint := s.effectiveTextBase(profile.BaseURL)
		key := resolvePresetStoredKey(p, endpoint, keys)
		uiProvider := "custom"
		if NormalizeTextProvider(p.ProfileID) == "milorouter" {
			uiProvider = "milorouter"
			profile.BaseURL = MiloRouterBaseURL
		}
		multimodal := profile.MultimodalEnabled
		tempEnabled := profile.TemperatureEnabled
		temp := profile.Temperature
		placeholder := ""
		if key != "" {
			placeholder = TextKeyPlaceholder
		}
		out = append(out, ModelPreset{
			ID:                 p.ID,
			Label:              p.Label,
			Description:        p.Description,
			ProfileID:          uiProvider,
			ModelName:          profile.Model,
			IsDefault:          p.IsDefault,
			BaseURL:            profile.BaseURL,
			APIKey:             placeholder,
			HasAPIKey:          key != "",
			MaskedAPIKey:       secret.MaskKey(key),
			MultimodalEnabled:  &multimodal,
			ReasoningEffort:    profile.ReasoningEffort,
			ContextLengthLimit: profile.ContextLengthLimit,
			OutputTokenLimit:   profile.OutputTokenLimit,
			ConcurrencyLimit:   profile.ConcurrencyLimit,
			TemperatureEnabled: &tempEnabled,
			Temperature:        &temp,
			RequestMode:        normalizeTextMode(profile.RequestMode),
		})
	}
	return out
}

// ParseModelPresets 从 JSON 字节解析模型预设列表，自动兼容历史 silver/gold 路由结构。
func ParseModelPresets(raw []byte) []ModelPreset {
	if len(raw) == 0 {
		return []ModelPreset{}
	}
	var storage modelPresetsStorage
	if err := json.Unmarshal(raw, &storage); err != nil {
		// 兜底：允许直接传 JSON 数组
		var list []ModelPreset
		if arrErr := json.Unmarshal(raw, &list); arrErr == nil {
			return stripPresetSecrets(NormalizeModelPresets(list))
		}
		return []ModelPreset{}
	}
	if len(storage.Presets) > 0 {
		return stripPresetSecrets(NormalizeModelPresets(storage.Presets))
	}
	// 兼容旧数据：若历史租户配置过 silver/gold，平滑转换为两条普通模型预设
	var migrated []ModelPreset
	if storage.Silver != nil && strings.TrimSpace(storage.Silver.ProfileID) != "" {
		migrated = append(migrated, ModelPreset{
			ID:          "silver",
			Label:       "高速模型预设",
			Description: "由历史配置迁移",
			ProfileID:   storage.Silver.ProfileID,
			ModelName:   storage.Silver.ModelName,
			IsDefault:   true,
		})
	}
	if storage.Gold != nil && strings.TrimSpace(storage.Gold.ProfileID) != "" {
		migrated = append(migrated, ModelPreset{
			ID:          "gold",
			Label:       "深度模型预设",
			Description: "由历史配置迁移",
			ProfileID:   storage.Gold.ProfileID,
			ModelName:   storage.Gold.ModelName,
		})
	}
	return stripPresetSecrets(NormalizeModelPresets(migrated))
}

// GetModelPresets 读取租户配置的模型预设列表（不含密钥）。
func (s *Service) GetModelPresets(ctx context.Context, tenantID string) ([]ModelPreset, error) {
	if s.pool == nil || s.q == nil {
		return []ModelPreset{}, nil
	}
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, fmt.Errorf("租户标识非法")
	}
	row, err := s.q.GetTenantCommercialConfig(ctx, tid)
	if errors.Is(err, pgx.ErrNoRows) {
		return []ModelPreset{}, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseModelPresets(row.TierModelRouting), nil
}

// SaveModelPresets 保存租户的模型预设列表（每条预设独立加密存储 API Key，并将默认预设同步到工作区默认文本模型）。
func (s *Service) SaveModelPresets(ctx context.Context, tenantID string, presets []ModelPreset) ([]ModelPreset, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, fmt.Errorf("租户标识非法")
	}
	normalized := NormalizeModelPresets(presets)
	if s.pool == nil || s.q == nil {
		return stripPresetSecrets(normalized), nil
	}

	var result []ModelPreset
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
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

		activeSlots := make(map[string]bool, len(normalized))
		for i := range normalized {
			p := &normalized[i]
			legacyProvider := NormalizeTextProvider(p.ProfileID)
			if legacyProvider == "milorouter" {
				p.ProfileID = "milorouter"
				p.BaseURL = MiloRouterBaseURL
			} else {
				if strings.TrimSpace(p.BaseURL) == "" {
					p.BaseURL = profiles[legacyProvider].BaseURL
				}
			}
			endpoint := s.effectiveTextBase(p.BaseURL)
			slot := presetSecretKeyPrefix + p.ID
			activeSlots[slot] = true

			keyVal := strings.TrimSpace(p.APIKey)
			switch keyVal {
			case "":
				delete(keys, slot)
			case TextKeyPlaceholder:
				if saved, hasSlot := keys[slot]; hasSlot {
					if usableModelKey(saved, endpoint) == "" {
						if saved.Key != "" {
							return fmt.Errorf("%s：%w", p.Label, ErrTextKeyOriginChanged)
						}
					}
				} else {
					// 迁移旧预设或旧默认文本配置：仅当目标地址与原已存密钥同源时才继承
					var inherited string
					if usable := usableModelKey(keys[legacyProvider], endpoint); usable != "" {
						inherited = usable
					} else if usable := usableModelKey(keys[NormalizeTextProvider(row.TextProvider)], endpoint); usable != "" {
						inherited = usable
					}
					if inherited != "" {
						keys[slot] = modelProfileKey{BaseURL: endpoint, Key: inherited}
					} else if keys[legacyProvider].Key != "" {
						return fmt.Errorf("%s：%w", p.Label, ErrTextKeyOriginChanged)
					}
				}
			default:
				if modelEndpointScope(endpoint) == "" {
					return fmt.Errorf("%s：%w", p.Label, ErrTextKeyEndpoint)
				}
				keys[slot] = modelProfileKey{BaseURL: endpoint, Key: keyVal}
			}
		}

		// 清理已被删除的预设密钥槽
		for k := range keys {
			if strings.HasPrefix(k, presetSecretKeyPrefix) && !activeSlots[k] {
				delete(keys, k)
			}
		}

		persisted := stripPresetSecrets(normalized)
		raw, err := json.Marshal(modelPresetsStorage{Presets: persisted})
		if err != nil {
			return err
		}
		if _, err := q.UpsertTenantTierModelRouting(ctx, tid, raw); err != nil {
			return err
		}

		// 同步默认预设到 tenant_settings 与 tenant_secrets（保证工作区默认模型、Runtime/Status 与所有未指定预设的任务一致）
		var secretActive []byte
		if def := findDefaultModelPreset(persisted); def != nil {
			defProvider := NormalizeTextProvider(def.ProfileID)
			defProfile := presetToTextProfile(*def, profiles)
			defEndpoint := s.effectiveTextBase(defProfile.BaseURL)
			defKey := resolvePresetStoredKey(*def, defEndpoint, keys)
			profiles[defProvider] = defProfile
			if defKey != "" {
				keys[defProvider] = modelProfileKey{BaseURL: defEndpoint, Key: defKey}
				secretActive, err = s.cipher.Encrypt(defKey)
				if err != nil {
					return err
				}
			} else {
				delete(keys, defProvider)
			}
			if err := q.UpdateTextProvider(ctx, store.UpdateTextProviderParams{
				TenantID:           tid,
				MultimodalEnabled:  pgtype.Bool{Bool: defProfile.MultimodalEnabled, Valid: true},
				TextProvider:       defProvider,
				TextBaseUrl:        defProfile.BaseURL,
				TextModel:          defProfile.Model,
				TextRequestMode:    normalizeTextMode(defProfile.RequestMode),
				ContextLengthLimit: int32(defProfile.ContextLengthLimit),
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
		} else {
			// 所有预设已清空时，保留既有默认密钥字段不动或清空失效槽位；只写回清理后的密钥映射
			activeProvider := NormalizeTextProvider(row.TextProvider)
			if activeKey := usableModelKey(keys[activeProvider], s.effectiveTextBase(profiles[activeProvider].BaseURL)); activeKey != "" {
				secretActive, err = s.cipher.Encrypt(activeKey)
				if err != nil {
					return err
				}
			}
		}

		keyJSON, err := json.Marshal(keys)
		if err != nil {
			return err
		}
		secretProfiles, err := s.cipher.Encrypt(string(keyJSON))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO tenant_secrets (tenant_id,payload,text_api_key,text_model_profile_keys)
VALUES ($1,'{}'::bytea,$2,$3)
ON CONFLICT (tenant_id) DO UPDATE SET text_api_key=EXCLUDED.text_api_key,
	text_model_profile_keys=EXCLUDED.text_model_profile_keys,updated_at=now()`, tid, secretActive, secretProfiles); err != nil {
			return err
		}

		result = s.hydratePresetsForAdmin(persisted, profiles, keys)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ListPublicModelPresets 返回面向工作台与普通成员的脱敏模型预设列表（含可用性检查，不暴露 API Key）。
func (s *Service) ListPublicModelPresets(ctx context.Context, tenantID string) ([]PublicModelPreset, error) {
	presets, err := s.GetModelPresets(ctx, tenantID)
	if err != nil {
		return []PublicModelPreset{}, err
	}
	if len(presets) == 0 {
		return []PublicModelPreset{}, nil
	}
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return []PublicModelPreset{}, fmt.Errorf("租户标识非法")
	}
	_, profiles, keys, err := s.loadTextSettings(ctx, tid)
	if err != nil {
		// 密钥暂不可读时仍返回预设定义，标记不可用
		out := make([]PublicModelPreset, 0, len(presets))
		for _, p := range presets {
			out = append(out, PublicModelPreset{
				ID:          p.ID,
				Label:       p.Label,
				Description: p.Description,
				ProfileID:   p.ProfileID,
				ModelName:   p.ModelName,
				IsDefault:   p.IsDefault,
				Available:   false,
			})
		}
		return out, nil
	}
	out := make([]PublicModelPreset, 0, len(presets))
	for _, p := range presets {
		provider, _, rErr := s.resolvePresetProvider(ctx, tenantID, p, profiles, keys)
		effectiveModel := strings.TrimSpace(p.ModelName)
		if rErr == nil && strings.TrimSpace(provider.Model) != "" {
			effectiveModel = strings.TrimSpace(provider.Model)
		} else if effectiveModel == "" {
			effectiveModel = strings.TrimSpace(presetToTextProfile(p, profiles).Model)
		}
		uiProfileID := "custom"
		if NormalizeTextProvider(p.ProfileID) == "milorouter" {
			uiProfileID = "milorouter"
		}
		out = append(out, PublicModelPreset{
			ID:             p.ID,
			Label:          p.Label,
			Description:    p.Description,
			ProfileID:      uiProfileID,
			ModelName:      p.ModelName,
			EffectiveModel: effectiveModel,
			IsDefault:      p.IsDefault,
			Available:      rErr == nil && strings.TrimSpace(provider.Model) != "",
		})
	}
	return out, nil
}

// ProjectModelPresetID 读取项目当前选中的模型预设 ID（空串表示跟随工作区默认模型）。
func (s *Service) ProjectModelPresetID(ctx context.Context, tenantID, projectID string) string {
	if s.pool == nil || s.q == nil {
		return ""
	}
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return ""
	}
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return ""
	}
	presetID, err := s.q.GetProjectServiceTier(ctx, tid, pid)
	if err != nil {
		return ""
	}
	return NormalizeModelPresetID(presetID)
}

// ProviderForProject 根据项目选中的模型预设自动路由到对应的文本模型；未指定或不可用时回落工作区默认模型。
func (s *Service) ProviderForProject(ctx context.Context, tenantID, projectID string) (agent.Provider, agent.ModelConfig, error) {
	presetID := s.ProjectModelPresetID(ctx, tenantID, projectID)
	return s.ProviderForPreset(ctx, tenantID, presetID)
}

// ProviderForPreset 根据指定模型预设 ID 路由文本模型，未配置或未就绪时优雅回落工作区默认模型。
func (s *Service) ProviderForPreset(ctx context.Context, tenantID, presetID string) (agent.Provider, agent.ModelConfig, error) {
	cleanID := NormalizeModelPresetID(presetID)
	if cleanID == "" {
		return s.Provider(ctx, tenantID)
	}
	presets, err := s.GetModelPresets(ctx, tenantID)
	if err != nil {
		if s.log != nil {
			s.log.Warn("读取模型预设列表失败，回落默认模型", slog.String("preset_id", cleanID), slog.String("error", err.Error()))
		}
		return s.Provider(ctx, tenantID)
	}

	var matched *ModelPreset
	for i := range presets {
		if presets[i].ID == cleanID {
			matched = &presets[i]
			break
		}
	}
	if matched == nil || matched.ProfileID == "" {
		return s.Provider(ctx, tenantID)
	}

	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return agent.Provider{}, agent.ModelConfig{}, fmt.Errorf("租户标识非法")
	}
	_, profiles, keys, err := s.loadTextSettings(ctx, tid)
	if err != nil {
		return s.Provider(ctx, tenantID)
	}
	provider, modelCfg, err := s.resolvePresetProvider(ctx, tenantID, *matched, profiles, keys)
	if err != nil || strings.TrimSpace(provider.Model) == "" {
		errText := "模型名称为空"
		if err != nil {
			errText = err.Error()
		}
		if s.log != nil {
			s.log.Warn("模型预设绑定服务不可用，回落工作区默认模型",
				slog.String("preset_id", cleanID),
				slog.String("profile_id", matched.ProfileID),
				slog.String("error", errText),
			)
		}
		return s.Provider(ctx, tenantID)
	}
	return provider, modelCfg, nil
}

func (s *Service) resolvePresetProvider(
	ctx context.Context,
	tenantID string,
	preset ModelPreset,
	profiles map[string]TextProfile,
	keys map[string]modelProfileKey,
) (agent.Provider, agent.ModelConfig, error) {
	provider := NormalizeTextProvider(preset.ProfileID)
	if provider == "official" {
		return s.resolveProfileProvider(ctx, tenantID, provider, profiles, keys, preset.ModelName)
	}
	profile := presetToTextProfile(preset, profiles)
	baseURL := s.effectiveTextBase(profile.BaseURL)
	if modelEndpointScope(baseURL) == "" {
		return agent.Provider{}, agent.ModelConfig{}, ErrTextKeyEndpoint
	}
	apiKey := resolvePresetStoredKey(preset, baseURL, keys)
	if apiKey == "" {
		return agent.Provider{}, agent.ModelConfig{}, fmt.Errorf("尚未配置该模型预设的 API Key，请联系工作区管理员配置")
	}
	return agent.Provider{BaseURL: baseURL, APIKey: apiKey, Model: profile.Model}, profile.runtime(provider), nil
}

func (s *Service) resolveProfileProvider(
	ctx context.Context,
	tenantID string,
	provider string,
	profiles map[string]TextProfile,
	keys map[string]modelProfileKey,
	modelOverride string,
) (agent.Provider, agent.ModelConfig, error) {
	provider = NormalizeTextProvider(provider)
	profile := profiles[provider]
	if model := strings.TrimSpace(modelOverride); model != "" {
		profile.Model = model
	}
	if provider == "official" {
		if s.official == nil {
			return agent.Provider{}, agent.ModelConfig{}, ErrLegacyOfficialProvider
		}
		profile = s.officialTextProfile(profile)
		if model := strings.TrimSpace(modelOverride); model != "" {
			profile.Model = model
		}
		key, err := s.officialTextKey(ctx, tenantID, true)
		if err != nil {
			return agent.Provider{}, agent.ModelConfig{}, err
		}
		if s.officialProxyBaseURL == "" {
			return agent.Provider{}, agent.ModelConfig{}, fmt.Errorf("官方文本模型服务未配置")
		}
		return agent.Provider{BaseURL: s.officialProxyBaseURL, APIKey: key, Model: profile.Model},
			profile.runtime(provider), nil
	}
	baseURL := s.effectiveTextBase(profile.BaseURL)
	apiKey := usableModelKey(keys[provider], baseURL)
	if apiKey == "" {
		return agent.Provider{}, agent.ModelConfig{}, fmt.Errorf("尚未配置该文本模型服务商的 API Key，请联系工作区管理员配置")
	}
	return agent.Provider{BaseURL: baseURL, APIKey: apiKey, Model: profile.Model}, profile.runtime(provider), nil
}
