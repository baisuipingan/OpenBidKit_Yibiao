package handler

import (
	"context"
	"fmt"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
)

func contentWordRange(req generateRequest, state *service.PlanState, sections []content.Section) service.ContentWordRange {
	enabled, _ := state.ContentGenerationOptions["wordCountRepair"].(bool)
	if !enabled || len(req.NodeIDs) > 0 {
		return service.ContentWordRange{}
	}
	whole, err := contentSections(state, generateRequest{Force: true})
	if err != nil || len(whole) != len(sections) {
		return service.ContentWordRange{}
	}
	limits := service.ContentWordRange{
		Minimum: mapInt(state.OutlineWordControlSnapshot, "minimumWords"),
		Maximum: mapInt(state.OutlineWordControlSnapshot, "maximumWords"),
	}
	if limits.Minimum > 0 && limits.Maximum > 0 && limits.Minimum > limits.Maximum {
		return service.ContentWordRange{}
	}
	return limits
}

func (h *Content) contentWordRepairStage(limits service.ContentWordRange, tenant, project, owner string, state *service.PlanState, facts string, provider agent.Provider, model agent.ModelConfig, sections []content.Section) func(context.Context, string, content.ProgressSnapshot) error {
	if !limits.Enabled() {
		return nil
	}
	return func(ctx context.Context, directory string, snapshot content.ProgressSnapshot) error {
		if h.layout.agent == nil {
			return fmt.Errorf("字数修复服务尚未部署")
		}
		err := content.RunWordRepair(ctx, directory, content.WordRepairOptions{
			MinimumWords: limits.Minimum, MaximumWords: limits.Maximum,
			Sections: sections, Completed: snapshot.Completed,
			ProjectOverview: state.ProjectOverview, GlobalFacts: facts, GlobalFactsMode: state.GlobalFactsMode,
			Rewrite: func(ctx context.Context, repair content.WordRepairRequest) (string, error) {
				messages := make([]agent.TextMessage, 0, 1+len(repair.Messages))
				messages = append(messages, agent.TextMessage{Role: "system", Content: repair.System})
				for _, message := range repair.Messages {
					messages = append(messages, agent.TextMessage{Role: message.Role, Content: message.Content})
				}
				result, err := h.layout.agent.RunTextTask(ctx, agent.TextTaskSpec{
					TenantID: tenant, ProjectID: project, Provider: provider, Model: model, Messages: messages,
				})
				if err != nil {
					return "", err
				}
				return result.Text, nil
			},
			OnProgress: func(progress content.WordRepairProgress) error {
				task, err := h.planSvc.PersistContentWordRepairProgress(ctx, tenant, project, snapshot.TaskID, progress)
				if err != nil {
					return err
				}
				h.publishContentTask(tenant, owner, project, map[string]any{
					"task":               task,
					"technicalPlanPatch": map[string]any{"contentGenerationTask": task},
				})
				return nil
			},
		})
		if err != nil && ctx.Err() == nil {
			task, stateErr := h.planSvc.PersistContentWordRepairFailure(ctx, tenant, project, snapshot.TaskID, err.Error())
			if stateErr == nil {
				h.publishContentTask(tenant, owner, project, map[string]any{
					"task": task, "technicalPlanPatch": map[string]any{"contentGenerationTask": task},
				})
			}
		}
		return err
	}
}
