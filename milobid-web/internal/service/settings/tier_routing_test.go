package settings

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestNormalizeModelPresets(t *testing.T) {
	got := NormalizeModelPresets([]ModelPreset{
		{ID: "fast", Label: "极速经济模型", Description: "响应快", ProfileID: "DeepSeek", ModelName: " deepseek-chat "},
		{ID: "fast", Label: "重复ID自动去重", ProfileID: "milorouter", ModelName: "claude-sonnet-4-5"},
		{ID: "invalid", Label: "非法服务商应忽略", ProfileID: "unknown-provider", ModelName: "foo"},
		{ID: "", Label: "自动生成ID", ProfileID: "火山引擎", ModelName: "doubao-pro"},
	})

	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3", len(got))
	}
	if got[0].ID != "fast" || got[0].ProfileID != "deepseek" || got[0].ModelName != "deepseek-chat" || !got[0].IsDefault {
		t.Errorf("got[0] = %+v, unexpected", got[0])
	}
	if got[1].ID != "fast-2" || got[1].ProfileID != "milorouter" || got[1].BaseURL != MiloRouterBaseURL || got[1].IsDefault {
		t.Errorf("got[1] = %+v, want deduplicated id fast-2 with milorouter baseUrl", got[1])
	}
	if got[2].ID != "preset-4" || got[2].ProfileID != "volcengine" || got[2].IsDefault {
		t.Errorf("got[2] = %+v, want volcengine preset", got[2])
	}
}

func TestNormalizeModelPresets_DefaultAndIndependentConfig(t *testing.T) {
	multi := true
	tempOn := true
	temp := 0.3
	got := NormalizeModelPresets([]ModelPreset{
		{
			ID:                 "milo-1",
			Label:              "Milo Fast",
			ProfileID:          "milorouter",
			BaseURL:            "https://spoofed.example/v1",
			ModelName:          "deepseek-v4.1-flash",
			APIKey:             "sk-secret-1",
			IsDefault:          false,
			MultimodalEnabled:  &multi,
			ReasoningEffort:    "high",
			ContextLengthLimit: 1048576,
			OutputTokenLimit:   393216,
			ConcurrencyLimit:   20,
			TemperatureEnabled: &tempOn,
			Temperature:        &temp,
			RequestMode:        "stream",
		},
		{
			ID:        "custom-1",
			Label:     "Custom Endpoint A",
			ProfileID: "custom",
			BaseURL:   "https://api-a.example/v1",
			ModelName: "gpt-4o",
			APIKey:    "sk-secret-2",
			IsDefault: true,
		},
		{
			ID:        "custom-2",
			Label:     "Custom Endpoint B",
			ProfileID: "custom",
			BaseURL:   "https://api-b.example/v1",
			ModelName: "qwen-max",
			IsDefault: true, // duplicate default should be cleared
		},
	})

	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3", len(got))
	}
	if got[0].BaseURL != MiloRouterBaseURL {
		t.Fatalf("milorouter preset baseURL = %q, want %q", got[0].BaseURL, MiloRouterBaseURL)
	}
	if got[0].IsDefault || !got[1].IsDefault || got[2].IsDefault {
		t.Fatalf("expected only custom-1 to be default: %+v", got)
	}

	stripped := stripPresetSecrets(got)
	raw, err := json.Marshal(stripped)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("sk-secret-1")) || bytes.Contains(raw, []byte("sk-secret-2")) {
		t.Fatalf("stripPresetSecrets leaked api key into json: %s", raw)
	}
}

func TestResolvePresetStoredKeyAndHydrate(t *testing.T) {
	profiles := defaultTextProfiles("")
	keys := map[string]modelProfileKey{
		"preset:p1": {BaseURL: "https://api-a.example/v1", Key: "sk-key-a-1234567890"},
		"preset:p2": {BaseURL: "https://api-b.example/v1", Key: "sk-key-b-0987654321"},
	}
	p1 := ModelPreset{ID: "p1", Label: "A", ProfileID: "custom", BaseURL: "https://api-a.example/v1", ModelName: "model-a", IsDefault: true}
	p2 := ModelPreset{ID: "p2", Label: "B", ProfileID: "custom", BaseURL: "https://api-b.example/v1", ModelName: "model-b"}
	p1Moved := ModelPreset{ID: "p1", Label: "A", ProfileID: "custom", BaseURL: "https://evil.example/v1", ModelName: "model-a"}

	if got := resolvePresetStoredKey(p1, p1.BaseURL, keys); got != "sk-key-a-1234567890" {
		t.Fatalf("p1 key = %q", got)
	}
	if got := resolvePresetStoredKey(p2, p2.BaseURL, keys); got != "sk-key-b-0987654321" {
		t.Fatalf("p2 key = %q", got)
	}
	if got := resolvePresetStoredKey(p1Moved, p1Moved.BaseURL, keys); got != "" {
		t.Fatalf("p1 key must not be reused across different base URL, got %q", got)
	}

	svc := &Service{}
	hydrated := svc.hydratePresetsForAdmin([]ModelPreset{p1, p2}, profiles, keys)
	raw, err := json.Marshal(hydrated)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("sk-key-a-1234567890")) || bytes.Contains(raw, []byte("sk-key-b-0987654321")) {
		t.Fatalf("hydrated admin presets leaked plaintext key: %s", raw)
	}
	if len(hydrated) != 2 || !hydrated[0].HasAPIKey || hydrated[0].APIKey != TextKeyPlaceholder || !hydrated[0].IsDefault {
		t.Fatalf("unexpected hydrated[0]: %+v", hydrated[0])
	}
	if !hydrated[1].HasAPIKey || hydrated[1].APIKey != TextKeyPlaceholder || hydrated[1].IsDefault {
		t.Fatalf("unexpected hydrated[1]: %+v", hydrated[1])
	}
}

func TestParseModelPresets_NewAndLegacy(t *testing.T) {
	// 新格式 {"presets":[...]}
	newRaw := []byte(`{"presets":[{"id":"ds","label":"DeepSeek","profileId":"deepseek","modelName":"deepseek-chat"}]}`)
	newList := ParseModelPresets(newRaw)
	if len(newList) != 1 || newList[0].ID != "ds" || newList[0].ProfileID != "deepseek" {
		t.Fatalf("new format parsed = %+v", newList)
	}

	// 旧格式 {"silver":{...},"gold":{...}} 平滑兼容
	legacyRaw := []byte(`{"silver":{"profileId":"deepseek","modelName":"deepseek-chat"},"gold":{"profileId":"milorouter","modelName":"claude-opus"}}`)
	legacyList := ParseModelPresets(legacyRaw)
	if len(legacyList) != 2 {
		t.Fatalf("legacy format len = %d, want 2", len(legacyList))
	}
	if legacyList[0].ID != "silver" || legacyList[0].ProfileID != "deepseek" || !legacyList[0].IsDefault {
		t.Errorf("legacyList[0] = %+v", legacyList[0])
	}
	if legacyList[1].ID != "gold" || legacyList[1].ProfileID != "milorouter" || legacyList[1].IsDefault {
		t.Errorf("legacyList[1] = %+v", legacyList[1])
	}

	// 非法 JSON 容错
	if empty := ParseModelPresets([]byte("{not-json")); len(empty) != 0 {
		t.Errorf("invalid json should return empty slice, got %+v", empty)
	}
}
