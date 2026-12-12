package agent

import (
	"context"
	"errors"
	"testing"
)

func TestResolvePresetProvider(t *testing.T) {
	svc := &Service{}
	svc.SetModelPresetProviderResolver(func(_ context.Context, tenantID, projectID, presetID string) (Provider, ModelConfig, error) {
		switch presetID {
		case "fast":
			return Provider{BaseURL: "https://api.deepseek.com", APIKey: "sk-fast", Model: "deepseek-chat"}, ModelConfig{ContextLengthLimit: 64000}, nil
		case "flagship":
			return Provider{BaseURL: "https://milorouter.com/v1", APIKey: "sk-flagship", Model: "claude-opus"}, ModelConfig{ContextLengthLimit: 200000}, nil
		default:
			if projectID == "proj-1" {
				return Provider{BaseURL: "https://proj.example/v1", APIKey: "sk-proj", Model: "proj-default"}, ModelConfig{}, nil
			}
			return Provider{}, ModelConfig{}, errors.New("unconfigured")
		}
	})

	fallback := Provider{BaseURL: "https://default.example/v1", APIKey: "sk-def", Model: "default-model"}
	fallbackCfg := ModelConfig{ContextLengthLimit: 128000}

	// 1. Explicit ModelPresetID overrides even when fallback provider is populated.
	gotP, gotMC := svc.resolvePresetProvider(context.Background(), "t-1", "p-1", "fast", fallback, fallbackCfg)
	if gotP.Model != "deepseek-chat" || gotMC.ContextLengthLimit != 64000 {
		t.Fatalf("expected fast preset routed model, got %+v %+v", gotP, gotMC)
	}

	// 2. Empty ModelPresetID with empty Provider auto-resolves by ProjectID.
	gotP, _ = svc.resolvePresetProvider(context.Background(), "t-1", "proj-1", "", Provider{}, ModelConfig{})
	if gotP.Model != "proj-default" {
		t.Fatalf("expected project routed model, got %+v", gotP)
	}

	// 3. Resolver failure falls back gracefully to default provider.
	gotP, gotMC = svc.resolvePresetProvider(context.Background(), "t-1", "p-other", "missing-preset", fallback, fallbackCfg)
	if gotP.Model != "default-model" || gotMC.ContextLengthLimit != 128000 {
		t.Fatalf("expected graceful fallback, got %+v %+v", gotP, gotMC)
	}

	// 4. Explicit Provider without ModelPresetID is preserved.
	gotP, _ = svc.resolvePresetProvider(context.Background(), "t-1", "proj-1", "", fallback, fallbackCfg)
	if gotP.Model != "default-model" {
		t.Fatalf("expected explicit provider preserved when no preset specified, got %+v", gotP)
	}
}
