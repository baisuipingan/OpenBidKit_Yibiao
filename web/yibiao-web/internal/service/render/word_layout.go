package render

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

type WordLayoutSource struct {
	Name       string `json:"name"`
	SectionID  string `json:"section_id"`
	BlockIndex int    `json:"block_index"`
	Image      bool   `json:"image,omitempty"`
	Heading    int    `json:"heading,omitempty"`
	Text       string `json:"text,omitempty"`
}

type WordLayoutGap struct {
	SectionID      string  `json:"section_id"`
	BlockIndex     int     `json:"block_index"`
	Page           int     `json:"page"`
	Column         int     `json:"column"`
	GapCM          float64 `json:"gap_cm"`
	SuggestedWords int     `json:"suggested_words"`
	PrecedingText  string  `json:"preceding_text,omitempty"`
}

func (c *Client) WordLayout(ctx context.Context, docx []byte, sources []WordLayoutSource, twoColumn bool) ([]WordLayoutGap, error) {
	data, err := json.Marshal(struct {
		Docx      []byte             `json:"docx"`
		Sources   []WordLayoutSource `json:"sources"`
		TwoColumn bool               `json:"twoColumn"`
	}{docx, sources, twoColumn})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/render/word-layout", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.internalToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.internalToken)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("获取 Word 排版测量失败：%w", err)
	}
	defer resp.Body.Close()
	var envelope struct {
		OK    bool `json:"ok"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Data []WordLayoutGap `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("读取 Word 排版测量结果失败（HTTP %d）：%w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || !envelope.OK {
		if envelope.Error != nil && envelope.Error.Message != "" {
			return nil, fmt.Errorf("测量 Word 排版失败：%s", envelope.Error.Message)
		}
		return nil, fmt.Errorf("测量 Word 排版失败（HTTP %d）", resp.StatusCode)
	}
	return envelope.Data, nil
}
