package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"

	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/agent/bidanalysis"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/service/workspace"
)

const bidAnalysisInterruptedMessage = "服务重启导致解析中断。已保留可恢复的结果，请重试未完成项。"

type unfinishedBidAnalysis struct {
	TenantID    string    `db:"tenant_id"`
	ProjectID   string    `db:"project_id"`
	TaskID      string    `db:"task_id"`
	OwnerID     string    `db:"owner_id"`
	SessionID   string    `db:"session_id"`
	Status      string    `db:"status"`
	StartedAt   time.Time `db:"started_at"`
	CompletedAt time.Time `db:"completed_at"`
	SelectedIDs []string  `db:"selected_ids"`
}

// RecoverBidAnalyses reconnects startup-time analysis snapshots to their retained Agent results.
func (s *TechnicalPlanService) RecoverBidAnalyses(ctx context.Context, client *agent.Client, workspaces *workspace.Manager, assets *artifact.Service, log *slog.Logger) error {
	rows, err := s.pool.Query(ctx, `
SELECT r.tenant_id::text AS tenant_id, r.project_id::text AS project_id, r.task_id::text AS task_id,
       COALESCE(r.owner_id::text, '') AS owner_id, r.session_id, r.status, r.started_at,
       COALESCE(r.finished_at, r.started_at) AS completed_at,
       COALESCE(m.extra->'bidAnalysisSelectedTaskIds', '[]'::jsonb) AS selected_ids
FROM task_runs r
JOIN technical_plan_meta m ON m.tenant_id = r.tenant_id AND m.project_id = r.project_id
WHERE r.kind = 'bid-analysis' AND m.extra->'bidAnalysisTask'->>'task_id' = r.task_id::text
  AND (m.extra->'bidAnalysisTask'->>'status' = 'running'
       OR (r.status = 'interrupted' AND m.extra->'bidAnalysisTask'->>'error' = $1))`, bidAnalysisInterruptedMessage)
	if err != nil {
		return err
	}
	runs, err := pgx.CollectRows(rows, pgx.RowToStructByName[unfinishedBidAnalysis])
	if err != nil {
		return err
	}
	for _, run := range runs {
		go func() {
			if err := s.recoverBidAnalysis(run, client, workspaces, assets, log); err != nil {
				log.Warn("恢复招标解析结果失败", "task_id", run.TaskID, "error", err)
			}
		}()
	}
	return nil
}

func (run unfinishedBidAnalysis) outcome(client *agent.Client) (bool, time.Time) {
	switch run.Status {
	case "success":
		return true, run.CompletedAt
	case "error":
		return false, run.CompletedAt
	}
	type taskEnd struct {
		Type   string    `json:"type"`
		TaskID string    `json:"taskId"`
		Status string    `json:"status"`
		At     time.Time `json:"at"`
	}
	deadline := run.StartedAt.Add(bidanalysis.RunTimeout)
	if replayDeadline := time.Now().Add(5 * time.Second); deadline.Before(replayDeadline) {
		deadline = replayDeadline
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	var terminal taskEnd
	if run.SessionID != "" {
		_ = client.StreamEvents(ctx, run.SessionID, func(raw json.RawMessage) {
			var event taskEnd
			if json.Unmarshal(raw, &event) == nil && event.Type == "task_end" && event.TaskID == run.TaskID {
				terminal = event
				cancel()
			}
		})
	}
	if terminal.Status != "" && terminal.At.IsZero() {
		terminal.At = time.Now()
	}
	return terminal.Status == "success", terminal.At
}

func (s *TechnicalPlanService) recoverBidAnalysis(run unfinishedBidAnalysis, client *agent.Client, workspaces *workspace.Manager, assets *artifact.Service, log *slog.Logger) error {
	succeeded, endedAt := run.outcome(client)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := workspaces.Path(run.TaskID)
	scope := storage.Scope{TenantID: run.TenantID, ProjectID: run.ProjectID}

	// If the session is gone, recover a complete, validated set from the workspace.
	if endedAt.IsZero() {
		endedAt = completedBidAnalysisWorkspaceAt(dir, run.SelectedIDs)
		succeeded = !endedAt.IsZero()
		if !succeeded {
			endedAt = time.Now()
		}
	}

	if succeeded {
		if _, err := assets.CommitWorkspace(ctx, scope, run.OwnerID, dir, bidanalysis.ArtifactRules(run.TaskID)); err != nil {
			log.Warn("恢复招标解析工作区产物失败", "task_id", run.TaskID, "error", err)
		}
		n, err := s.syncBidAnalysisFromArtifacts(ctx, run.TenantID, run.ProjectID, run.TaskID, assets, log, endedAt, true)
		if err != nil {
			return err
		}
		succeeded = n > 0
	}

	status, message := "success", ""
	if !succeeded {
		status, message = "interrupted", bidAnalysisInterruptedMessage
		completed, _ := bidanalysis.ScanWorkspaceProgress(dir, nil)
		patch, err := s.PersistBidAnalysisProgress(ctx, run.TenantID, run.ProjectID, run.TaskID, 0, message, completed)
		if err != nil {
			return err
		}
		if patch == nil {
			return nil
		}
		if err := s.MarkBidAnalysisFailed(ctx, run.TenantID, run.ProjectID, run.TaskID, message); err != nil {
			return err
		}
	}
	if _, err := s.pool.Exec(ctx, `
UPDATE task_runs SET status = $1, error = $2, finished_at = $3
WHERE tenant_id::text = $4 AND project_id::text = $5 AND task_id::text = $6 AND kind = 'bid-analysis'`,
		status, message, endedAt, run.TenantID, run.ProjectID, run.TaskID); err != nil {
		return fmt.Errorf("保存恢复后的招标解析记录: %w", err)
	}
	log.Info("已恢复招标解析任务状态", "task_id", run.TaskID, "status", status)
	return nil
}

func completedBidAnalysisWorkspaceAt(dir string, selectedIDs []string) time.Time {
	if dir == "" || len(selectedIDs) == 0 {
		return time.Time{}
	}
	items := make([]bidanalysis.Item, 0, len(selectedIDs))
	for _, id := range selectedIDs {
		if alias := analysisAlias[id]; alias != "" {
			id = alias
		}
		item, ok := bidanalysis.LookupItem(id)
		if !ok {
			return time.Time{}
		}
		item.Required = true
		items = append(items, item)
	}
	report, err := bidanalysis.ValidateResult(dir, items)
	if err != nil {
		return time.Time{}
	}
	for _, issue := range report.Issues {
		if issue.Severity == "blocking" {
			return time.Time{}
		}
	}
	var lastWritten time.Time
	entries, _ := os.ReadDir(filepath.Join(dir, "items"))
	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		if entry.IsDir() || (ext != ".json" && ext != ".md") {
			continue
		}
		if info, err := entry.Info(); err == nil && info.ModTime().After(lastWritten) {
			lastWritten = info.ModTime()
		}
	}
	return lastWritten
}
