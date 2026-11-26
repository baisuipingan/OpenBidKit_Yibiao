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
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

const diagnosticTool = "diagnostic_echo"
const diagnosticOutput = "self-check-output.txt"

func ProbeTextModel(ctx context.Context, provider Provider, stream bool) error {
	base, err := url.Parse(provider.BaseURL)
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") {
		return errors.New("模型 Base URL 无效")
	}
	base.Path = strings.TrimRight(base.Path, "/")
	if !strings.HasSuffix(base.Path, "/chat/completions") {
		base.Path += "/chat/completions"
	}
	body, err := json.Marshal(map[string]any{
		"model":    provider.Model,
		"messages": []map[string]string{{"role": "user", "content": "这是标书工作台连接自检。请仅回复 PONG。"}},
		"stream":   stream, "max_tokens": 128,
	})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base.String(), bytes.NewReader(body))
	if err != nil {
		return errors.New("无法构造模型请求，请检查 Base URL")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+provider.APIKey)
	if stream {
		request.Header.Set("Accept", "text/event-stream")
	}
	client := *http.DefaultClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return diagnosticContextError(ctx, "无法连接模型接口，请检查地址、网络与 TLS")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("模型返回 HTTP %d", response.StatusCode)
	}
	if stream {
		contentType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
		if contentType != "text/event-stream" {
			return errors.New("模型未返回 SSE 事件流")
		}
		return checkModelStream(ctx, response.Body)
	}

	var reply struct {
		Error   json.RawMessage `json:"error"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<19)).Decode(&reply); err != nil {
		return diagnosticContextError(ctx, "模型普通响应不是有效的 Chat Completions JSON")
	}
	if len(reply.Error) > 0 && string(reply.Error) != "null" {
		return errors.New("模型普通响应包含错误对象")
	}
	if len(reply.Choices) == 0 || strings.TrimSpace(reply.Choices[0].Message.Content) == "" {
		return errors.New("模型普通响应没有文本")
	}
	return nil
}

func checkModelStream(ctx context.Context, body io.Reader) error {
	scanner := bufio.NewScanner(io.LimitReader(body, 1<<19))
	scanner.Buffer(make([]byte, 4096), 1<<17)
	hasText, finished := false, false
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			finished = true
			break
		}
		if data == "" {
			continue
		}
		var chunk struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return errors.New("模型事件流包含无效 JSON")
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return errors.New("模型事件流返回错误对象")
		}
		for _, choice := range chunk.Choices {
			hasText = hasText || strings.TrimSpace(choice.Delta.Content) != ""
			finished = finished || choice.FinishReason != ""
		}
	}
	if err := scanner.Err(); err != nil {
		return diagnosticContextError(ctx, "读取模型事件流失败或响应超出自检上限")
	}
	if !hasText {
		return errors.New("模型事件流没有文本增量")
	}
	if !finished {
		return errors.New("模型事件流在完成前断开")
	}
	return nil
}

func diagnosticContextError(ctx context.Context, message string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New(message)
}

// CheckDiagnosticTool starts a Pi session with one local tool and compares the
// file it creates with the value supplied to that session.
func (s *Service) CheckDiagnosticTool(ctx context.Context, provider Provider, onToolPassed func()) error {
	dir, err := os.MkdirTemp(s.ws.Root(), "self-check-")
	if err != nil {
		return errors.New("无法创建自检工作区，请检查服务端临时目录权限")
	}
	defer os.RemoveAll(dir)

	taskID := uuid.NewString()
	value := "YB-PI-" + strings.ReplaceAll(taskID, "-", "")
	session, err := s.client.CreateSession(ctx, CreateSessionRequest{
		WorkspaceDir: dir, Provider: provider, DiagnosticValue: value,
	})
	if err != nil {
		return diagnosticContextError(ctx, "无法创建 Pi 自检会话，请检查 Agent sidecar 版本和工作区权限")
	}
	if session.SessionID == "" {
		return errors.New("Pi sidecar 没有返回自检会话")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.client.Delete(cleanup, session.SessionID)
	}()
	tools := session.Snapshot.ActiveTools
	if len(tools) != 1 || tools[0] != diagnosticTool {
		return errors.New("Pi sidecar 未加载受控自检工具，请检查 API 和 Agent sidecar 版本")
	}

	run, err := s.client.Run(ctx, session.SessionID, RunRequest{
		TaskID: taskID,
		Stages: []Stage{{
			ID: "check-tool", Tools: []string{diagnosticTool}, MaxRetries: 1,
			Prompt: "请调用 diagnostic_echo 工具一次，将 value 精确设置为 " + value + "。工具调用成功后结束。",
		}},
		TimeoutMs: 25000,
	})
	if err != nil {
		return diagnosticContextError(ctx, "Pi sidecar 未能启动自检任务")
	}
	if !run.Started {
		return errors.New("Pi sidecar 未接受自检任务")
	}

	eventCtx, stop := context.WithCancel(ctx)
	defer stop()
	var sawTool, ended, succeeded bool
	err = s.client.StreamEvents(eventCtx, session.SessionID, func(message json.RawMessage) {
		var event struct {
			Type     string `json:"type"`
			ToolName string `json:"toolName"`
			IsError  bool   `json:"isError"`
			Status   string `json:"status"`
		}
		if json.Unmarshal(message, &event) != nil {
			return
		}
		switch event.Type {
		case "tool_end":
			if event.ToolName == diagnosticTool && !event.IsError {
				sawTool = true
			}
		case "task_end":
			ended, succeeded = true, event.Status == "success"
			stop()
		}
	})
	if !ended {
		if err != nil {
			return diagnosticContextError(ctx, "读取 Pi 自检事件流失败")
		}
		return diagnosticContextError(ctx, "Pi 事件流在自检完成前断开")
	}
	if !succeeded {
		return errors.New("Pi 自检任务未完成，请检查模型流式工具调用与 sidecar 运行状态")
	}
	if !sawTool {
		return errors.New("模型未成功调用 diagnostic_echo 工具")
	}
	onToolPassed()

	root, err := os.OpenRoot(dir)
	if err != nil {
		return errors.New("无法读取自检工作区")
	}
	defer root.Close()
	output, err := root.Open(diagnosticOutput)
	if err != nil {
		return errors.New("没有找到工具产物，请检查 API 和 Agent 的共享工作区")
	}
	defer output.Close()
	raw, err := io.ReadAll(io.LimitReader(output, 1024))
	if err != nil || strings.TrimSpace(string(raw)) != value {
		return errors.New("工具产物内容与本次自检值不一致")
	}
	return nil
}
