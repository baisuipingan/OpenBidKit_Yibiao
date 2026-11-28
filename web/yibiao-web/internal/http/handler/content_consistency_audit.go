package handler

import (
	"context"
	"fmt"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/agent/consistency"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
)

func (h *Content) contentAuditStage(enabled bool, tenant, project, owner, facts string, provider agent.Provider, model agent.ModelConfig, state *service.PlanState, sections []content.Section) func(context.Context, string, content.ProgressSnapshot) error {
	if !enabled {
		return nil
	}
	whole, _ := contentSections(state, generateRequest{Force: true})
	writable := contentSectionSet(sections)
	referenceTitles := make(map[string]string)
	for _, section := range whole {
		if !writable[section.NodeID] {
			referenceTitles[section.NodeID] = section.Title
		}
	}
	var references []consistency.Section
	for _, node := range state.Outline {
		if title, ok := referenceTitles[node.NodeID]; ok && node.Content != "" {
			references = append(references, consistency.Section{NodeID: node.NodeID, Title: title, Content: node.Content, ReadOnly: true})
		}
	}
	return func(ctx context.Context, directory string, snapshot content.ProgressSnapshot) error {
		update := func(progress content.ConsistencyAuditProgress, failure string) error {
			task, err := h.planSvc.PersistContentAuditProgress(ctx, tenant, project, snapshot.TaskID, progress, failure)
			if err != nil {
				return err
			}
			h.publishContentTask(tenant, owner, project, map[string]any{
				"task": task, "technicalPlanPatch": map[string]any{"contentGenerationTask": task},
			})
			return nil
		}
		var progress content.ConsistencyAuditProgress
		if h.layout.agent == nil {
			return fmt.Errorf("一致性审计服务尚未部署")
		}
		runner := consistency.NewRunner(h.layout.agent, h.logger)
		err := content.RunConsistencyAudit(ctx, directory, content.ConsistencyAuditOptions{
			Sections: sections, References: references, Completed: snapshot.Completed,
			Check: func(ctx context.Context, source []consistency.Section, onBatch func(int, int) error, checkpointBatch consistency.BatchCheckpoint) (*consistency.Report, error) {
				return runner.Check(ctx, consistency.Options{
					TenantID: tenant, ProjectID: project, Sections: source, GlobalFacts: facts,
					Provider: provider, Model: model, RequireComplete: true, OnBatch: onBatch, CheckpointBatch: checkpointBatch,
				})
			},
			Repair: func(ctx context.Context, prompt string) (string, error) {
				reply, err := h.layout.agent.RunTextTask(ctx, agent.TextTaskSpec{
					TenantID: tenant, ProjectID: project, Provider: provider, Model: model, Prompt: prompt,
					RetryWithoutStreaming: true,
				})
				if err != nil {
					return "", err
				}
				return reply.Text, nil
			},
			Progress: func(current content.ConsistencyAuditProgress) error {
				progress = current
				return update(current, "")
			},
		})
		if err != nil && ctx.Err() == nil {
			if persistErr := update(progress, err.Error()); persistErr != nil {
				h.logger.Warn("记录一致性审计失败", "task_id", snapshot.TaskID, "error", persistErr)
			}
		}
		return err
	}
}
