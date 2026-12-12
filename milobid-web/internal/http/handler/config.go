package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/events"
	"milobid-web/internal/http/httpx"
	"milobid-web/internal/http/middleware"
	"milobid-web/internal/service/docparse"
	"milobid-web/internal/service/settings"
)

// Config 实现前端 `config.*` 命名空间的接口。
//
// 对应桌面版的 user_config.json 管理。
//
// 关键安全约束：
//
//	桌面版返回完整配置含明文 API Key；
//	Web 版只返回 has_*_api_key 标志和掩码，绝不返回明文。
//
// 结构约束：
//
//	前端类型 `ClientConfig extends AiConfig`（client/src/shared/types/config.ts），
//	意味着文本模型字段扁平在顶层，而 image_model / components 是嵌套对象。
//	任何字段缺失都会让前端读 undefined 报错并白屏。
type Config struct {
	svc *settings.Service
	bus *events.Bus
}

// NewConfig 创建 handler。
func NewConfig(svc *settings.Service, bus *events.Bus) *Config {
	return &Config{svc: svc, bus: bus}
}

// Register 注册路由。
func (c *Config) Register(g *echo.Group) {
	admin := middleware.RequireAdministrator
	g.POST("/config/load", c.Load, admin)
	// 统一保存入口：前端 config.save 传整个配置对象，
	// 只暴露 save-text / save-image 会让设置页保存时 404。
	g.POST("/config/save", c.Save, admin)
	g.POST("/config/save-text", c.SaveText, admin)
	g.POST("/config/save-image", c.SaveImage, admin)
	g.POST("/config/runtime", c.Runtime)
	g.POST("/config/status", c.Status)
	g.POST("/config/list-models", c.ListModels, admin)
	g.POST("/config/get-model-info", c.GetModelInfo, admin)
	g.POST("/config/list-system-fonts", c.ListSystemFonts)
	g.POST("/config/web-pet", c.GetWebPet)
	g.POST("/config/web-pet/update", c.UpdateWebPet, admin)
	g.POST("/auto-confirmation/get-state", c.GetAutoAnswer)
	g.POST("/auto-confirmation/set-enabled", c.SetAutoAnswer, admin)
}

func (c *Config) GetWebPet(e echo.Context) error {
	tenantID, _ := identity(e)
	pet, err := c.svc.GetWebPet(e.Request().Context(), tenantID)
	if err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(e, pet)
}

func (c *Config) UpdateWebPet(e echo.Context) error {
	tenantID, _ := identity(e)
	var change settings.WebPetChange
	if err := e.Bind(&change); err != nil {
		return httpx.BadRequest("桌宠设置无效")
	}
	pet, err := c.svc.UpdateWebPet(e.Request().Context(), tenantID, change)
	switch {
	case errors.Is(err, settings.ErrWebPetChange):
		return httpx.BadRequest(err.Error())
	case errors.Is(err, settings.ErrWebPetNotInstalled):
		return httpx.Conflict("WEB_PET_NOT_INSTALLED", err.Error())
	case err != nil:
		return httpx.Internal(err)
	}
	if c.bus != nil {
		c.bus.Publish("web-pet", events.Scope{TenantID: tenantID}, nil)
	}
	return httpx.OK(e, pet)
}

func (c *Config) GetAutoAnswer(e echo.Context) error {
	tenantID, _ := identity(e)
	enabled, err := c.svc.AgentAutoAnswer(e.Request().Context(), tenantID)
	if err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(e, map[string]bool{"enabled": enabled})
}

func (c *Config) SetAutoAnswer(e echo.Context) error {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := e.Bind(&body); err != nil || body.Enabled == nil {
		return httpx.BadRequest("请选择是否启用自动回答")
	}
	if err := c.saveAutoAnswer(e, *body.Enabled); err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(e, map[string]bool{"success": true, "enabled": *body.Enabled})
}

func (c *Config) saveAutoAnswer(e echo.Context, enabled bool) error {
	tenant, user := identity(e)
	if err := c.svc.SaveAgentAutoAnswer(e.Request().Context(), tenant, enabled); err != nil {
		return err
	}
	if c.bus != nil {
		c.bus.Publish("auto-confirmation", events.Scope{TenantID: tenant, UserID: user}, map[string]bool{"enabled": enabled})
	}
	return nil
}

// Load 读取配置（不含明文 Key）。
func (c *Config) Load(e echo.Context) error {
	tenantID, _ := identity(e)

	view, err := c.svc.GetView(e.Request().Context(), tenantID)
	if err != nil {
		return httpx.Internal(err)
	}
	imageModel, imageModels, err := c.svc.ImageModels(e.Request().Context(), tenantID)
	if err != nil {
		return httpx.Internal(err)
	}

	limits, err := c.svc.RenderLimits(e.Request().Context(), tenantID)
	if err != nil {
		return httpx.Internal(err)
	}

	body := map[string]any{
		// ===== 文本模型（扁平，因为 AiConfig extends TextModelConfig）=====
		"text_model_provider": settings.NormalizeTextProvider(view.Text.Provider),
		// 关键：前端用 `!config.api_key` 判断"未配置"，
		// 返回空串会被误判成未配置并强制跳转设置页。
		// 这里用占位符表示"已配置"，真实 Key 永不返回。
		"api_key":              apiKeyPlaceholder(view.Text.HasAPIKey),
		"base_url":             view.Text.BaseURL,
		"model_name":           view.Text.Model,
		"multimodal_enabled":   view.Text.MultimodalEnabled,
		"reasoning_effort":     view.Text.ReasoningEffort,
		"context_length_limit": view.Text.ContextLengthLimit,
		"output_token_limit":   view.Text.OutputTokenLimit,
		"concurrency_limit":    view.Text.ConcurrencyLimit,
		"temperature_enabled":  view.Text.TemperatureEnabled,
		"temperature":          view.Text.Temperature,
		"request_mode":         normalizeRequestMode(view.Text.RequestMode),
		// Web 版新增：告诉前端「配了没有」，桌面版没这两个字段
		"has_text_api_key":    view.Text.HasAPIKey,
		"masked_text_api_key": view.Text.MaskedKey,

		// ===== 生图模型（嵌套）=====
		"image_model": compatibleImageResponse(imageModel),

		// ===== 文件解析（嵌套）=====
		"components": map[string]any{
			"file_parser": map[string]any{
				"provider":     docparse.NormalizeParser(view.Parser.TenderParser),
				"mineru_token": apiKeyPlaceholder(view.Parser.HasMineruKey),
				"has_token":    view.Parser.HasMineruKey,
			},
			"mermaid_concurrency_limit": limits.Mermaid,
			"html_concurrency_limit":    limits.HTML,
			"jev_base_url":              view.Jev.BaseURL,
			"jev_model_name":            view.Jev.ModelName,
			"jev_api_key":               apiKeyPlaceholder(view.Jev.HasAPIKey),
			"has_jev_api_key":           view.Jev.HasAPIKey,
			"masked_jev_api_key":        view.Jev.MaskedKey,
		},

		// ===== 模型档案表（前端按 provider 索引，必须有全部 key）=====
		// 前端 normalizeTextModelProfile(config.text_model_provider, textModelProfiles[...])
		// 会读 profiles['official'] 等，缺 key 就抛 undefined 错误。
		"text_model_profiles":  buildTextProfiles(view.TextProfiles),
		"model_presets":        view.ModelPresets,
		"image_model_profiles": buildImageProfiles(imageModels),

		// ===== 其他 =====
		"technical_plan_default_export_template_id": view.DefaultExportTemplateID,
		"official_api_model_type":                   officialTextModelType(view.TextProfiles["official"].Model),
		"export_format":                             nil,
		"agent_auto_answer_enabled":                 view.AgentAutoAnswer,
		"developer_mode":                            view.DeveloperMode,
	}

	return httpx.OK(e, body)
}

// Runtime returns the settings read by the normal workbench screens.
func (c *Config) Runtime(e echo.Context) error {
	tenantID, _ := identity(e)
	ctx := e.Request().Context()
	view, err := c.svc.GetView(ctx, tenantID)
	if err != nil {
		return httpx.Internal(err)
	}
	imageModel, err := c.svc.ImageModel(ctx, tenantID)
	if err != nil {
		return httpx.Internal(err)
	}
	role, _ := e.Get(middleware.CtxRole).(string)
	publicPresets, _ := c.svc.ListPublicModelPresets(ctx, tenantID)
	if publicPresets == nil {
		publicPresets = []settings.PublicModelPreset{}
	}
	return httpx.OK(e, map[string]any{
		"developer_mode":    view.DeveloperMode && middleware.IsAdministrator(role),
		"text_ready":        textModelReady(view.Text),
		"concurrency_limit": view.Text.ConcurrencyLimit,
		"default_text_model": map[string]any{
			"provider":   view.Text.Provider,
			"model_name": view.Text.Model,
		},
		"model_presets": publicPresets,
		"image_model": map[string]any{
			"status":            imageModelTestState(imageModel).Status,
			"concurrency_limit": imageModel.ConcurrencyLimit,
		},
		"components": map[string]any{
			"file_parser": map[string]string{"provider": docparse.NormalizeParser(view.Parser.TenderParser)},
		},
		"technical_plan_default_export_template_id": view.DefaultExportTemplateID,
		"export_format": nil,
	})
}

func boolField(body map[string]any, field string) *bool {
	value, ok := body[field].(bool)
	if !ok {
		return nil
	}
	return &value
}

func emptyStringField(body map[string]any, names ...string) bool {
	for _, name := range names {
		if value, ok := body[name].(string); ok {
			return strings.TrimSpace(value) == ""
		}
	}
	return false
}

// SaveText 保存文本模型配置。
//
// 同时兼容两种字段命名：
//   - Web 版：text_api_key / text_base_url / text_model
//   - 桌面版：api_key / base_url / model_name
//
// 前端设置页用的是桌面版命名，所以兼容层是必需的。
func (c *Config) SaveText(e echo.Context) error {
	tenantID, _ := identity(e)

	raw := make(map[string]any)

	// 用通用 map 接收，避免两套结构体
	body := make(map[string]any)
	if err := e.Bind(&body); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	raw = body

	req, err := textSettingsRequest(raw)
	if err != nil {
		return httpx.BadRequest("文本模型配置格式错误")
	}
	if err := c.svc.SaveText(e.Request().Context(), tenantID, req); err != nil {
		return textSettingsError(err)
	}

	return httpx.OK(e, map[string]any{"success": true, "message": "配置已保存"})
}

// Save 统一保存配置（前端 config.save 的落点）。
//
// 为什么需要一个统一入口：设置页保存时传的是整个配置对象
// （文本模型 + 生图模型 + 服务商档案），而不是分开的两块。
// 若只暴露 /config/save-text 和 /config/save-image，
// 前端一次保存会 404。
//
// 实现上按字段分发：有文本相关字段就存文本，有图片字段就存图片。
func (c *Config) Save(e echo.Context) error {
	tenantID, _ := identity(e)

	body := make(map[string]any)
	if err := e.Bind(&body); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	ctx := e.Request().Context()
	nestedImage, hasNestedImage := body["image_model"].(map[string]any)
	for _, provider := range []string{
		pickString(body, "text_provider", "text_model_provider", "provider"),
		firstNonEmpty(pickString(body, "image_provider"), pickString(nestedImage, "provider")),
	} {
		if err := c.svc.CheckModelProvider(provider); err != nil {
			return httpx.BadRequest(err.Error())
		}
	}
	components, _ := body["components"].(map[string]any)
	limits, err := renderLimitsPatch(components)
	if err != nil {
		return err
	}

	if enabled := boolField(body, "agent_auto_answer_enabled"); enabled != nil {
		if err := c.saveAutoAnswer(e, *enabled); err != nil {
			return httpx.Internal(fmt.Errorf("保存自动回答设置失败: %w", err))
		}
	}

	if enabled := boolField(body, "developer_mode"); enabled != nil {
		if err := c.svc.SaveDeveloperMode(ctx, tenantID, *enabled); err != nil {
			return httpx.Internal(fmt.Errorf("保存开发者模式失败: %w", err))
		}
	}

	if value, provided := body["technical_plan_default_export_template_id"]; provided {
		id, err := uuid.Parse(fmt.Sprint(value))
		if err != nil {
			return httpx.BadRequest("模板标识非法")
		}
		err = c.svc.SetDefaultExportTemplate(ctx, tenantID, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("模板不存在")
		}
		if err != nil {
			return httpx.Internal(err)
		}
	}

	if hasTextSettings(body) {
		req, err := textSettingsRequest(body)
		if err != nil {
			return httpx.BadRequest("文本模型配置格式错误")
		}
		if err := c.svc.SaveText(ctx, tenantID, req); err != nil {
			return textSettingsError(err)
		}
	}

	var savedPresets []settings.ModelPreset
	if rawPresets, provided := body["model_presets"]; provided && rawPresets != nil {
		presetsJSON, err := json.Marshal(rawPresets)
		if err != nil {
			return httpx.BadRequest("模型预设列表格式错误")
		}
		var presets []settings.ModelPreset
		if err := json.Unmarshal(presetsJSON, &presets); err != nil {
			return httpx.BadRequest("模型预设列表格式错误")
		}
		savedPresets, err = c.svc.SaveModelPresets(ctx, tenantID, presets)
		if err != nil {
			return textSettingsError(err)
		}
	}

	// 生图模型：前端 ClientConfig 用嵌套 image_model 对象；
	// 旧接口用扁平 image_* 字段。两种都要认。
	hasImageFlat := false
	for _, k := range []string{
		"image_provider", "image_base_url", "image_api_key", "image_model", "image_model_profiles",
	} {
		if _, ok := body[k]; ok {
			hasImageFlat = true
			break
		}
	}
	// 注意：不能把顶层字符串 key "image_model" 当成扁平模型名——
	// ClientConfig 里它是对象；误走扁平会把生图配置写成空串并覆盖。
	if hasNestedImage || hasImageFlat {
		if err := c.saveCompatibleImageModel(e, tenantID, body, nestedImage); err != nil {
			return err
		}
	}

	// 文件解析：components.file_parser
	if components != nil {
		if parser, ok := components["file_parser"].(map[string]any); ok {
			token := pickString(parser, "mineru_token", "token", "api_key")
			if token == placeholderAPIKey {
				token = ""
			}
			req := settings.SaveParserRequest{
				TenderParser:  pickString(parser, "provider", "tender_parser"),
				MineruBaseURL: pickString(parser, "mineru_base_url", "base_url"),
				MineruAPIKey:  token,
				ClearAPIKey:   emptyStringField(parser, "mineru_token", "token", "api_key"),
			}
			if req.TenderParser != "" || req.MineruBaseURL != "" || req.MineruAPIKey != "" || req.ClearAPIKey {
				if err := c.svc.SaveParser(ctx, tenantID, req); err != nil {
					return httpx.Internal(fmt.Errorf("保存文件解析配置失败: %w", err))
				}
			}
		}
		jev := jevConfigPatch(components)
		if jev.BaseURL != nil || jev.ModelName != nil || jev.APIKey != nil {
			if err := c.svc.SaveJev(ctx, tenantID, jev); err != nil {
				if errors.Is(err, settings.ErrJevEndpoint) || errors.Is(err, settings.ErrJevKeyOriginChange) {
					return httpx.BadRequest(err.Error())
				}
				return httpx.Internal(fmt.Errorf("保存 Jev 配置失败: %w", err))
			}
		}
	}

	if limits.Mermaid != nil || limits.HTML != nil {
		if err := c.svc.SaveRenderLimits(ctx, tenantID, limits); err != nil {
			return httpx.Internal(fmt.Errorf("保存转图并发量失败: %w", err))
		}
	}
	resp := map[string]any{"success": true, "message": "配置已保存"}
	if savedPresets != nil {
		resp["model_presets"] = savedPresets
	}
	return httpx.OK(e, resp)
}

func renderLimitsPatch(components map[string]any) (settings.RenderLimitsPatch, error) {
	parse := func(key string) (*int, error) {
		value, present := components[key]
		if !present {
			return nil, nil
		}
		number, ok := value.(float64)
		if !ok || number != math.Trunc(number) || number < 1 || number > settings.MaxRenderConcurrency {
			return nil, httpx.BadRequest("转图并发量须为 1 到 20 的整数")
		}
		return new(int(number)), nil
	}
	mermaid, err := parse("mermaid_concurrency_limit")
	if err != nil {
		return settings.RenderLimitsPatch{}, err
	}
	html, err := parse("html_concurrency_limit")
	return settings.RenderLimitsPatch{Mermaid: mermaid, HTML: html}, err
}

func jevConfigPatch(components map[string]any) settings.SaveJevRequest {
	var req settings.SaveJevRequest
	if value, ok := components["jev_base_url"].(string); ok {
		req.BaseURL = &value
	}
	if value, ok := components["jev_model_name"].(string); ok {
		req.ModelName = &value
	}
	if value, ok := components["jev_api_key"].(string); ok && strings.TrimSpace(value) != placeholderAPIKey {
		req.APIKey = &value
	}
	return req
}

// SaveImage 保存生图配置。
func (c *Config) SaveImage(e echo.Context) error {
	tenantID, _ := identity(e)

	body := make(map[string]any)
	if err := e.Bind(&body); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	// 也支持 image_model 嵌套
	nested := map[string]any{}
	if m, ok := body["image_model"].(map[string]any); ok {
		nested = m
	}

	if err := c.saveCompatibleImageModel(e, tenantID, body, nested); err != nil {
		return err
	}

	return httpx.OK(e, map[string]any{"success": true, "message": "配置已保存"})
}

// Status 返回配置状态。
func (c *Config) Status(e echo.Context) error {
	tenantID, _ := identity(e)

	view, err := c.svc.GetView(e.Request().Context(), tenantID)
	if err != nil {
		return httpx.Internal(err)
	}

	imageModel, err := c.svc.ImageModel(e.Request().Context(), tenantID)
	if err != nil {
		return httpx.Internal(err)
	}

	return httpx.OK(e, map[string]any{
		"textReady":   textModelReady(view.Text),
		"imageReady":  imageModelTestState(imageModel).Status == "available",
		"hasTextKey":  view.Text.HasAPIKey,
		"hasImageKey": imageModel.APIKey != "",
	})
}

func textModelReady(model settings.TextView) bool {
	return model.HasAPIKey && model.BaseURL != "" && model.Model != ""
}

// ListModels 列出设置页选择的服务商提供的模型。
func (c *Config) ListModels(e echo.Context) error {
	tenantID, _ := identity(e)
	ctx := e.Request().Context()
	body := make(map[string]any)
	_ = e.Bind(&body)

	baseURL := strings.TrimSpace(pickString(body, "base_url"))
	apiKey := strings.TrimSpace(pickString(body, "api_key"))
	nested, hasImage := body["image_model"].(map[string]any)
	kind := pickString(body, "model_list_kind")
	imageBase := strings.TrimSpace(pickString(nested, "base_url"))
	imageKey := strings.TrimSpace(pickString(nested, "api_key"))
	// 旧版前端会把生图地址、Key 和模型覆盖到顶层。
	isImage := kind == "image" || (kind == "" && hasImage &&
		baseURL == imageBase && apiKey == imageKey &&
		pickString(body, "model_name") == pickString(nested, "model_name"))
	if isImage {
		if baseURL == "" {
			baseURL = imageBase
		}
		if apiKey == "" || apiKey == placeholderAPIKey {
			apiKey = imageKey
		}
		provider := firstNonEmpty(pickString(nested, "provider"), pickString(body, "image_provider"))
		var err error
		baseURL, apiKey, err = c.svc.ImageModelListCredentials(ctx, tenantID, provider, baseURL, apiKey)
		if err != nil {
			return httpx.Fail(e, "LIST_MODELS_FAILED", err.Error())
		}
	} else {
		provider := pickString(body, "text_model_provider", "text_provider", "provider")
		presetID := pickString(body, "preset_id", "presetId")
		var err error
		baseURL, apiKey, err = c.svc.ResolveTextDraftCredentials(ctx, tenantID, presetID, provider, baseURL, apiKey)
		if err != nil {
			return httpx.Fail(e, "LIST_MODELS_FAILED", err.Error())
		}
	}

	if baseURL == "" {
		return httpx.Fail(e, "MISSING_PROVIDER", "未配置模型服务地址")
	}
	if apiKey == "" {
		return httpx.Fail(e, "MISSING_API_KEY", "未配置 API Key，请在设置中填写")
	}

	models, err := settings.FetchModels(e.Request().Context(), baseURL, apiKey)
	if err != nil {
		return httpx.Fail(e, "LIST_MODELS_FAILED", err.Error())
	}

	return httpx.OK(e, map[string]any{
		"success": true,
		"models":  models,
	})
}

// getModelInfoRequest 对应前端 window.milobid.config.getModelInfo(modelName)。
// Web bridge 未声明位置参数名时，会把单参数包成 { "value": modelName }。
type getModelInfoRequest struct {
	Value     string `json:"value"`
	ModelName string `json:"modelName"`
	ModelID   string `json:"model_name"`
}

// GetModelInfo keeps the Web bridge response format for clients with the old lookup action.
func (c *Config) GetModelInfo(e echo.Context) error {
	var req getModelInfoRequest
	_ = e.Bind(&req)

	modelName := strings.TrimSpace(req.ModelName)
	if modelName == "" {
		modelName = strings.TrimSpace(req.ModelID)
	}
	if modelName == "" {
		modelName = strings.TrimSpace(req.Value)
	}

	result, err := settings.FetchModelInfo(e.Request().Context(), modelName)
	if err != nil {
		return httpx.Fail(e, "GET_MODEL_INFO_FAILED", err.Error())
	}
	return httpx.OK(e, result)
}

// apiKeyPlaceholder 返回 API Key 的占位表示。
//
// 安全要求：绝不返回明文 Key。
// 兼容要求：前端用 truthy 判断"是否已配置"，空串会被误判。
//
// 用固定占位符，前端看到就认为是"已配置"；
// 保存配置时如果收到的值等于占位符，说明用户没改 Key，服务端保留原值。
const placeholderAPIKey = settings.TextKeyPlaceholder

func apiKeyPlaceholder(has bool) string {
	if has {
		return placeholderAPIKey
	}
	return ""
}

func buildTextProfiles(profiles map[string]settings.TextView) map[string]any {
	out := make(map[string]any, len(profiles))
	for provider, profile := range profiles {
		out[provider] = map[string]any{
			"api_key": apiKeyPlaceholder(profile.HasAPIKey), "base_url": profile.BaseURL,
			"model_name": profile.Model, "multimodal_enabled": profile.MultimodalEnabled,
			"reasoning_effort": profile.ReasoningEffort, "context_length_limit": profile.ContextLengthLimit,
			"output_token_limit": profile.OutputTokenLimit, "concurrency_limit": profile.ConcurrencyLimit,
			"temperature_enabled": profile.TemperatureEnabled, "temperature": profile.Temperature,
			"request_mode": profile.RequestMode,
		}
	}
	return out
}

func officialTextModelType(model string) string {
	if model == "REASONING" {
		return "high-quality"
	}
	return "cost-effective"
}

func hasTextSettings(body map[string]any) bool {
	for _, key := range []string{"text_provider", "text_model_provider", "text_base_url", "base_url",
		"text_model", "model_name", "api_key", "text_api_key", "request_mode", "text_request_mode",
		"multimodal_enabled", "reasoning_effort", "context_length_limit", "output_token_limit",
		"concurrency_limit", "temperature_enabled", "temperature", "text_model_profiles"} {
		if _, present := body[key]; present {
			return true
		}
	}
	return false
}

func textSettingsRequest(body map[string]any) (settings.SaveTextRequest, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return settings.SaveTextRequest{}, err
	}
	var flat settings.TextProfilePatch
	if err := json.Unmarshal(data, &flat); err != nil {
		return settings.SaveTextRequest{}, err
	}
	for _, alias := range []struct {
		name string
		to   **string
	}{
		{"text_base_url", &flat.BaseURL}, {"text_model", &flat.Model}, {"model", &flat.Model},
		{"text_request_mode", &flat.RequestMode}, {"text_api_key", &flat.APIKey},
	} {
		if value, ok := body[alias.name].(string); ok && *alias.to == nil {
			*alias.to = &value
		}
	}
	req := settings.SaveTextRequest{
		Provider:         pickString(body, "text_provider", "text_model_provider", "provider"),
		TextProfilePatch: flat,
	}
	if value, present := body["text_model_profiles"]; present {
		raw, err := json.Marshal(value)
		if err != nil {
			return req, err
		}
		if err := json.Unmarshal(raw, &req.Profiles); err != nil {
			return req, err
		}
	}
	return req, nil
}

func textSettingsError(err error) error {
	if errors.Is(err, settings.ErrTextKeyOriginChanged) || errors.Is(err, settings.ErrTextKeyEndpoint) || errors.Is(err, settings.ErrLegacyOfficialProvider) {
		return httpx.BadRequest(err.Error())
	}
	return httpx.Internal(fmt.Errorf("保存文本模型配置失败: %w", err))
}

func buildImageProfiles(models map[string]settings.ImageModel) map[string]any {
	profiles := make(map[string]any, len(models))
	for provider, model := range models {
		profiles[provider] = compatibleImageResponse(model)
	}
	return profiles
}

// --- 取值辅助 ---

// pickString 按优先级从多个 key 里取第一个非空字符串。
func pickString(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// pickInt 读取 JSON 数字或数据库整数。
func pickInt(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int32:
		return int(v)
	case int64:
		return int(v)
	}
	return 0
}

// --- 规范化：数据库值 → 前端枚举 ---

func normalizeRequestMode(v string) string {
	if v == "normal" {
		return "normal"
	}
	return "stream"
}
