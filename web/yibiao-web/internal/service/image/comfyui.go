package image

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const comfyPollInterval = 2 * time.Second

type comfyClient struct {
	base string
	http *http.Client
}

type comfyImage struct {
	Filename  string `json:"filename"`
	Subfolder string `json:"subfolder"`
	Type      string `json:"type"`
}

type comfyHistory map[string]struct {
	Prompt  []json.RawMessage
	Outputs map[string]struct{ Images []comfyImage }
	Status  struct {
		State     string `json:"status_str"`
		Completed bool
		Messages  [][]json.RawMessage
	}
}

func (c comfyClient) request(ctx context.Context, method, path string, payload io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, payload)
	if err != nil {
		return nil, errors.New("ComfyUI 服务地址无效")
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("无法连接 ComfyUI 服务")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("ComfyUI 返回 HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maximumImageResponse+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maximumImageResponse {
		return nil, errors.New("ComfyUI 响应过大")
	}
	return data, nil
}

func (c comfyClient) workflow(ctx context.Context, manual string) (comfyWorkflow, error) {
	if manual != "" {
		workflow := parseComfyWorkflow([]byte(manual))
		if len(workflow) == 0 {
			return nil, errors.New("ComfyUI 工作流格式无效，请粘贴 Save (API Format) 导出的 JSON")
		}
		return workflow, nil
	}
	raw, err := c.request(ctx, http.MethodGet, "/history?max_items=50", nil)
	if err == nil {
		if workflow := latestComfyWorkflow(raw); workflow != nil {
			return workflow, nil
		}
	}
	raw, err = c.request(ctx, http.MethodGet, "/object_info", nil)
	if err == nil {
		if checkpoint := firstComfyCheckpoint(raw); checkpoint != "" {
			return comfyCheckpointWorkflow(checkpoint), nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errors.New("未找到 ComfyUI 文生图工作流。请在 ComfyUI 中运行一次文生图，或粘贴 API 格式的工作流")
}

// Preserve history order for older ComfyUI servers that omit timestamps.
func latestComfyWorkflow(raw []byte) comfyWorkflow {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil
	}
	var picked comfyWorkflow
	var latest int64
	for decoder.More() {
		if _, err := decoder.Token(); err != nil {
			return nil
		}
		var entry struct {
			Prompt []json.RawMessage
			Status struct {
				State    string `json:"status_str"`
				Messages [][]json.RawMessage
			}
		}
		if err := decoder.Decode(&entry); err != nil {
			return nil
		}
		if entry.Status.State != "success" {
			continue
		}
		timestamp := int64(0)
		for _, message := range entry.Status.Messages {
			if len(message) < 2 {
				continue
			}
			var event string
			if json.Unmarshal(message[0], &event) != nil || (event != "execution_start" && event != "execution_success") {
				continue
			}
			var detail struct{ Timestamp int64 }
			if json.Unmarshal(message[1], &detail) == nil {
				timestamp = max(timestamp, detail.Timestamp)
			}
		}
		if timestamp < latest {
			continue
		}
		for _, item := range entry.Prompt {
			workflow := parseComfyWorkflow(item)
			sampler, latent, _, encoders := workflow.nodes()
			if sampler != nil && latent != nil && len(encoders) != 0 {
				picked, latest = workflow, timestamp
				break
			}
		}
	}
	return picked
}

func firstComfyCheckpoint(raw []byte) string {
	var info struct {
		Loader struct {
			Input struct {
				Required struct {
					Checkpoints []json.RawMessage `json:"ckpt_name"`
				}
			}
		} `json:"CheckpointLoaderSimple"`
	}
	if json.Unmarshal(raw, &info) != nil || len(info.Loader.Input.Required.Checkpoints) == 0 {
		return ""
	}
	var names []any
	if json.Unmarshal(info.Loader.Input.Required.Checkpoints[0], &names) != nil {
		return ""
	}
	for _, name := range names {
		if checkpoint, ok := name.(string); ok && strings.TrimSpace(checkpoint) != "" {
			return checkpoint
		}
	}
	return ""
}

func (c comfyClient) generate(ctx context.Context, manual, prompt, size string, interval time.Duration) ([]byte, error) {
	workflow, err := c.workflow(ctx, manual)
	if err != nil {
		return nil, err
	}
	if err := workflow.prepare(prompt, size); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]comfyWorkflow{"prompt": workflow})
	if err != nil {
		return nil, err
	}
	// Submission is non-idempotent. Transient errors are retried only while polling.
	data, err := c.request(ctx, http.MethodPost, "/prompt", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("ComfyUI 任务提交失败: %w", err)
	}
	var submitted struct {
		ID string `json:"prompt_id"`
	}
	if json.Unmarshal(data, &submitted) != nil || submitted.ID == "" || submitted.ID == "." || submitted.ID == ".." {
		return nil, errors.New("ComfyUI 未返回有效任务 ID")
	}
	image, err := c.waitForImage(ctx, submitted.ID, interval)
	if err != nil {
		return nil, err
	}
	query := url.Values{"filename": {image.Filename}, "subfolder": {image.Subfolder}, "type": {image.Type}}
	if image.Type == "" {
		query.Set("type", "output")
	}
	data, err = c.request(ctx, http.MethodGet, "/view?"+query.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("ComfyUI 图片下载失败: %w", err)
	}
	return data, nil
}

func (c comfyClient) waitForImage(ctx context.Context, id string, interval time.Duration) (comfyImage, error) {
	for {
		data, err := c.request(ctx, http.MethodGet, "/history/"+url.PathEscape(id), nil)
		var history comfyHistory
		if err == nil && json.Unmarshal(data, &history) == nil {
			if entry, exists := history[id]; exists {
				switch {
				case entry.Status.State == "error":
					for _, message := range entry.Status.Messages {
						var event string
						if len(message) < 2 || json.Unmarshal(message[0], &event) != nil || event != "execution_error" {
							continue
						}
						var detail struct {
							Exception string `json:"exception_message"`
							Error     string
						}
						if json.Unmarshal(message[1], &detail) == nil {
							if description := strings.TrimSpace(detail.Exception + " " + detail.Error); description != "" {
								return comfyImage{}, fmt.Errorf("ComfyUI 节点执行失败: %.300s", description)
							}
						}
					}
					return comfyImage{}, errors.New("ComfyUI 任务执行失败")
				case entry.Status.Completed || entry.Status.State == "success":
					nodes := make([]string, 0, len(entry.Outputs))
					for node := range entry.Outputs {
						nodes = append(nodes, node)
					}
					sort.Strings(nodes)
					for _, node := range nodes {
						for _, image := range entry.Outputs[node].Images {
							if image.Filename != "" {
								return image, nil
							}
						}
					}
					return comfyImage{}, errors.New("ComfyUI 任务已完成但未输出图片，请检查 SaveImage 节点")
				}
			}
		}
		if err := ctx.Err(); err != nil {
			return comfyImage{}, err
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return comfyImage{}, ctx.Err()
		case <-timer.C:
		}
	}
}
