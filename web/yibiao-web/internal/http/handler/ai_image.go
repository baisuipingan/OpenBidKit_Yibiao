package handler

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/image"
	"github.com/patrick/yibiao-web/internal/service/settings"
)

func (a *AI) TestImageModel(c echo.Context) error {
	tenantID, _ := identity(c)
	var req testImageRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	ctx := c.Request().Context()
	var saved settings.ImageModel
	if a.settings != nil {
		current, profiles, err := a.settings.ImageModels(ctx, tenantID)
		if err != nil {
			return httpx.Internal(err)
		}
		saved = current
		provider := ""
		if req.Config != nil {
			provider = req.Config.Provider
		} else if req.ImageModel != nil {
			provider = req.ImageModel.Provider
		}
		if provider != "" {
			saved = profiles[settings.NormalizeImageProvider(provider)]
		}
	}
	selected := saved
	draftSize := req.ImageSize
	base, key, model, explicit := pickImageTestCredentials(req, saved.BaseURL, saved.APIKey, saved.Model)
	if explicit {
		selected.BaseURL, selected.APIKey, selected.Model = base, key, model
		var draft *imageTestConfig
		switch {
		case req.Provider != nil && strings.TrimSpace(req.Provider.BaseURL) != "":
			// Older clients supply only connection parameters.
		case req.Config != nil && strings.TrimSpace(req.Config.BaseURL) != "":
			draft = req.Config
		default:
			draft = req.ImageModel
		}
		if draft != nil {
			selected.Provider = settings.NormalizeImageProvider(firstNonEmpty(strings.TrimSpace(draft.Provider), saved.Provider))
			draftSize = firstNonEmpty(draft.Size, draftSize)
			selected.Ratio = firstNonEmpty(draft.Ratio, selected.Ratio)
			selected.RequestMode = firstNonEmpty(draft.RequestMode, selected.RequestMode)
			if selected.Provider == "comfyui" && draft.Workflow != nil {
				selected.Workflow = strings.TrimSpace(*draft.Workflow)
			}
			if draft.Watermark != nil {
				selected.Watermark = *draft.Watermark
			}
		}
		if key == configuredAPIKeyPlaceholder {
			if !settings.SameImageEndpoint(saved.BaseURL, selected.BaseURL) ||
				settings.NormalizeImageProvider(saved.Provider) != settings.NormalizeImageProvider(selected.Provider) {
				return httpx.Fail(c, "MISSING_CONFIG", settings.ErrImageModelKeyChange.Error())
			}
			selected.APIKey = saved.APIKey
		}
	}
	selected.Size = firstNonEmpty(draftSize, selected.Size)
	requestModel, err := a.settings.OfficialImageRequestModel(ctx, tenantID, selected)
	if err != nil {
		return httpx.Fail(c, "MISSING_CONFIG", err.Error())
	}
	if err := requestModel.Validate(); err != nil {
		return httpx.Fail(c, "MISSING_CONFIG", err.Error())
	}
	started := time.Now().UTC()
	data, format, err := generateConfiguredImage(ctx, tenantID, requestModel, "施工现场安全示意图，一张普通测试图片")
	result := settings.ImageModelTest{TestedAt: started, Status: "available"}
	if err != nil {
		result.Status, result.LastError = "unavailable", err.Error()
	}
	if a.settings != nil {
		current, saveErr := a.settings.RecordImageModelTest(ctx, tenantID, selected, result)
		if saveErr != nil {
			return httpx.Internal(saveErr)
		}
		if !current && !explicit {
			return httpx.Conflict("IMAGE_CONFIG_CHANGED", "生图配置已变更，请重新测试")
		}
	}
	if err != nil {
		return httpx.Fail(c, "IMAGE_TEST_FAILED", err.Error())
	}
	return httpx.OK(c, map[string]any{
		"success": true, "message": "测试成功：已返回图片",
		"image_data": base64.StdEncoding.EncodeToString(data), "mime_type": format.MimeType,
	})
}

// GenerateImage creates a sample using the saved compatible image model.
func (a *AI) GenerateImage(c echo.Context) error {
	tenantID, _ := identity(c)
	var req struct {
		Prompt string `json:"prompt"`
		Size   string `json:"size"`
		Model  string `json:"model"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	ctx := c.Request().Context()
	selected, err := a.settings.ImageModelForGeneration(ctx, tenantID)
	if errors.Is(err, settings.ErrLegacyOfficialProvider) {
		return httpx.Fail(c, "MISSING_CONFIG", err.Error())
	}
	if err != nil {
		return httpx.Internal(err)
	}
	selected.Size = firstNonEmpty(req.Size, selected.Size)
	selected.Model = firstNonEmpty(req.Model, selected.Model)
	if err := selected.Validate(); err != nil {
		return httpx.Fail(c, "MISSING_CONFIG", err.Error())
	}
	prompt := firstNonEmpty(req.Prompt, "a modern construction site with crane, blue sky, photorealistic")
	data, _, err := generateConfiguredImage(ctx, tenantID, selected, prompt)
	if err != nil {
		return httpx.Fail(c, "IMAGE_GEN_FAILED", err.Error())
	}
	return httpx.OK(c, map[string]any{
		"success": true, "size": len(data), "model": selected.Model,
		"message": fmt.Sprintf("生图成功，%d 字节", len(data)),
	})
}

func generateConfiguredImage(ctx context.Context, tenantID string, selected settings.ImageModel, prompt string) ([]byte, image.ImageFormat, error) {
	data, err := image.GenerateConfiguredImage(ctx, tenantID, selected, prompt, selected.Size)
	if err != nil {
		return nil, image.ImageFormat{}, err
	}
	format, err := image.InspectGeneratedImage(data)
	return data, format, err
}
