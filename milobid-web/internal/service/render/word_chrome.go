package render

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// WordChrome holds PNG decorations and the shared Word page and text geometry.
type WordChrome struct {
	Assets    map[string]any `json:"assets"`
	HeaderPNG []byte         `json:"headerPNG"`
	FooterPNG []byte         `json:"footerPNG"`
}

func (c *Client) WordChrome(ctx context.Context, page json.RawMessage) (*WordChrome, error) {
	body, err := json.Marshal(struct {
		Page json.RawMessage `json:"page"`
	}{page})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/render/word-chrome", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.internalToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.internalToken)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var result struct {
		OK    bool `json:"ok"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Data *WordChrome `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("读取页眉页脚渲染结果失败（HTTP %d）：%w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || !result.OK || result.Data == nil || result.Data.Assets == nil {
		if result.Error != nil && result.Error.Message != "" {
			return nil, fmt.Errorf("渲染页眉页脚失败：%s", result.Error.Message)
		}
		return nil, fmt.Errorf("渲染页眉页脚失败（HTTP %d）", resp.StatusCode)
	}
	return result.Data, nil
}
