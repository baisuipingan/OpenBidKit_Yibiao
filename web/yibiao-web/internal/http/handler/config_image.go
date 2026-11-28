package handler

import (
	"errors"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/secret"
	"github.com/patrick/yibiao-web/internal/service/settings"
)

func imageProfilePatch(body map[string]any) settings.ImageProfilePatch {
	field := func(keys ...string) *string {
		for _, key := range keys {
			if value, ok := body[key].(string); ok {
				return &value
			}
		}
		return nil
	}
	patch := settings.ImageProfilePatch{
		BaseURL: field("image_base_url", "base_url"), Model: field("image_model", "model_name", "model"),
		APIKey: field("image_api_key", "api_key"), Size: field("image_size"),
		Ratio: field("image_ratio"), Watermark: boolField(body, "image_watermark"),
		RequestMode: field("request_mode"), Workflow: field("comfyui_workflow"),
	}
	if limit := pickInt(body, "concurrency_limit"); limit > 0 {
		patch.ConcurrencyLimit = &limit
	}
	return patch
}

func (c *Config) saveCompatibleImageModel(e echo.Context, tenantID string, body, nested map[string]any) error {
	patch := imageProfilePatch(nested)
	// Legacy flat aliases override the nested value when both are provided.
	if base, ok := body["image_base_url"].(string); ok {
		patch.BaseURL = &base
	}
	if model, ok := body["image_model"].(string); ok {
		patch.Model = &model
	}
	if key, ok := body["image_api_key"].(string); ok {
		patch.APIKey = &key
	}
	request := settings.SaveImageModelRequest{
		Provider:          firstNonEmpty(pickString(body, "image_provider"), pickString(nested, "provider")),
		ImageProfilePatch: patch,
	}
	if profiles, ok := body["image_model_profiles"].(map[string]any); ok {
		request.Profiles = make(map[string]settings.ImageProfilePatch, len(profiles))
		for provider, fields := range profiles {
			if profile, ok := fields.(map[string]any); ok {
				request.Profiles[provider] = imageProfilePatch(profile)
			}
		}
	}
	err := c.svc.SaveImageModel(e.Request().Context(), tenantID, request)
	if errors.Is(err, settings.ErrImageModelKeyChange) || errors.Is(err, settings.ErrImageModelEndpoint) || errors.Is(err, settings.ErrLegacyOfficialProvider) {
		return httpx.BadRequest(err.Error())
	}
	if err != nil {
		return httpx.Internal(err)
	}
	return nil
}

func imageModelTestState(model settings.ImageModel) settings.ImageModelTest {
	if model.Test.Status == "available" && model.Validate() != nil {
		return settings.ImageModelTest{Status: "untested"}
	}
	return model.Test
}

func compatibleImageResponse(model settings.ImageModel) map[string]any {
	state := imageModelTestState(model)
	testedAt := ""
	if !state.TestedAt.IsZero() {
		testedAt = state.TestedAt.Format(time.RFC3339Nano)
	}
	maskedKey := ""
	if model.Provider != "official" {
		maskedKey = secret.MaskKey(model.APIKey)
	}
	return map[string]any{
		"provider":          settings.NormalizeImageProvider(model.Provider),
		"base_url":          model.BaseURL,
		"api_key":           apiKeyPlaceholder(model.APIKey != ""),
		"model_name":        model.Model,
		"image_size":        model.Size,
		"image_ratio":       model.Ratio,
		"image_watermark":   model.Watermark,
		"request_mode":      model.RequestMode,
		"concurrency_limit": model.ConcurrencyLimit,
		"comfyui_workflow":  model.Workflow,
		"has_api_key":       model.APIKey != "",
		"masked_api_key":    maskedKey,
		"status":            state.Status,
		"tested_at":         testedAt,
		"last_error":        state.LastError,
	}
}
