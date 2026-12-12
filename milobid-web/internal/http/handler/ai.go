package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/http/middleware"
	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/settings"
	"milobid-web/internal/service/upload"
)

// AI 处理模型连通性测试等直接调用模型的接口。
//
// 背景：桌面版这些调用走 Electron Main（`ai.chat` / `ai.testImageModel`），
// 前端设置页的「测试」按钮依赖它们。Web 版原来没实现，
// 点测试直接 404。
//
// 设计：这两个接口不经过 agent，直接转发到 OpenAI 兼容端点。
// 目的是「验证 Key 能不能用」，不需要 agent 的工具编排。
type AI struct {
	settings        *settings.Service
	client          *http.Client
	uploads         *upload.Service
	recordTextUsage func(context.Context, string, string, int, int, int)
}

func (a *AI) SetTextUsageRecorder(record func(context.Context, string, string, int, int, int)) {
	a.recordTextUsage = record
}

// NewAI 创建 handler。
func NewAI(settingsSvc *settings.Service, uploads *upload.Service) *AI {
	return &AI{
		settings: settingsSvc,
		uploads:  uploads,
		client: &http.Client{
			// 模型首 token 有时要等几十秒，给足时间
			Timeout: 180 * time.Second,
		},
	}
}

// Register 注册路由。
func (a *AI) Register(g *echo.Group) {
	admin := middleware.RequireAdministrator
	g.POST("/ai/chat", a.Chat, admin)
	g.POST("/ai/request-json", a.RequestJSON, admin)
	g.POST("/ai/developer-expansion-json", a.DeveloperExpansionJSON, admin)
	g.POST("/ai/test-image-model", a.TestImageModel, admin)
	g.POST("/ai/test-jev", a.TestJev, admin)
	g.POST("/ai/generate-image", a.GenerateImage, admin)
}

func authorizeProviderOverride(c echo.Context, provided bool) error {
	role, _ := c.Get(middleware.CtxRole).(string)
	if provided && !middleware.IsAdministrator(role) {
		return httpx.Forbidden("请联系工作区管理员配置模型")
	}
	return nil
}

func (a *AI) DeveloperExpansionJSON(c echo.Context) error {
	tenant, _ := identity(c)
	enabled, err := a.settings.DeveloperMode(c.Request().Context(), tenant)
	if err != nil {
		return httpx.Internal(err)
	}
	if !enabled {
		return httpx.Forbidden("请先启用开发者模式")
	}
	return a.RequestJSON(c)
}

// TestJev 用固定样本检查当前 Jev 服务配置。
func (a *AI) TestJev(c echo.Context) error {
	var draft struct {
		BaseURL   *string `json:"baseUrl"`
		ModelName *string `json:"modelName"`
		APIKey    *string `json:"apiKey"`
	}
	if err := c.Bind(&draft); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if draft.APIKey != nil && strings.TrimSpace(*draft.APIKey) == placeholderAPIKey {
		draft.APIKey = nil
	}

	tenantID, _ := identity(c)
	err := a.settings.TestJev(c.Request().Context(), tenantID, settings.SaveJevRequest(draft))
	if err != nil {
		return httpx.Fail(c, "JEV_TEST_FAILED", err.Error())
	}
	return httpx.OK(c, map[string]bool{"success": true})
}

// chatMessage 是 OpenAI 格式的一条消息。
type chatMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

// chatProviderOverride 允许管理员在模型测试时指定单条预设或草稿连接参数。
type chatProviderOverride struct {
	BaseURL         string `json:"baseUrl"`
	APIKey          string `json:"apiKey"`
	Model           string `json:"model"`
	PresetID        string `json:"presetId,omitempty"`
	ProfileID       string `json:"profileId,omitempty"`
	RequestMode     string `json:"requestMode,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
}

// chatRequest 是前端传来的请求。
type chatRequest struct {
	Messages []chatMessage `json:"messages"`
	// Provider 可选：不传则用租户配置
	Provider       *chatProviderOverride `json:"provider"`
	TimeoutMS      int                   `json:"timeout_ms"`
	TimeoutMessage string                `json:"timeout_message"`
	// Temperature 可选
	Temperature *float64 `json:"temperature"`
	// MaxTokens 可选
	MaxTokens      int               `json:"max_tokens"`
	ResponseFormat map[string]string `json:"response_format"`
}

func (a *AI) prepareChatImages(c echo.Context, messages []chatMessage) error {
	checked := false
	for _, message := range messages {
		parts, ok := message.Content.([]any)
		if !ok {
			continue
		}
		for index, value := range parts {
			part, ok := value.(map[string]any)
			if !ok || (part["type"] != "image_url" && part["type"] != "local_image") {
				continue
			}
			if !checked {
				tenant, _ := identity(c)
				view, err := a.settings.GetView(c.Request().Context(), tenant)
				if err != nil {
					return httpx.Internal(err)
				}
				if !view.Text.MultimodalEnabled {
					return httpx.BadRequest("当前文本模型未开启多模态支持，请在设置中开启后重试")
				}
				checked = true
			}
			if part["type"] == "local_image" {
				ref, _ := part["path"].(string)
				path, err := a.uploads.Resolve(requestUploadOwner(c), ref)
				if err != nil {
					return httpx.BadRequest("请选择一张已上传的测试图片")
				}
				dataURL, err := uploadedChatImageURL(path)
				if err != nil {
					return httpx.BadRequest(err.Error())
				}
				image := map[string]string{"url": dataURL}
				if detail, ok := part["detail"].(string); ok && detail != "" {
					image["detail"] = detail
				}
				parts[index] = map[string]any{"type": "image_url", "image_url": image}
			}
		}
	}
	return nil
}

func uploadedChatImageURL(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("读取测试图片失败，请重新上传")
	}
	defer file.Close()
	const limit = 20 << 20
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return "", fmt.Errorf("读取测试图片失败，请重新上传")
	}
	if len(data) > limit {
		return "", fmt.Errorf("测试图片超过 20 MB")
	}
	mime := http.DetectContentType(data)
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
	default:
		return "", fmt.Errorf("请选择 PNG、JPEG、GIF 或 WebP 图片")
	}
}

// Chat 调用文本模型，返回纯文本回复。
//
// 前端设置页「测试」按钮走这里：发一条 "hi"，看模型能不能回。
func (a *AI) Chat(c echo.Context) error {
	tenantID, _ := identity(c)

	var req chatRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if len(req.Messages) == 0 {
		return httpx.BadRequest("messages 不能为空")
	}
	if err := a.prepareChatImages(c, req.Messages); err != nil {
		return err
	}

	provider, modelConfig, err := a.resolveProvider(c, tenantID, req.Provider)
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}

	// 超时：用请求指定的，默认 60 秒
	timeout := 60 * time.Second
	if req.TimeoutMS > 0 {
		timeout = time.Duration(req.TimeoutMS) * time.Millisecond
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), timeout)
	defer cancel()

	reply, err := a.callChat(ctx, tenantID, provider, modelConfig, req)
	if err != nil {
		msg := err.Error()
		if ctx.Err() == context.DeadlineExceeded && req.TimeoutMessage != "" {
			msg = req.TimeoutMessage
		}
		return textCallFailure(c, "AI_CALL_FAILED", msg, err)
	}

	return httpx.OK(c, reply)
}

// RequestJSON 调用模型并强制返回 JSON。
func (a *AI) RequestJSON(c echo.Context) error {
	tenantID, _ := identity(c)

	var req chatRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if len(req.Messages) == 0 {
		return httpx.BadRequest("messages 不能为空")
	}
	if err := a.prepareChatImages(c, req.Messages); err != nil {
		return err
	}
	if req.ResponseFormat == nil {
		req.ResponseFormat = map[string]string{"type": "json_object"}
	}

	provider, modelConfig, err := a.resolveProvider(c, tenantID, req.Provider)
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}

	timeout := 120 * time.Second
	if req.TimeoutMS > 0 {
		timeout = time.Duration(req.TimeoutMS) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(c.Request().Context(), timeout)
	defer cancel()

	reply, err := a.callChat(ctx, tenantID, provider, modelConfig, req)
	if err != nil {
		return textCallFailure(c, "AI_CALL_FAILED", err.Error(), err)
	}

	var parsed any
	if json.Unmarshal([]byte(stripJSONFence(reply)), &parsed) == nil {
		return httpx.OK(c, parsed)
	}
	req.Messages = []chatMessage{
		{Role: "system", Content: "修复原结果中的 JSON 语法问题，保留字段和值，只返回修复后的完整 JSON。"},
		{Role: "user", Content: truncateForError(reply, 60000)},
	}
	repaired, err := a.callChat(ctx, tenantID, provider, modelConfig, req)
	if err != nil {
		return textCallFailure(c, "AI_JSON_INVALID", "修复模型返回的 JSON 失败："+err.Error(), err)
	}
	if err := json.Unmarshal([]byte(stripJSONFence(repaired)), &parsed); err != nil {
		return httpx.Fail(c, "AI_JSON_INVALID", "模型修复后仍未返回有效 JSON")
	}
	return httpx.OK(c, parsed)
}

// testImageRequest 是生图测试请求。
//
// 前端设置页「测试」传的是整个 ClientConfig（含 image_model），
// 也兼容早期 provider / config 两种嵌套写法。
type testImageRequest struct {
	Provider *struct {
		BaseURL string `json:"baseUrl"`
		APIKey  string `json:"apiKey"`
		Model   string `json:"model"`
	} `json:"provider"`
	Config     *imageTestConfig `json:"config"`
	ImageModel *imageTestConfig `json:"image_model"`
	ImageSize  string           `json:"image_size"`
}

type imageTestConfig struct {
	Provider    string  `json:"provider"`
	BaseURL     string  `json:"base_url"`
	APIKey      string  `json:"api_key"`
	Model       string  `json:"model_name"`
	Size        string  `json:"image_size"`
	Ratio       string  `json:"image_ratio"`
	Watermark   *bool   `json:"image_watermark"`
	RequestMode string  `json:"request_mode"`
	Workflow    *string `json:"comfyui_workflow"`
}

// configuredAPIKeyPlaceholder 与 config handler 返回给前端的占位符一致。
// 前端测试时会把这个占位符原样传回，服务端应改用库里存的真实 Key。
const configuredAPIKeyPlaceholder = "__CONFIGURED__"

// pickImageTestCredentials 从请求体解析生图测试用的 Base URL / Key / 模型。
//
// 优先级：provider → config → image_model（ClientConfig）→ 调用方提供的回退值。
// 返回的 usedRequest 表示是否用了请求里显式携带的地址（相对租户库回退）。
func pickImageTestCredentials(req testImageRequest, fallbackBase, fallbackKey, fallbackModel string) (baseURL, apiKey, model string, usedRequest bool) {
	switch {
	case req.Provider != nil && strings.TrimSpace(req.Provider.BaseURL) != "":
		return strings.TrimSpace(req.Provider.BaseURL), strings.TrimSpace(req.Provider.APIKey), strings.TrimSpace(req.Provider.Model), true
	case req.Config != nil && strings.TrimSpace(req.Config.BaseURL) != "":
		return strings.TrimSpace(req.Config.BaseURL), strings.TrimSpace(req.Config.APIKey), strings.TrimSpace(req.Config.Model), true
	case req.ImageModel != nil && strings.TrimSpace(req.ImageModel.BaseURL) != "":
		return strings.TrimSpace(req.ImageModel.BaseURL), strings.TrimSpace(req.ImageModel.APIKey), strings.TrimSpace(req.ImageModel.Model), true
	default:
		return strings.TrimSpace(fallbackBase), strings.TrimSpace(fallbackKey), strings.TrimSpace(fallbackModel), false
	}
}

// resolveProvider 取模型配置：请求里带就用，否则从租户配置读。
func (a *AI) resolveProvider(c echo.Context, tenantID string, explicit *chatProviderOverride) (agent.Provider, agent.ModelConfig, error) {
	if explicit != nil && (strings.TrimSpace(explicit.BaseURL) != "" || strings.TrimSpace(explicit.PresetID) != "" || strings.TrimSpace(explicit.ProfileID) != "") {
		baseURL := strings.TrimSpace(explicit.BaseURL)
		apiKey := strings.TrimSpace(explicit.APIKey)
		if a.settings != nil {
			var err error
			baseURL, apiKey, err = a.settings.ResolveTextDraftCredentials(
				c.Request().Context(),
				tenantID,
				explicit.PresetID,
				explicit.ProfileID,
				baseURL,
				apiKey,
			)
			if err != nil {
				return agent.Provider{}, agent.ModelConfig{}, err
			}
		} else if apiKey == "" || apiKey == placeholderAPIKey {
			return agent.Provider{}, agent.ModelConfig{}, fmt.Errorf("请提供完整 API Key，或使用当前已保存的文本模型设置")
		}
		modelName := strings.TrimSpace(explicit.Model)
		if modelName == "" {
			return agent.Provider{}, agent.ModelConfig{}, fmt.Errorf("请先填写或选择模型名称")
		}
		var cfg agent.ModelConfig
		if explicit.RequestMode == "normal" || explicit.RequestMode == "stream" {
			cfg.RequestMode = explicit.RequestMode
		}
		if effort := strings.TrimSpace(explicit.ReasoningEffort); effort != "" {
			cfg.ReasoningEffort = effort
		}
		return agent.Provider{BaseURL: baseURL, APIKey: apiKey, Model: modelName}, cfg, nil
	}
	if pid, _ := projectID(c); pid != "" {
		return a.settings.ProviderForProject(c.Request().Context(), tenantID, pid)
	}
	return a.settings.Provider(c.Request().Context(), tenantID)
}

func (a *AI) callChat(ctx context.Context, tenantID string, provider agent.Provider, model agent.ModelConfig, req chatRequest) (string, error) {
	reply, err := agent.RequestTextCompletion(ctx, a.client, tenantID, provider, model, req.Messages, agent.TextCompletionOptions{
		Temperature: req.Temperature, MaxTokens: req.MaxTokens, ResponseFormat: req.ResponseFormat,
	})
	if err == nil && a.recordTextUsage != nil {
		a.recordTextUsage(ctx, tenantID, provider.Model, reply.PromptTokens, reply.CompletionTokens, reply.CachedTokens)
	}
	return reply.Content, err
}

func textCallFailure(c echo.Context, code, message string, err error) error {
	var failure *agent.TextHTTPError
	if errors.As(err, &failure) && (failure.ContentType == "text/html" || failure.ContentType == "application/xhtml+xml") {
		return httpx.FailWithDetail(c, code, message, failure)
	}
	return httpx.Fail(c, code, message)
}

// stripJSONFence 去掉 ``` 围栏。
func stripJSONFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	lines := strings.Split(s, "\n")
	if len(lines) < 2 {
		return s
	}
	lines = lines[1:]
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == "```" {
			lines = lines[:i]
			break
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// truncateForError 截断错误详情，避免响应过大。
func truncateForError(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}
