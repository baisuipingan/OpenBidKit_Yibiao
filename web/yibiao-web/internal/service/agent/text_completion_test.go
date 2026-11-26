package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTextCompletionProfileRequest(t *testing.T) {
	for _, mode := range []string{"normal", "stream"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("parse request: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
					r.Header.Get("Authorization") != "Bearer fixture-key" ||
					body["model"] != "fixture" || body["stream"] != (mode == "stream") ||
					body["reasoning_effort"] != "high" || body["temperature"] != 0.0 ||
					body["max_completion_tokens"] != 512.0 || body["max_tokens"] != nil {
					t.Errorf("unexpected request: %v", body)
				}
				if mode == "stream" {
					w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
					fmt.Fprint(w, ": keep-alive\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"he\"}}]}\n\n"+
						"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"llo\"},\"finish_reason\":\"stop\"}]}\n\n"+
						"data: {\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":2,\"prompt_tokens_details\":{\"cached_tokens\":3}}}\n\n")
					return
				}
				fmt.Fprint(w, "{\"choices\":[{\"message\":{\"content\":\"hello\"}}],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":2,\"prompt_tokens_details\":{\"cached_tokens\":3}}}")
			}))
			defer server.Close()
			provider := Provider{BaseURL: server.URL + "/v1", APIKey: "fixture-key", Model: "fixture"}
			cfg := ModelConfig{RequestMode: mode, Temperature: new(0.0), ReasoningEffort: "high", OutputTokenLimit: 4096, ProfileProvider: "custom", ConcurrencyLimit: 2}
			reply, err := RequestTextCompletion(t.Context(), server.Client(), "tenant-fixture", provider, cfg, []string{}, TextCompletionOptions{MaxTokens: 512})
			if err != nil || reply != (TextCompletion{Content: "hello", PromptTokens: 8, CompletionTokens: 2, CachedTokens: 3}) {
				t.Fatalf("completion = %+v, err = %v", reply, err)
			}
		})
	}
}

func TestTextCompletionKeepsSavedKeyOnEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Error("request followed a redirect carrying credentials")
			return
		}
		http.Redirect(w, r, "/other-service", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	provider := Provider{BaseURL: server.URL + "/v1", APIKey: "fixture-key", Model: "fixture"}
	if _, err := RequestTextCompletion(t.Context(), server.Client(), "tenant-fixture", provider, ModelConfig{}, nil, TextCompletionOptions{}); err == nil {
		t.Fatal("redirect should fail the request")
	}
}

func TestTextHTTPErrorRedactsModelKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, "<html><title>Service unavailable</title>fixture-key</html>")
	}))
	defer server.Close()
	provider := Provider{BaseURL: server.URL, APIKey: "fixture-key", Model: "fixture"}
	_, err := RequestTextCompletion(t.Context(), server.Client(), "tenant-fixture", provider, ModelConfig{}, nil, TextCompletionOptions{})
	var failure *TextHTTPError
	if !errors.As(err, &failure) || failure.Status != 503 || failure.ContentType != "text/html" ||
		strings.Contains(failure.Body, provider.APIKey) || !strings.Contains(failure.Body, "Service unavailable") {
		t.Fatalf("unexpected model HTTP error: %#v", failure)
	}
}

func TestTextProfileRequestConcurrency(t *testing.T) {
	var limiter textRequestLimiter
	profile := [2]string{"tenant", "custom"}
	release, err := limiter.acquire(t.Context(), profile, 1)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if second, err := limiter.acquire(ctx, profile, 1); err != context.DeadlineExceeded {
		if second != nil {
			second()
		}
		t.Fatalf("second request error = %v", err)
	}
	other, err := limiter.acquire(t.Context(), [2]string{"tenant", "deepseek"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	other()
	release()
	retry, err := limiter.acquire(t.Context(), profile, 1)
	if err != nil {
		t.Fatal(err)
	}
	retry()
	if len(limiter.pools) != 0 {
		t.Fatal("inactive request pools were retained")
	}
}
