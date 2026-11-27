package service

import (
	"context"
	"fmt"

	"github.com/patrick/yibiao-web/internal/service/agent/content"
)

func (s *TechnicalPlanService) PersistContentTableCleanupProgress(ctx context.Context, tenant, project, taskID string, progress content.TableCleanupProgress, failure string) (map[string]any, error) {
	message := "正在将数据表格转为正文"
	status := "running"
	percent := 0
	if progress.Total > 0 {
		percent = progress.Completed * 100 / progress.Total
	}
	if progress.Done {
		status, percent = "completed", 100
		message = fmt.Sprintf("数据表格转换完成，共处理 %d 个小节", progress.Completed)
	}
	if failure != "" {
		status = "error"
		message = "去表格失败，可从原进度继续"
	}
	fields := map[string]any{
		"phase": "table-cleaning", "table_cleanup_status": status,
		"table_cleanup_total": progress.Total, "table_cleanup_completed": progress.Completed,
		"table_cleanup_error": failure,
	}
	detail := map[string]any{
		"mode": "full", "phase": "table-cleaning", "phase_label": "去表格",
		"phase_progress": percent, "step": status, "step_label": message,
		"completed": progress.Completed, "total": progress.Total, "unit": "节",
	}
	return s.persistContentPhase(ctx, tenant, project, taskID, message, 95, fields, detail)
}
