package handler

import (
	"context"
	"errors"
	"time"

	"github.com/patrick/yibiao-web/internal/service"
)

func (h *Content) RunBusinessAutoConfirmations(ctx context.Context) {
	if h.businessWord == nil {
		return
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			h.handleBusinessAutoConfirmations(ctx)
		}
	}
}

func (h *Content) handleBusinessAutoConfirmations(ctx context.Context) {
	changed, err := h.planSvc.RefreshBusinessAutoConfirmations(ctx)
	if err != nil {
		h.logger.Warn("刷新商务模版自动确认倒计时失败", "error", err)
		return
	}
	for _, entry := range changed {
		h.publishBusinessContentState(ctx, entry.TenantID, entry.ProjectID, entry.OwnerID)
	}

	due, err := h.planSvc.DueBusinessAutoConfirmations(ctx)
	if err != nil {
		h.logger.Warn("读取到期商务模版确认任务失败", "error", err)
		return
	}
	for _, entry := range due {
		h.submitAutomaticBusinessReview(ctx, entry)
	}
}

func (h *Content) submitAutomaticBusinessReview(ctx context.Context, entry service.BusinessAutoConfirmation) {
	confirmCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err := h.confirmBusinessContent(confirmCtx, entry.TenantID, entry.ProjectID, entry.OwnerID, &entry.BusinessContentReview, nil)
	cancel()
	if err == nil || errors.Is(err, service.ErrBusinessReviewChanged) || ctx.Err() != nil {
		return
	}
	h.logger.Warn("自动确认商务模版失败", "task_id", entry.TaskID, "error", err)
	clearCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	changed, err := h.planSvc.ExpireBusinessAutoConfirmation(clearCtx, entry)
	if err != nil {
		h.logger.Warn("清理商务模版自动确认倒计时失败", "task_id", entry.TaskID, "error", err)
	} else if changed {
		h.publishBusinessContentState(clearCtx, entry.TenantID, entry.ProjectID, entry.OwnerID)
	}
}
