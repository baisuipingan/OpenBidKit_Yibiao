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

func TestTextCompletionStreamEventBoundaries(t *testing.T) {
	const start = `{"choices":[{"index":0,"delta":{"content":"he"}}]}`
	const finish = `{"choices":[{"index":0,"delta":{"content":"llo"},"finish_reason":"stop"}]}`
	const usage = `{"usage":{"prompt_tokens":8,"completion_tokens":2}}`
	tests := []struct {
		name, stream string
		wantError    bool
	}{
		{"adjacent events", "data: " + start + "\r\ndata: " + finish + "\r\ndata: " + usage + "\r\ndata: [DONE]", false},
		{"multiline event", "data: {\ndata: " + start[1:] + "\n\ndata: " + finish + "\n\ndata: " + usage + "\n\n", false},
		{"malformed event", "data: " + start + "\ndata: {bad}\ndata: " + finish + "\n\n", true},
		{"truncated stream", "data: " + start + "\n\n", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reply, err := readTextCompletionStream(strings.NewReader(test.stream))
			if test.wantError {
				var streamError textStreamError
				if !errors.As(err, &streamError) || reply != (TextCompletion{}) {
					t.Fatalf("reply = %+v, error = %v", reply, err)
				}
			} else if err != nil || reply != (TextCompletion{Content: "hello", PromptTokens: 8, CompletionTokens: 2}) {
				t.Fatalf("reply = %+v, error = %v", reply, err)
			}
		})
	}
}

func TestTextTaskRetriesOnlyRecoverableStreamFailures(t *testing.T) {
	for _, test := range []struct {
		name       string
		data       string
		httpStatus int
		retry      bool
	}{
		{"malformed", "{bad}", 0, true},
		{"HTTP/2 stream reset", `{"error":{"code":"upstream_http2_stream_error","message":"Upstream HTTP/2 stream failed"}}`, 0, true},
		{"HTTP/2 stream error before response", `{"error":{"code":"upstream_http2_stream_error","message":"Upstream HTTP/2 stream failed"}}`, http.StatusBadGateway, true},
		{"temporary upstream outage", `{"error":{"type":"upstream_error","message":"Upstream service temporarily unavailable"}}`, 0, true},
		{"empty final answer", `{"choices":[{"index":0,"delta":{"reasoning_content":"analysis without final answer","content":" "},"finish_reason":"stop"}]}`, 0, true},
		{"temporary outage before response", `{"error":{"type":"upstream_error","message":"Upstream service temporarily unavailable"}}`, http.StatusBadGateway, true},
		{"upstream overloaded", `{"error":{"type":"upstream_error","message":"Upstream service overloaded, please retry later"}}`, http.StatusServiceUnavailable, true},
		{"upstream authentication failure", `{"error":{"type":"upstream_error","message":"Upstream authentication failed, please contact administrator"}}`, http.StatusBadGateway, false},
		{"upstream error", `{"error":{"message":"upstream error"}}`, 0, false},
		{"numeric provider error", `{"error":{"code":429,"message":"limit exceeded"}}`, 0, false},
		{"unauthenticated", `{"error":{"code":"invalid_api_key","message":"invalid key"}}`, http.StatusUnauthorized, false},
		{"unclassified bad gateway", `{"error":{"message":"upstream error"}}`, http.StatusBadGateway, false},
		{"oversized frame", strings.Repeat("x", 4<<20), 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			modes := make(chan bool, 3)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Stream bool `json:"stream"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Errorf("decode request: %v", err)
				}
				modes <- request.Stream
				if request.Stream {
					if test.httpStatus != 0 {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(test.httpStatus)
						fmt.Fprint(w, test.data)
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: %s\n\n", test.data)
					return
				}
				fmt.Fprint(w, `{"choices":[{"message":{"content":"recovered"}}]}`)
			}))
			defer server.Close()
			service := new(Service)
			result, err := service.RunTextTask(t.Context(), TextTaskSpec{
				Provider: Provider{BaseURL: server.URL, Model: "fixture", APIKey: "fixture-key"},
				Model:    ModelConfig{RequestMode: "stream"}, Prompt: "fixture", RetryWithoutStreaming: true,
			})
			if test.retry {
				if err != nil || result.Text != "recovered" || len(modes) != 2 || !<-modes || <-modes {
					t.Fatalf("expected stream followed by normal retry, result = %+v, error = %v", result, err)
				}
			} else if err == nil || len(modes) != 1 || !<-modes {
				t.Fatalf("expected surfaced provider error, got %v", err)
			}
		})
	}
}

func TestTextTaskReservesTimeForFallbackAfterStalledStream(t *testing.T) {
	modes := make(chan bool, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Stream bool }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode model request: %v", err)
			return
		}
		modes <- request.Stream
		if request.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": keep-alive\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"[]"}}]}`)
	}))
	defer server.Close()

	result, err := new(Service).RunTextTask(t.Context(), TextTaskSpec{
		Provider: Provider{BaseURL: server.URL, Model: "fixture", APIKey: "fixture-key"},
		Model:    ModelConfig{RequestMode: "stream"}, Prompt: "proofreading fixture",
		Timeout: 400 * time.Millisecond, RetryWithoutStreaming: true,
	})
	if err != nil || result.Text != "[]" || len(modes) != 2 || !<-modes || <-modes {
		t.Fatalf("expected stream followed by normal retry, result = %+v, error = %v", result, err)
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
