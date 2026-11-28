package handler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
)

type businessFillWorker struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (h *Content) startBusinessAutoFill(tenant, project, owner, taskID string, provider agent.Provider, model agent.ModelConfig) {
	ctx, cancel := context.WithCancel(context.Background())
	worker := &businessFillWorker{cancel: cancel, done: make(chan struct{})}
	h.mu.Lock()
	h.businessFills[taskID] = worker
	h.mu.Unlock()
	h.publishBusinessContentState(ctx, tenant, project, owner)

	go func() {
		defer cancel()
		defer close(worker.done)
		defer func() {
			h.mu.Lock()
			if h.businessFills[taskID] == worker {
				delete(h.businessFills, taskID)
			}
			h.mu.Unlock()
		}()
		message := h.runBusinessAutoFill(ctx, tenant, project, taskID, provider, model)
		if ctx.Err() != nil {
			return
		}
		finalCtx, finish := context.WithTimeout(context.Background(), 5*time.Second)
		defer finish()
		if message != "" {
			err := h.planSvc.FailBusinessAutoFill(finalCtx, tenant, project, taskID, message)
			if err != nil {
				if !errors.Is(err, service.ErrBusinessReviewChanged) {
					h.logger.Warn("保存商务填写失败状态失败", "task_id", taskID, "error", err)
				}
				return
			}
		}
		state, err := h.planSvc.LoadState(finalCtx, tenant, project)
		if err == nil && state.ContentGenerationTask["task_id"] == taskID {
			h.publishRulePageParentState(bidScopeKey{tenant, project}, owner, state)
		}
	}()
}

// runBusinessAutoFill returns a safe progress message on failure without
// exposing model request or response text in task state.
func (h *Content) runBusinessAutoFill(ctx context.Context, tenant, project, taskID string, provider agent.Provider, model agent.ModelConfig) string {
	input, err := h.planSvc.BusinessAutoFillInput(ctx, tenant, project, taskID)
	if errors.Is(err, service.ErrBusinessReviewChanged) {
		return "商务模版资料已变更，请重试商务模版填写"
	}
	if err != nil {
		return "读取商务模版待填写字段失败，请重试商务模版填写"
	}
	if !input.HasUnits {
		err = h.planSvc.CommitBusinessAutoFill(ctx, tenant, project, taskID, input, `{"values":[]}`)
		if err == nil {
			return ""
		}
		if errors.Is(err, service.ErrBusinessReviewChanged) {
			return "商务模版资料已变更，请重试商务模版填写"
		}
		return "准备商务模版复核失败，请重试商务模版填写"
	}
	if h.rulePages == nil || h.rulePages.textAgent == nil {
		return "商务填写模型服务尚未就绪，请重试商务模版填写"
	}
	if provider.BaseURL == "" || provider.APIKey == "" {
		if h.settings == nil {
			return "请联系工作区管理员配置文本模型，再重试商务模版填写"
		}
		provider, model, err = h.settings.Provider(ctx, tenant)
		if err != nil {
			return "请联系工作区管理员配置文本模型，再重试商务模版填写"
		}
	}
	spec := agent.TextTaskSpec{
		TenantID: tenant, ProjectID: project, Provider: provider, Model: model,
		Prompt: input.Prompt, Timeout: 5 * time.Minute, MaxTokens: 16000,
	}
	for attempt := 0; attempt < 2; attempt++ {
		reply, err := h.rulePages.textAgent.RunTextTask(ctx, spec)
		if err != nil {
			var upstream *agent.TextHTTPError
			if errors.As(err, &upstream) {
				return fmt.Sprintf("商务填写模型返回 HTTP %d，请联系工作区管理员检查文本模型设置后重试", upstream.Status)
			}
			return "商务填写模型请求失败，请重试商务模版填写"
		}
		err = h.planSvc.CommitBusinessAutoFill(ctx, tenant, project, taskID, input, reply.Text)
		if err == nil {
			return ""
		}
		if errors.Is(err, service.ErrBusinessReviewChanged) {
			return "商务模版资料已变更，请重试商务模版填写"
		}
		if !errors.Is(err, service.ErrBusinessAutoFillOutput) {
			return "保存商务字段候选值失败，请重试商务模版填写"
		}
		spec.Prompt += "\n上一份输出无法应用于商务模版。请仔细核对每个字段的 ID、种类、可选值及格式，重新返回完整 JSON。"
	}
	return "商务填写模型未返回可应用的字段值，请重试商务模版填写"
}

func (h *Content) pauseBusinessAutoFill(ctx context.Context, tenant, project, taskID string) error {
	err := h.planSvc.SetBusinessContentReviewStatus(ctx, tenant, project, taskID, "filling", "fill-paused")
	if errors.Is(err, service.ErrBusinessReviewChanged) {
		return nil
	}
	if err != nil {
		return err
	}
	return h.stopBusinessAutoFill(ctx, taskID)
}

func (h *Content) stopBusinessAutoFill(ctx context.Context, taskID string) error {
	h.mu.RLock()
	worker := h.businessFills[taskID]
	h.mu.RUnlock()
	if worker == nil {
		return nil
	}
	worker.cancel()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-worker.done:
		return nil
	}
}

// A failed worker persists its result before releasing the in-memory task.
func (h *Content) waitFailedBusinessAutoFill(ctx context.Context, scope bidScopeKey, taskID string) bool {
	h.mu.RLock()
	worker := h.businessFills[taskID]
	h.mu.RUnlock()
	if worker == nil {
		return false
	}
	state, err := h.planSvc.LoadState(ctx, scope.tenantID, scope.projectID)
	if err != nil || state.ContentTechnicalStatus != "success" ||
		state.BusinessContentReview == nil || state.BusinessContentReview.TaskID != taskID ||
		state.BusinessContentReview.Status != "fill-error" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		return false
	case <-worker.done:
		return true
	}
}

func (h *Content) resumeBusinessAutoFill(ctx context.Context, tenant, project, owner string, review service.BusinessContentReview) error {
	if err := h.planSvc.SetBusinessContentReviewStatus(ctx, tenant, project, review.TaskID, review.Status, "filling"); err != nil {
		return err
	}
	h.startBusinessAutoFill(tenant, project, owner, review.TaskID, agent.Provider{}, agent.ModelConfig{})
	return nil
}

func (h *Content) resumeRemainingBusinessAutoFill(ctx context.Context, tenant, project, owner string, review service.BusinessContentReview, rule *rulePageResumption) error {
	h.trackBusinessContent(tenant, project, review.TaskID)
	if err := h.planSvc.SetBusinessContentReviewStatus(ctx, tenant, project, review.TaskID, review.Status, "filling"); err != nil {
		h.finishBusinessContent(review.TaskID, "paused")
		return err
	}
	if err := h.resumeRule(ctx, tenant, project, owner, rule); err != nil {
		if rollback := h.planSvc.SetBusinessContentReviewStatus(ctx, tenant, project, review.TaskID, "filling", "fill-paused"); rollback != nil {
			h.logger.Warn("恢复商务模版填写状态失败", "task_id", review.TaskID, "error", rollback)
		}
		h.finishBusinessContent(review.TaskID, "paused")
		return err
	}
	h.startBusinessAutoFill(tenant, project, owner, review.TaskID, agent.Provider{}, agent.ModelConfig{})
	return nil
}
