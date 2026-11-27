package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/store"
)

func (s *TechnicalPlanService) PersistContentPlanning(ctx context.Context, tenant, project, taskID string, total int,
	plans map[string]content.SectionPlanState, imagePlan *ContentImagePlan) (task, merged map[string]any, err error) {
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return nil, nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := s.q.WithTx(tx)
		meta, err := queries.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{TenantID: tid, ProjectID: pid})
		if err != nil {
			return err
		}
		extra := make(map[string]any)
		if err := json.Unmarshal(meta.Extra, &extra); err != nil {
			return err
		}
		task, _ = extra["contentGenerationTask"].(map[string]any)
		if task["task_id"] != taskID || task["status"] != "running" {
			return fmt.Errorf("正文生成任务已变更")
		}
		stats, _ := task["stats"].(map[string]any)
		if stats == nil {
			stats = make(map[string]any)
			task["stats"] = stats
		}
		fields, _ := stats["content"].(map[string]any)
		if fields == nil {
			fields = make(map[string]any)
			stats["content"] = fields
		}
		fields["planning_total"] = total
		fields["planning_completed"] = len(plans)
		phase, message := "planning", "正在安排小节写作、字数和参考资料"
		if plans == nil {
			task["progress_detail"] = map[string]any{
				"mode": "full", "phase": "planning", "phase_label": "正文编排", "step_label": message,
				"phase_progress": 0, "total": total, "unit": "节", "indeterminate": true,
			}
		} else {
			phase, message = "generating", "正文编排已保存，开始写作"
			delete(task, "progress_detail")
			if imagePlan != nil {
				task["image_plan"] = imagePlan
			}
			merged, _ = extra["contentGenerationPlans"].(map[string]any)
			if merged == nil {
				merged = make(map[string]any)
			}
			for id, plan := range plans {
				merged[id] = plan
			}
			extra["contentGenerationPlans"] = merged
		}
		fields["phase"] = phase
		if task["message"] != message {
			task["logs"] = append(contentTaskLogs(task), message)
		}
		task["message"] = message
		raw, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		return queries.UpdateTechnicalPlanExtra(ctx, store.UpdateTechnicalPlanExtraParams{TenantID: tid, ProjectID: pid, Extra: raw})
	})
	return task, merged, err
}
