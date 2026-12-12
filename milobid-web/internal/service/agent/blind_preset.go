package agent

import (
	"context"
	"encoding/json"
	"net/http"
)

type BlindPresetPrompt struct {
	System string `json:"system"`
	Prompt string `json:"prompt"`
}

type BlindPresetStats struct {
	PresetID   string `json:"presetId,omitempty"`
	PresetName string `json:"presetName,omitempty"`
	FieldCount int    `json:"fieldCount"`
	Unverified int    `json:"unverified"`
	Omissions  int    `json:"omissions"`
	FewFields  bool   `json:"fewFields"`
}

type BlindPresetExtraction struct {
	Profile json.RawMessage  `json:"profile"`
	Source  map[string]any   `json:"source"`
	Stats   BlindPresetStats `json:"stats"`
}

func (s *Service) PrepareBlindPreset(ctx context.Context, markdown string) (BlindPresetPrompt, error) {
	var prompt BlindPresetPrompt
	err := s.client.doJSON(ctx, http.MethodPost, "/blind-preset/prepare", map[string]string{"markdown": markdown}, &prompt)
	return prompt, err
}

func (s *Service) FinishBlindPreset(ctx context.Context, markdown string, parsed json.RawMessage) (BlindPresetExtraction, error) {
	var result BlindPresetExtraction
	err := s.client.doJSON(ctx, http.MethodPost, "/blind-preset/finish", map[string]any{"markdown": markdown, "parsed": parsed}, &result)
	return result, err
}
