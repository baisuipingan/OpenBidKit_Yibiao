package handler

import (
	"context"

	"github.com/patrick/yibiao-web/internal/service/agent/content"
)

func (h *Content) contentTableCleanupStage(enabled bool, tenant, project, owner string) func(context.Context, string, content.ProgressSnapshot) error {
	if !enabled {
		return nil
	}
	return func(ctx context.Context, directory string, snapshot content.ProgressSnapshot) error {
		publish := func(progress content.TableCleanupProgress, failure string) error {
			task, err := h.planSvc.PersistContentTableCleanupProgress(ctx, tenant, project, snapshot.TaskID, progress, failure)
			if err != nil {
				return err
			}
			h.publishContentTask(tenant, owner, project, map[string]any{
				"task": task, "technicalPlanPatch": map[string]any{"contentGenerationTask": task},
			})
			return nil
		}
		var progress content.TableCleanupProgress
		err := content.RunTableCleanup(ctx, directory, snapshot.Completed, func(value content.TableCleanupProgress) error {
			progress = value
			return publish(value, "")
		})
		if err != nil && ctx.Err() == nil {
			if persistErr := publish(progress, err.Error()); persistErr != nil {
				h.logger.Warn("记录去表格失败", "task_id", snapshot.TaskID, "error", persistErr)
			}
		}
		return err
	}
}
