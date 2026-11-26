package blind

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

type DocumentEdit struct {
	Issue   string `json:"issue"`
	Op      string `json:"op"`
	Target  string `json:"target"`
	Find    string `json:"find"`
	Replace string `json:"replace"`
}

type AppliedEdit struct {
	Index   int    `json:"index"`
	Op      string `json:"op"`
	Target  string `json:"target"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Issue   string `json:"issue"`
}

func (s *Service) Edit(ctx context.Context, opts InspectOptions, original, output string, edits []DocumentEdit) ([]AppliedEdit, error) {
	profile, _, err := ResolveProfile(opts.PresetID, opts.CustomProfile)
	if err != nil {
		return nil, err
	}
	const source = "blind-edit-source.docx"
	const originalName = "blind-edit-original.docx"
	const reportName = "blind-check-edit-result.json"
	resultFile, err := os.CreateTemp("", "blind-edit-*.json")
	if err != nil {
		return nil, err
	}
	_ = resultFile.Close()
	defer os.Remove(resultFile.Name())

	job, err := s.openxml.ExecuteWithFiles(ctx, map[string]any{
		"action": "blind-check-edit", "source": source, "original": originalName, "profile": profile, "edits": edits,
	}, openxml.ExecuteOptions{
		Files:           map[string]string{source: opts.DocxPath, originalName: original},
		CollectBack:     map[string]string{source: output},
		CollectJobFiles: map[string]string{reportName: resultFile.Name()},
	})
	if err != nil {
		return nil, err
	}
	if !job.OK {
		return nil, fmt.Errorf("无法修改文档：%s", job.Error)
	}
	raw, err := os.ReadFile(resultFile.Name())
	if err != nil {
		return nil, err
	}
	var result struct {
		Results    []AppliedEdit `json:"results"`
		Validation struct {
			NewErrors []string `json:"new_errors"`
		} `json:"validation"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	if len(result.Validation.NewErrors) > 0 {
		return nil, fmt.Errorf("AI 修复引入 %d 个文档结构错误", len(result.Validation.NewErrors))
	}
	for i := range result.Results {
		index := result.Results[i].Index
		if index >= 0 && index < len(edits) {
			result.Results[i].Issue = edits[index].Issue
		}
	}
	return result.Results, nil
}
