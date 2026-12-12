package agent

import (
	"context"
	"encoding/json"
	"net/http"
)

type BlindReviewMaterials struct {
	ImageTool string `json:"imageTool,omitempty"`
	Input     any    `json:"input"`
	Dump      any    `json:"dump"`
	Groups    any    `json:"groups"`
	Tender    any    `json:"tender,omitempty"`
	Output    string `json:"output,omitempty"`
}

type BlindReviewPrompt struct {
	Prompt string            `json:"prompt"`
	Files  map[string]string `json:"files"`
}

type BlindReviewResult struct {
	Review json.RawMessage `json:"review"`
	Issues json.RawMessage `json:"issues"`
	Errors []string        `json:"errors"`
}

func (s *Service) PrepareBlindReview(ctx context.Context, materials BlindReviewMaterials) (BlindReviewPrompt, error) {
	var prompt BlindReviewPrompt
	err := s.client.doJSON(ctx, http.MethodPost, "/blind-review/prepare", materials, &prompt)
	return prompt, err
}

func (s *Service) FinishBlindReview(ctx context.Context, materials BlindReviewMaterials) (BlindReviewResult, error) {
	var result BlindReviewResult
	err := s.client.doJSON(ctx, http.MethodPost, "/blind-review/finish", materials, &result)
	return result, err
}
