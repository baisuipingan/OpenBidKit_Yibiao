package image

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	stdimage "image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/patrick/yibiao-web/internal/service/settings"
)

func TestDesktopImageProtocols(t *testing.T) {
	var image bytes.Buffer
	if err := png.Encode(&image, stdimage.NewRGBA(stdimage.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(image.Bytes())
	for _, scenario := range []struct {
		name, provider, mode, model, size string
	}{
		{"official", "official", "stream", "IMAGE_GENERATION", "1024x1024"},
		{"volcengine", "volcengine", "stream", "seedream", "1024x1024"},
		{"agnes20", "agnes", "normal", "agnes-image-2.0-flash", "1024x768"},
		{"agnes21", "agnes", "normal", "agnes-image-2.1-flash", "3K"},
		{"google normal", "google-ai-studio", "normal", "gemini-image", "512"},
		{"google stream", "google-ai-studio", "stream", "gemini-image", "2K"},
		{"milorouter", "milorouter", "normal", "gpt-image-2", "auto"},
		{"jinlong", "jinlong", "normal", "gpt-image-2", "auto"},
		{"custom", "custom", "normal", "gpt-image-2", "auto"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const key = "fixture-key"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/artifact" {
					if r.Header.Get("Authorization") != "" || r.Header.Get("x-goog-api-key") != "" {
						t.Error("image download forwarded model credentials")
					}
					_, _ = w.Write(image.Bytes())
					return
				}
				var payload map[string]any
				if r.Method != http.MethodPost {
					t.Errorf("unexpected method %s", r.Method)
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("invalid payload: %v", err)
					w.WriteHeader(400)
					return
				}
				url := "http://" + r.Host + "/artifact"
				if scenario.provider == "google-ai-studio" {
					wantPath := "/v1/models/gemini-image:generateContent"
					if scenario.mode == "stream" {
						wantPath = "/v1/models/gemini-image:streamGenerateContent"
					}
					config, _ := payload["generationConfig"].(map[string]any)
					options, _ := config["imageConfig"].(map[string]any)
					if r.URL.Path != wantPath || r.Header.Get("x-goog-api-key") != key ||
						r.Header.Get("Authorization") != "" || options["imageSize"] != scenario.size {
						t.Errorf("unexpected Google request %s: %v", r.URL, payload)
					}
					if scenario.mode == "stream" && r.URL.Query().Get("alt") != "sse" {
						t.Error("missing Google SSE query")
					}
					reply := fmt.Sprintf("{\"candidates\":[{\"content\":{\"parts\":[{\"inlineData\":{\"data\":%q}}]}}]}", b64)
					if scenario.mode == "stream" {
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprintf(w, "data: %s\n\n", reply)
					} else {
						fmt.Fprint(w, reply)
					}
					return
				}
				if r.URL.Path != "/v1/images/generations" || r.Header.Get("Authorization") != "Bearer "+key ||
					payload["model"] != scenario.model || payload["prompt"] != "fixture prompt" || payload["size"] != scenario.size ||
					(payload["stream"] == true) != (scenario.mode == "stream") {
					t.Errorf("unexpected image request %s: %v", r.URL, payload)
				}
				switch scenario.provider {
				case "official":
					if payload["response_format"] != nil {
						t.Error("unexpected response format for official image service")
					}
				case "volcengine":
					if payload["watermark"] != true || payload["response_format"] != "url" {
						t.Error("Volcengine watermark or format was lost")
					}
				case "milorouter":
					if payload["response_format"] != "url" {
						t.Error("unexpected MiloRouter image format")
					}
				case "agnes":
					extra, _ := payload["extra_body"].(map[string]any)
					if extra["response_format"] != "url" || payload["response_format"] != nil ||
						(scenario.name == "agnes21" && payload["ratio"] != "16:9") ||
						(scenario.name == "agnes20" && payload["ratio"] != nil) {
						t.Errorf("unexpected Agnes fields: %v", payload)
					}
				case "custom", "jinlong":
					if payload["response_format"] != "b64_json" {
						t.Error("existing image format preference changed")
					}
					fmt.Fprintf(w, "{\"data\":[{\"b64_json\":%q}]}", b64)
					return
				}
				if scenario.mode == "stream" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: {\"type\":\"image_generation.partial_succeeded\",\"url\":%q}\n\n", url)
					fmt.Fprint(w, "data: {\"type\":\"image_generation.completed\"}\n\ndata: [DONE]\n\n")
					return
				}
				fmt.Fprintf(w, "{\"data\":[{\"url\":%q}]}", url)
			}))
			defer server.Close()
			model := settings.ImageModel{
				Provider: scenario.provider, BaseURL: server.URL + "/v1", Model: scenario.model, APIKey: key,
				Size: scenario.size, Ratio: "16:9", Watermark: true, RequestMode: scenario.mode,
			}
			data, err := GenerateConfiguredImage(t.Context(), "fixture-tenant", model, "fixture prompt", "")
			if err != nil || !bytes.Equal(data, image.Bytes()) {
				t.Fatalf("unexpected image response: %v", err)
			}
		})
	}
}

func TestImageModelRequestLimit(t *testing.T) {
	key := imageRequestKey{"image-limit-fixture", "custom"}
	release, err := acquireImageRequest(t.Context(), key, 1)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if next, err := acquireImageRequest(ctx, key, 1); err != context.DeadlineExceeded {
		if next != nil {
			next()
		}
		t.Fatalf("queued image request did not respect cancellation: %v", err)
	}
	release()
	next, err := acquireImageRequest(t.Context(), key, 1)
	if err != nil {
		t.Fatal(err)
	}
	next()
}

func TestImageModelErrorsHideCredentials(t *testing.T) {
	const key = "fixture-error-key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, "{\"error\":{\"message\":\"invalid key %s\"}}", key)
	}))
	defer server.Close()
	_, err := GenerateConfiguredImage(t.Context(), "fixture-tenant", settings.ImageModel{
		Provider: "google-ai-studio", BaseURL: server.URL, Model: "fixture-image", APIKey: key, Size: "1K",
	}, "fixture prompt", "")
	if err == nil || strings.Contains(err.Error(), key) {
		t.Fatal("model failure did not implement key redaction")
	}
}
