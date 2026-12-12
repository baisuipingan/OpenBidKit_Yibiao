package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"
)

// TextCompletionOptions supplies per-request overrides for the saved model profile.
type TextCompletionOptions struct {
	Temperature    *float64
	MaxTokens      int
	ResponseFormat map[string]string
}

// TextCompletion is the combined answer for a normal or streamed provider reply.
type TextCompletion struct {
	Content          string
	PromptTokens     int
	CompletionTokens int
	CachedTokens     int
}

// TextHTTPError holds a bounded upstream error for the browser's diagnostics.
type TextHTTPError struct {
	Status      int       `json:"status"`
	ContentType string    `json:"contentType"`
	Body        string    `json:"body"`
	Source      string    `json:"source"`
	CreatedAt   time.Time `json:"createdAt"`
}

func (e *TextHTTPError) Error() string {
	if e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden {
		return fmt.Sprintf("API Key 无效或已过期（HTTP %d）", e.Status)
	}
	if e.ContentType == "text/html" || e.ContentType == "application/xhtml+xml" {
		return fmt.Sprintf("文本模型服务返回 HTTP %d 错误，请查看错误详情", e.Status)
	}
	return fmt.Sprintf("模型返回 HTTP %d: %s", e.Status, truncateStr(strings.TrimSpace(e.Body), 300))
}

type chatChoice struct {
	Index        int
	FinishReason string `json:"finish_reason"`
	Message      struct{ Content string }
	Delta        struct{ Content string }
}

type chatReply struct {
	Choices []chatChoice
	Usage   struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		PromptDetails    struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	}
	Error *textModelError
}

type textModelError struct {
	Message string          `json:"message"`
	Code    json.RawMessage `json:"code"`
	Type    string          `json:"type"`
}

func (e *textModelError) Error() string {
	if e.Message != "" {
		return "模型返回错误: " + truncateStr(e.Message, 300)
	}
	return "模型返回错误"
}

type textStreamError string

func (e textStreamError) Error() string { return string(e) }

func canRetryTextStream(err error) bool {
	var streamErr textStreamError
	if errors.As(err, &streamErr) {
		return true
	}
	var modelErr *textModelError
	var httpErr *TextHTTPError
	switch {
	case errors.As(err, &modelErr):
	case errors.As(err, &httpErr) && isTextGatewayError(httpErr.Status):
		var response chatReply
		if json.Unmarshal([]byte(httpErr.Body), &response) != nil {
			return false
		}
		modelErr = response.Error
	}
	if modelErr == nil {
		return false
	}
	if modelErr.Type == "upstream_error" {
		switch strings.TrimSpace(modelErr.Message) {
		case "Upstream service temporarily unavailable", "Upstream service overloaded, please retry later":
			return true
		}
	}
	var code string
	if json.Unmarshal(modelErr.Code, &code) != nil {
		return false
	}
	switch code {
	case "upstream_http2_stream_error", "upstream_stream_read_error", "upstream_stream_truncated":
		return true
	default:
		return false
	}
}

func isTextGatewayError(status int) bool {
	switch status {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// RequestTextCompletion sends a direct OpenAI-compatible request and accumulates streamed text.
func RequestTextCompletion(ctx context.Context, client *http.Client, tenantID string, provider Provider, cfg ModelConfig, messages any, opts TextCompletionOptions) (TextCompletion, error) {
	if provider.BaseURL == "" || provider.APIKey == "" || provider.Model == "" {
		return TextCompletion{}, errors.New("请联系工作区管理员配置文本模型服务地址、API Key 和模型名称")
	}
	release, err := directTextRequests.acquire(ctx, [2]string{tenantID, cfg.ProfileProvider}, cfg.ConcurrencyLimit)
	if err != nil {
		return TextCompletion{}, err
	}
	defer release()

	payload := map[string]any{
		"model": provider.Model, "messages": messages, "stream": cfg.RequestMode == "stream",
	}
	temperature := opts.Temperature
	if temperature == nil {
		temperature = cfg.Temperature
	}
	if temperature != nil {
		payload["temperature"] = *temperature
	}
	if cfg.ReasoningEffort != "" {
		payload["reasoning_effort"] = cfg.ReasoningEffort
	}
	limit := opts.MaxTokens
	if limit <= 0 {
		limit = cfg.OutputTokenLimit
	}
	if limit > 0 {
		field := "max_tokens"
		if cfg.OutputTokenLimit > 0 {
			field = "max_completion_tokens"
		}
		payload[field] = limit
	}
	if len(opts.ResponseFormat) > 0 {
		payload["response_format"] = opts.ResponseFormat
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return TextCompletion{}, err
	}
	endpoint := strings.TrimRight(provider.BaseURL, "/")
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return TextCompletion{}, errors.New("无法构造文本模型请求，请检查服务地址")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+provider.APIKey)
	if cfg.RequestMode == "stream" {
		request.Header.Set("Accept", "text/event-stream")
	}
	// Text profile keys are tied to their configured endpoint. A redirected
	// request could send the key or prompt to a different service.
	withoutRedirect := *client
	withoutRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := withoutRedirect.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return TextCompletion{}, ctx.Err()
		}
		return TextCompletion{}, errors.New("无法连接文本模型服务")
	}
	defer response.Body.Close()
	status := response.StatusCode
	if status != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 32<<10))
		contentType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
		return TextCompletion{}, &TextHTTPError{
			Status: status, ContentType: contentType, Source: "text-model", CreatedAt: time.Now().UTC(),
			Body: strings.ReplaceAll(string(raw), provider.APIKey, "（已隐藏）"),
		}
	}
	if cfg.RequestMode == "stream" && strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream") {
		return readTextCompletionStream(response.Body)
	}
	// Some OpenAI-compatible endpoints return JSON even when stream is set.
	var reply chatReply
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<20)).Decode(&reply); err != nil {
		if errors.Is(err, io.EOF) {
			return TextCompletion{}, errEmptyTextCompletion
		}
		return TextCompletion{}, errors.New("模型响应格式异常")
	}
	if reply.Error != nil && (reply.Error.Message != "" || len(reply.Error.Code) > 0) {
		return TextCompletion{}, reply.Error
	}
	if len(reply.Choices) == 0 {
		return TextCompletion{}, errEmptyTextCompletion
	}
	return TextCompletion{
		Content: reply.Choices[0].Message.Content, PromptTokens: reply.Usage.PromptTokens,
		CompletionTokens: reply.Usage.CompletionTokens, CachedTokens: reply.Usage.PromptDetails.CachedTokens,
	}, nil
}

func readTextCompletionStream(input io.Reader) (TextCompletion, error) {
	var result TextCompletion
	var combined, event strings.Builder
	var receivedChoice, finished bool
	handle := func() (bool, error) {
		data := event.String()
		event.Reset()
		if strings.TrimSpace(data) == "" {
			return false, nil
		}
		return consumeTextEvent(data, func(reply chatReply) error {
			if reply.Error != nil && (reply.Error.Message != "" || len(reply.Error.Code) > 0) {
				return reply.Error
			}
			if reply.Usage.PromptTokens != 0 || reply.Usage.CompletionTokens != 0 || reply.Usage.PromptDetails.CachedTokens != 0 {
				result.PromptTokens, result.CompletionTokens = reply.Usage.PromptTokens, reply.Usage.CompletionTokens
				result.CachedTokens = reply.Usage.PromptDetails.CachedTokens
			}
			for _, choice := range reply.Choices {
				if choice.Index == 0 {
					receivedChoice = true
					combined.WriteString(choice.Delta.Content)
					finished = finished || choice.FinishReason != ""
				}
			}
			return nil
		})
	}
	scanner := bufio.NewScanner(io.LimitReader(input, 64<<20))
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			done, err := handle()
			if err != nil {
				return TextCompletion{}, err
			}
			if done {
				finished = true
				break
			}
			continue
		}
		if data, ok := strings.CutPrefix(line, "data:"); ok {
			if event.Len() > 0 {
				event.WriteByte('\n')
			}
			event.WriteString(strings.TrimPrefix(data, " "))
			if event.Len() > 4<<20 {
				return TextCompletion{}, errors.New("模型事件过大")
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return TextCompletion{}, errors.New("模型事件过大")
		}
		return TextCompletion{}, textStreamError("无法读取模型事件流")
	}
	done, err := handle()
	if err != nil {
		return TextCompletion{}, err
	}
	if !receivedChoice || !(finished || done) {
		return TextCompletion{}, textStreamError("模型未返回完整事件流")
	}
	result.Content = combined.String()
	return result, nil
}

func consumeTextEvent(data string, consume func(chatReply) error) (bool, error) {
	if strings.TrimSpace(data) == "[DONE]" {
		return true, nil
	}
	var reply chatReply
	err := json.Unmarshal([]byte(data), &reply)
	if err == nil {
		return false, consume(reply)
	}
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) || !strings.Contains(data, "\n") {
		return false, textStreamError("模型事件流格式异常")
	}

	// Some compatible gateways omit the blank line between complete data events.
	lines := strings.Split(data, "\n")
	done := strings.TrimSpace(lines[len(lines)-1]) == "[DONE]"
	if done {
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
		var reply chatReply
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			return false, textStreamError("模型事件流格式异常")
		}
		if err := consume(reply); err != nil {
			return false, err
		}
	}
	return done, nil
}

var directTextRequests textRequestLimiter

type textRequestLimiter struct {
	mu    sync.Mutex
	pools map[[2]string]*textRequestPool
}
type textRequestPool struct {
	active  int
	waiting int
	change  chan struct{}
}

func (l *textRequestLimiter) acquire(ctx context.Context, key [2]string, limit int) (func(), error) {
	if key[0] == "" || key[1] == "" || limit <= 0 {
		return func() {}, nil
	}
	l.mu.Lock()
	if l.pools == nil {
		l.pools = make(map[[2]string]*textRequestPool)
	}
	pool := l.pools[key]
	if pool == nil {
		pool = &textRequestPool{change: make(chan struct{})}
		l.pools[key] = pool
	}
	for pool.active >= limit {
		pool.waiting++
		change := pool.change
		l.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-change:
		}
		l.mu.Lock()
		pool.waiting--
		if err := ctx.Err(); err != nil {
			if pool.active == 0 && pool.waiting == 0 {
				delete(l.pools, key)
			}
			l.mu.Unlock()
			return nil, err
		}
	}
	pool.active++
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		pool.active--
		close(pool.change)
		if pool.active == 0 && pool.waiting == 0 {
			delete(l.pools, key)
		} else {
			pool.change = make(chan struct{})
		}
	}, nil
}
