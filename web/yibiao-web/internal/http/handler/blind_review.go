package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/blind"
	"github.com/patrick/yibiao-web/internal/store"
)

type blindReviewView struct {
	Status         string           `json:"status"`
	InputSignature string           `json:"inputSignature,omitempty"`
	TenderName     string           `json:"tenderName,omitempty"`
	Review         json.RawMessage  `json:"review,omitempty"`
	Error          string           `json:"error,omitempty"`
	UpdatedAt      time.Time        `json:"updatedAt"`
	Issues         []blindIssueView `json:"issues"`
}

func (h *Blind) saveReview(ctx context.Context, resultID uuid.UUID, view blindReviewView) error {
	view.UpdatedAt = time.Now()
	raw, err := json.Marshal(view)
	if err != nil {
		return err
	}
	return h.q.StoreBlindReview(ctx, resultID, raw)
}

func (h *Blind) runReview(ctx context.Context, userID string, check store.BlindCheck, inspection store.BlindCheckResult, options blind.InspectOptions) (blindReviewView, error) {
	var view blindReviewView
	provider, model, err := h.settings.Provider(ctx, check.TenantID.String())
	if err != nil {
		return view, err
	}
	dump, err := h.svc.Dump(ctx, options)
	if err != nil {
		return view, err
	}
	input := map[string]any{"presetName": inspection.PresetName, "profile": options.CustomProfile}
	materials := agent.BlindReviewMaterials{Input: input, Dump: dump, Groups: h.buildResultView(ctx, inspection).Groups}
	if id, err := uuid.Parse(options.PresetID); err == nil {
		preset, err := h.q.GetBlindCustomPreset(ctx, check.TenantID, id)
		if err != nil {
			return view, err
		}
		if len(preset.Source) > 0 {
			var meta struct {
				TenderName string `json:"tenderName"`
			}
			if err := json.Unmarshal(preset.Source, &meta); err != nil {
				return view, err
			}
			input["presetSource"] = preset.Source
			view.TenderName = meta.TenderName
			tender, err := h.q.BlindPresetTender(ctx, check.TenantID, id)
			if err != nil {
				return view, err
			}
			if strings.TrimSpace(tender) != "" {
				materials.Tender = map[string]string{"fileName": meta.TenderName, "content": tender}
			}
		}
	}

	visionTool, releaseVision := h.prepareReviewVision(check.ProjectID.String(), options.DocxPath, dump, provider, model)
	defer releaseVision()
	activeTools := []string{"read", "grep", "find", "ls", "write"}
	var customTools []any
	if visionTool != nil {
		materials.ImageTool = visionTool.Name
		customTools = append(customTools, *visionTool)
		activeTools = append(activeTools, visionTool.Name)
	}
	prompt, err := h.agent.PrepareBlindReview(ctx, materials)
	if err != nil {
		return view, err
	}
	files := make(map[string][]byte, len(prompt.Files))
	for name, value := range prompt.Files {
		files[name] = []byte(value)
	}

	const outputFile = "复核结果.json"
	view.Issues = []blindIssueView{}
	outcome := make(chan error, 1)
	handle, err := h.agent.StartTask(ctx, agent.TaskSpec{
		TenantID: check.TenantID.String(), ProjectID: check.ProjectID.String(), OwnerID: userID,
		Type: blindReviewTaskType, Provider: provider, Model: model, PrepareContent: files, Timeout: 25 * time.Minute,
		ActiveTools: activeTools,
		CustomTools: customTools,
		Stages:      []agent.Stage{{ID: blindReviewTaskType, Prompt: prompt.Prompt, OutputFile: outputFile, MaxRetries: 1}},
		OnComplete: func(ctx context.Context, workdir, _ string, succeeded bool) error {
			if !succeeded {
				outcome <- errors.New("AI 复核任务没有成功完成")
				return nil
			}
			raw, err := os.ReadFile(filepath.Join(workdir, outputFile))
			if err == nil {
				materials.Output = string(raw)
				var result agent.BlindReviewResult
				result, err = h.agent.FinishBlindReview(ctx, materials)
				if err == nil && len(result.Errors) > 0 {
					err = fmt.Errorf("复核结果校验失败：%s", strings.Join(result.Errors, "；"))
				}
				if err == nil {
					view.Review = result.Review
					err = json.Unmarshal(result.Issues, &view.Issues)
				}
			}
			outcome <- err
			return err
		},
	}, func(event agent.TaskEvent) {})
	if err != nil {
		return view, err
	}
	select {
	case err := <-outcome:
		return view, err
	case <-ctx.Done():
		handle.Cancel()
		<-handle.Done
		return view, ctx.Err()
	}
}
