package image

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/patrick/yibiao-web/internal/service/settings"
)

const maximumImageResponse = 32 << 20

type imageRequestKey struct {
	tenant, provider string
}

type imageRequestState struct {
	active   int
	released chan struct{}
}

var imageRequestQueue = struct {
	sync.Mutex
	pools map[imageRequestKey]*imageRequestState
}{pools: make(map[imageRequestKey]*imageRequestState)}

func acquireImageRequest(ctx context.Context, key imageRequestKey, limit int) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		imageRequestQueue.Lock()
		pool := imageRequestQueue.pools[key]
		if pool == nil {
			pool = &imageRequestState{released: make(chan struct{})}
			imageRequestQueue.pools[key] = pool
		}
		if pool.active < max(limit, 1) {
			pool.active++
			imageRequestQueue.Unlock()
			return func() {
				imageRequestQueue.Lock()
				defer imageRequestQueue.Unlock()
				pool.active--
				close(pool.released)
				if pool.active == 0 {
					delete(imageRequestQueue.pools, key)
				} else {
					pool.released = make(chan struct{})
				}
			}, nil
		}
		released := pool.released
		imageRequestQueue.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-released:
		}
	}
}

// GenerateConfiguredImage uses the saved provider protocol for both settings tests and generated figures.
func GenerateConfiguredImage(ctx context.Context, tenantID string, model settings.ImageModel, prompt, size string) ([]byte, error) {
	if err := model.Validate(); err != nil {
		return nil, err
	}
	release, err := acquireImageRequest(ctx, imageRequestKey{tenantID, model.Provider}, model.ConcurrencyLimit)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	generator := NewAIGenerator(model.BaseURL, model.APIKey, model.Model, model.Provider)
	if size == "" {
		size = model.Size
	}
	if size == "" {
		size = "1024x1024"
	}
	if model.Provider == "comfyui" {
		client := *generator.client
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return (comfyClient{base: generator.baseURL, http: &client}).generate(ctx, model.Workflow, prompt, size, comfyPollInterval)
	}
	return generator.generateProviderImage(ctx, model, prompt, size)
}

func (g *AIGenerator) generateProviderImage(ctx context.Context, model settings.ImageModel, prompt, size string) ([]byte, error) {
	google := model.Provider == "google-ai-studio"
	stream := model.RequestMode == "stream"
	endpoint := g.baseURL
	if !strings.HasSuffix(endpoint, "/images/generations") {
		endpoint += "/images/generations"
	}
	payload := map[string]any{"model": model.Model, "prompt": prompt, "size": size, "n": 1}
	switch model.Provider {
	case "official":
		stream = true
		payload["model"] = "IMAGE_GENERATION"
	case "milorouter":
		stream = false
		payload["response_format"] = "url"
	case "volcengine":
		payload["response_format"], payload["watermark"] = "url", model.Watermark
	case "agnes":
		stream = false
		delete(payload, "n")
		if size == "auto" {
			return nil, errors.New("Agnes 生图需要指定具体尺寸")
		}
		switch model.Model {
		case "agnes-image-2.0-flash":
			if !slices.Contains([]string{"1024x768", "1024x1024", "768x1024"}, size) {
				return nil, badImageSize()
			}
		case "agnes-image-2.1-flash":
			if !slices.Contains([]string{"1K", "2K", "3K", "4K"}, size) {
				return nil, badImageSize()
			}
			ratio := model.Ratio
			if ratio == "" {
				ratio = "1:1"
			}
			payload["ratio"] = ratio
		}
		payload["extra_body"] = map[string]string{"response_format": "url"}
	case "google-ai-studio":
		if !slices.Contains([]string{"512", "1K", "2K", "4K"}, size) {
			return nil, badImageSize()
		}
		action := "generateContent"
		if stream {
			action = "streamGenerateContent?alt=sse"
		}
		modelID := strings.TrimPrefix(model.Model, "models/")
		endpoint = g.baseURL + "/models/" + url.PathEscape(modelID) + ":" + action
		payload = map[string]any{
			"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]string{"text": prompt}}}},
			"generationConfig": map[string]any{
				"responseModalities": []string{"TEXT", "IMAGE"},
				"imageConfig":        map[string]string{"imageSize": size},
			},
		}
	case "jinlong":
		payload["response_format"] = "b64_json"
	default:
		payload["response_format"] = "b64_json"
		if stream {
			payload["response_format"] = "url"
		}
	}
	if stream && !google {
		payload["stream"] = true
	}
	post := func() (*http.Response, error) {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
		if err != nil {
			return nil, errors.New("无效的生图服务地址")
		}
		req.Header.Set("Content-Type", "application/json")
		if google {
			req.Header.Set("x-goog-api-key", g.apiKey)
		} else {
			req.Header.Set("Authorization", "Bearer "+g.apiKey)
		}
		client := *g.client
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("连接生图服务失败")
		}
		return resp, nil
	}
	resp, err := post()
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if err != nil {
			return nil, err
		}
		if (resp.StatusCode == 400 || resp.StatusCode == 422) && payload["response_format"] != nil &&
			strings.Contains(strings.ToLower(string(raw)), "response_format") {
			_ = resp.Body.Close()
			delete(payload, "response_format")
			resp, err = post()
			if err != nil {
				return nil, err
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				return nil, g.responseError(resp.StatusCode, raw)
			}
		} else {
			return nil, g.responseError(resp.StatusCode, raw)
		}
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return g.readImageStream(ctx, resp.Body, google)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maximumImageResponse+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maximumImageResponse {
		return nil, errors.New("生图响应过大")
	}
	if google {
		data, err := decodeGoogleImage(raw)
		if err == nil && len(data) == 0 {
			err = errors.New("Google AI Studio 未返回图片")
		}
		return data, err
	}
	return g.parseImageResponse(ctx, raw)
}

func badImageSize() error {
	return &imageResponseError{status: http.StatusBadRequest, detail: "当前生图模型不支持所选图片尺寸 (size)"}
}

func decodeGoogleImage(raw []byte) ([]byte, error) {
	type inlineImage struct {
		Data string `json:"data"`
	}
	var reply struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					InlineData inlineImage `json:"inlineData"`
					SnakeData  inlineImage `json:"inline_data"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, err
	}
	for _, candidate := range reply.Candidates {
		for _, part := range candidate.Content.Parts {
			for _, image := range []inlineImage{part.InlineData, part.SnakeData} {
				if image.Data != "" {
					return base64.StdEncoding.DecodeString(image.Data)
				}
			}
		}
	}
	return nil, nil
}

type streamImage struct {
	URL string `json:"url"`
	B64 string `json:"b64_json"`
}

func (g *AIGenerator) readImageStream(ctx context.Context, body io.Reader, google bool) ([]byte, error) {
	var result []byte
	var selected streamImage
	var providerError string
	var event strings.Builder
	consume := func(raw string) error {
		if google {
			data, err := decodeGoogleImage([]byte(raw))
			if len(data) > 0 && len(result) == 0 {
				result = data
			}
			return err
		}
		var value struct {
			streamImage
			Type  string        `json:"type"`
			Data  []streamImage `json:"data"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			return err
		}
		if value.Error.Message != "" {
			providerError = strings.ReplaceAll(value.Error.Message, g.apiKey, "（已隐藏）")
		}
		if value.Type == "image_generation.partial_failed" {
			return nil
		}
		for _, candidate := range append(value.Data, value.streamImage) {
			if candidate.URL != "" || candidate.B64 != "" {
				if selected == (streamImage{}) || value.Type == "image_generation.completed" {
					selected = candidate
				}
				break
			}
		}
		return nil
	}
	limited := &io.LimitedReader{R: body, N: maximumImageResponse + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 64<<10), maximumImageResponse)
	for scanner.Scan() {
		line := scanner.Text()
		if line != "" {
			if data, ok := strings.CutPrefix(line, "data:"); ok {
				if event.Len() > 0 {
					event.WriteByte('\n')
				}
				event.WriteString(strings.TrimPrefix(data, " "))
			}
			continue
		}
		data := event.String()
		event.Reset()
		if data == "[DONE]" {
			break
		}
		if data != "" {
			if err := consume(data); err != nil {
				return nil, errors.New("生图流式响应格式异常")
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if limited.N == 0 {
		return nil, errors.New("生图流式响应过大")
	}
	if event.Len() > 0 && event.String() != "[DONE]" {
		if err := consume(event.String()); err != nil {
			return nil, errors.New("生图流式响应格式异常")
		}
	}
	if len(result) > 0 {
		return result, nil
	}
	if selected != (streamImage{}) {
		raw, _ := json.Marshal(map[string]any{"data": []streamImage{selected}})
		return g.parseImageResponse(ctx, raw)
	}
	if providerError != "" {
		return nil, g.responseError(http.StatusBadGateway, []byte(providerError))
	}
	return nil, fmt.Errorf("生图流式响应未返回图片")
}
