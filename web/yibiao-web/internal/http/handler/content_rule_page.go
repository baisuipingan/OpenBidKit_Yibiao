package handler

import (
	"context"
	"errors"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
)

func (h *Content) SetRulePageTasks(tasks *Task) {
	h.rulePages = tasks
	tasks.contentHandler = h
}

func (h *Content) prepareContentRule(ctx context.Context, tenant, project string, state *service.PlanState, sectionOnly bool) (*service.RulePageInput, error) {
	if h.rulePages == nil || sectionOnly || !state.BidTemplateExists {
		return nil, nil
	}
	current, _ := state.ContentGenerationRuntime["rule_page"].(map[string]any)
	if current["phase"] == "completed" {
		return nil, nil
	}
	input, err := h.planSvc.PrepareRulePage(ctx, tenant, project, state)
	if errors.Is(err, service.ErrRuleTablesUnavailable) || errors.Is(err, service.ErrBusinessTemplateUnavailable) {
		return nil, nil
	}
	if err == nil {
		err = h.rulePages.rulePageAvailable()
	}
	return input, err
}

func (h *Content) startContentRule(ctx context.Context, tenant, project, owner, contentID string, input *service.RulePageInput, setupErr error, provider agent.Provider, model agent.ModelConfig) {
	if input == nil && setupErr == nil {
		return
	}
	run := newRulePageRun(input, contentID)
	if setupErr != nil {
		run.Status, run.Error, run.Message = "error", setupErr.Error(), setupErr.Error()
	}
	if err := h.planSvc.SaveRulePageRun(ctx, tenant, project, "", "", run); err != nil {
		h.logger.Warn("保存规则和页码编制任务失败", "task_id", contentID, "error", err)
		return
	}
	scope := bidScopeKey{tenant, project}
	if setupErr == nil {
		h.rulePages.startRulePage(scope, owner, input, run, provider, model, nil)
		return
	}
	h.rulePages.publishRulePageState(scope, owner, run)
}

func contentRuleRun(state *service.PlanState, contentID string) *service.RulePageRun {
	if run := state.RulePageRun; run != nil && run.ContentTaskID != "" && run.ContentTaskID == contentID {
		return run
	}
	return nil
}

func (h *Content) publishRulePageParentState(scope bidScopeKey, owner string, state *service.PlanState) {
	taskID, _ := state.ContentGenerationTask["task_id"].(string)
	status, _ := state.ContentGenerationTask["status"].(string)
	if status != "running" {
		h.finishBusinessContent(taskID, status)
	}
	h.publishContentPlanState(scope.tenantID, scope.projectID, owner, state)
}

// StopContentRule interrupts the subordinate task after a technical failure.
func (h *Content) StopContentRule(ctx context.Context, tenant, project, contentID string) {
	if err := h.pauseBusinessAutoFill(ctx, tenant, project, contentID); err != nil {
		h.logger.Warn("停止商务模版填写失败", "task_id", contentID, "error", err)
	}
	state, err := h.planSvc.LoadState(ctx, tenant, project)
	if err != nil || h.rulePages == nil {
		return
	}
	if err := h.rulePages.stopRulePage(ctx, contentRuleRun(state, contentID), errRulePageInterrupted); err != nil {
		h.logger.Warn("停止规则和页码编制失败", "task_id", contentID, "error", err)
	}
}

func (h *Content) pauseContentRule(ctx context.Context, tenant, project, contentID string) error {
	if h.rulePages == nil {
		return nil
	}
	state, err := h.planSvc.LoadState(ctx, tenant, project)
	if err != nil {
		return err
	}
	return h.rulePages.stopRulePage(ctx, contentRuleRun(state, contentID), errRulePagePaused)
}

type rulePageResumption struct {
	input    *service.RulePageInput
	run      service.RulePageRun
	provider agent.Provider
	model    agent.ModelConfig
}

func (h *Content) prepareRuleResumption(ctx context.Context, tenant, project string, state *service.PlanState, run *service.RulePageRun) (*rulePageResumption, error) {
	if run == nil || h.rulePages == nil || (run.Status != "paused" && run.Status != "interrupted") {
		return nil, nil
	}
	if err := h.rulePages.rulePageAvailable(); err != nil {
		return nil, err
	}
	input, err := h.planSvc.PrepareRulePage(ctx, tenant, project, state)
	if err != nil {
		return nil, err
	}
	if input.BaseID() != run.BaseID || input.Fingerprint() != run.InputHash {
		return nil, service.ErrRulePageChanged
	}
	out := &rulePageResumption{input: input, run: *run}
	if run.Phase != "rendering" {
		out.provider, out.model, err = h.settings.Provider(ctx, tenant)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (h *Content) resumeRule(ctx context.Context, tenant, project, owner string, prepared *rulePageResumption) error {
	if prepared == nil {
		return nil
	}
	run := prepared.run
	previous := run.Status
	run.Status, run.Error, run.Message = "running", "", "正在继续编制规则和页码"
	if err := h.planSvc.SaveRulePageRun(ctx, tenant, project, run.TaskID, previous, run); err != nil {
		return err
	}
	h.rulePages.startRulePage(bidScopeKey{tenant, project}, owner, prepared.input, run, prepared.provider, prepared.model, nil)
	return nil
}
