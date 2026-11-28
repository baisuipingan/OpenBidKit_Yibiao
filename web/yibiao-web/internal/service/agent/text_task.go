package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// TextTaskSpec 是一次纯文本分析任务。
//
// 与 TaskSpec 的区别：
//   - 不创建 sidecar 会话，不需要工作区
//   - 不走 Agent 工具循环，单次请求单次响应
//   - 适合分类、抽取、比对这类确定性任务
//
// 为什么需要它：
//
//	一致性检查要读全文再输出 JSON，用 Agent 反而增加不确定性和延迟。
//	直接调 chat/completions 更可控、更便宜、更快。
type TextTaskSpec struct {
	TenantID  string
	ProjectID string
	Provider  Provider
	Model     ModelConfig
	// Prompt 用户消息
	Prompt       string
	ImageDataURL string
	// System 系统消息（可选）
	System string
	// Messages supplies a full conversation when a revision needs a prior model reply.
	Messages []TextMessage
	// Timeout 超时
	Timeout time.Duration
	// Temperature 温度（抽取类任务建议 0）
	Temperature *float64
	// MaxTokens 输出上限
	MaxTokens int
	// RetryWithoutStreaming retries one malformed or incomplete stream as a normal response.
	RetryWithoutStreaming bool
}

type TextMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// TextTaskResult 是分析结果。
type TextTaskResult struct {
	// Text 模型返回的文本
	Text string
	// 文本模型返回的用量
	PromptTokens     int
	CompletionTokens int
	CachedTokens     int
	// DurationMs 耗时
	DurationMs int64
}

// RunTextTask 执行一次纯文本分析。
//
// 直接调 OpenAI 兼容的 /chat/completions，不走 sidecar。
func (s *Service) RunTextTask(ctx context.Context, spec TextTaskSpec) (*TextTaskResult, error) {
	if spec.Provider.BaseURL == "" || spec.Provider.APIKey == "" {
		return nil, fmt.Errorf("未配置模型服务，请联系工作区管理员配置 API Key")
	}
	if strings.TrimSpace(spec.Prompt) == "" && len(spec.Messages) == 0 {
		return nil, fmt.Errorf("缺少提示词")
	}

	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()

	// 构造消息
	var messages any = spec.Messages
	if len(spec.Messages) == 0 {
		chat := make([]map[string]any, 0, 2)
		if spec.System != "" {
			chat = append(chat, map[string]any{"role": "system", "content": spec.System})
		}
		var userContent any = spec.Prompt
		if spec.ImageDataURL != "" {
			userContent = []map[string]any{
				{"type": "text", "text": spec.Prompt},
				{"type": "image_url", "image_url": map[string]string{"url": spec.ImageDataURL}},
			}
		}
		messages = append(chat, map[string]any{"role": "user", "content": userContent})
	}

	temperature := spec.Temperature
	if temperature == nil && !spec.Model.ProfileConfigured {
		// Older callers with no saved profile retain deterministic extraction.
		zero := 0.0
		temperature = &zero
	}
	client := &http.Client{Timeout: timeout}
	options := TextCompletionOptions{Temperature: temperature, MaxTokens: spec.MaxTokens}
	reply, err := RequestTextCompletion(reqCtx, client, spec.TenantID, spec.Provider, spec.Model, messages, options)
	var streamErr textStreamError
	if spec.RetryWithoutStreaming && reqCtx.Err() == nil && errors.As(err, &streamErr) {
		model := spec.Model
		model.RequestMode = "normal"
		reply, err = RequestTextCompletion(reqCtx, client, spec.TenantID, spec.Provider, model, messages, options)
		if err != nil {
			return nil, fmt.Errorf("%v，已用普通请求重试一次：%w", streamErr, err)
		}
	}
	if err != nil {
		return nil, err
	}
	if s.recordTextUsage != nil {
		s.recordTextUsage(reqCtx, spec.TenantID, spec.Provider.Model, reply.PromptTokens, reply.CompletionTokens, reply.CachedTokens)
	}
	return &TextTaskResult{
		Text: reply.Content, PromptTokens: reply.PromptTokens, CompletionTokens: reply.CompletionTokens,
		CachedTokens: reply.CachedTokens, DurationMs: time.Since(start).Milliseconds(),
	}, nil
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
