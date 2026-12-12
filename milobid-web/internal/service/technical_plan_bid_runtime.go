package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"milobid-web/internal/service/agent/bidanalysis"
	"milobid-web/internal/store"
)

// PersistBidAnalysisStart 在任务启动时写入 running 状态，
// 这样即使 SSE 丢了，reload load-state 也能看到「解析中」而不是永远「待解析」。
func (s *TechnicalPlanService) PersistBidAnalysisStart(
	ctx context.Context,
	tenantID, projectID, taskID string,
	mode string,
	selectedIDs []string,
	items []map[string]any,
) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	meta, err := s.q.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{
		ProjectID: pid, TenantID: tid,
	})
	if err != nil {
		return err
	}
	extra := map[string]any{}
	if len(meta.Extra) > 0 {
		_ = json.Unmarshal(meta.Extra, &extra)
	}
	if extra == nil {
		extra = map[string]any{}
	}

	tasks, _ := extra["bidAnalysisTasks"].(map[string]any)
	if tasks == nil {
		tasks = map[string]any{}
	}
	for _, item := range items {
		id, _ := item["id"].(string)
		if id == "" {
			continue
		}
		tasks[id] = map[string]any{
			"id":      id,
			"label":   item["label"],
			"status":  "running",
			"content": "",
		}
	}
	extra["bidAnalysisTasks"] = tasks
	extra["bidAnalysisSelectedTaskIds"] = selectedIDs
	extra["bidAnalysisProgress"] = 0
	now := time.Now().UTC().Format(time.RFC3339)
	extra["bidAnalysisTask"] = map[string]any{
		"task_id":    taskID,
		"type":       "bid-analysis",
		"status":     "running",
		"progress":   0,
		"started_at": now,
		"updated_at": now,
		"message":    "正在读取招标文件并准备解析...",
	}
	if mode != "" {
		extra["bidAnalysisMode"] = mode
	}

	raw, _ := json.Marshal(extra)
	return s.q.UpdateTechnicalPlanExtra(ctx, store.UpdateTechnicalPlanExtraParams{
		TenantID: tid, ProjectID: pid, Extra: raw,
	})
}

// BidAnalysisProgressPatch 是增量持久化后用于推送前端的状态补丁。
type BidAnalysisProgressPatch struct {
	Task             map[string]any
	Tasks            map[string]any
	Progress         int
	ProjectOverview  string
	TechRequirements string
}

// PersistBidAnalysisProgress 在招标解析运行中实时写入已完成的解析项和进度。
//
// 仅在当前仍为同一 taskID 且 status == "running" 时更新，避免覆盖已完成/失败或新启动的任务。
func (s *TechnicalPlanService) PersistBidAnalysisProgress(
	ctx context.Context,
	tenantID, projectID, taskID string,
	progress int,
	message string,
	completed map[string]bidanalysis.ItemProgress,
) (*BidAnalysisProgressPatch, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	meta, err := s.q.WithTx(tx).EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{
		ProjectID: pid, TenantID: tid,
	})
	if err != nil {
		return nil, err
	}
	extra := map[string]any{}
	if len(meta.Extra) > 0 {
		_ = json.Unmarshal(meta.Extra, &extra)
	}
	if extra == nil {
		extra = map[string]any{}
	}

	prev, _ := extra["bidAnalysisTask"].(map[string]any)
	if prev == nil || prev["task_id"] != taskID || prev["status"] != "running" {
		return nil, nil
	}

	existing, _ := extra["bidAnalysisTasks"].(map[string]any)
	if existing == nil {
		existing = map[string]any{}
	}

	applyBidAnalysisProgressItems(existing, extra, completed)

	// 按前端选中项实时重算进度，确保顶部进度条与「x / N 项」一致。
	selectedIDs := extractStringSlice(extra["bidAnalysisSelectedTaskIds"])
	effectiveProgress := computeEffectiveBidAnalysisProgress(selectedIDs, existing, progress)
	if strings.TrimSpace(message) == "" {
		message = "招标文件解析进行中"
	}

	taskPayload := map[string]any{
		"task_id":    taskID,
		"type":       "bid-analysis",
		"status":     "running",
		"progress":   effectiveProgress,
		"message":    message,
		"updated_at": time.Now().UTC().Format(time.RFC3339),
	}
	if startedAt, ok := prev["started_at"]; ok {
		taskPayload["started_at"] = startedAt
	}

	extra["bidAnalysisTasks"] = existing
	extra["bidAnalysisProgress"] = effectiveProgress
	extra["bidAnalysisTask"] = taskPayload

	raw, _ := json.Marshal(extra)
	if err := s.q.WithTx(tx).UpdateTechnicalPlanExtra(ctx, store.UpdateTechnicalPlanExtraParams{
		TenantID: tid, ProjectID: pid, Extra: raw,
	}); err != nil {
		return nil, fmt.Errorf("保存招标解析实时进度失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	patch := &BidAnalysisProgressPatch{
		Task:     taskPayload,
		Tasks:    existing,
		Progress: effectiveProgress,
	}
	if v, ok := extra["projectOverview"].(string); ok {
		patch.ProjectOverview = v
	}
	if v, ok := extra["techRequirements"].(string); ok {
		patch.TechRequirements = v
	}
	return patch, nil
}

func applyBidAnalysisProgressItems(existing, extra map[string]any, completed map[string]bidanalysis.ItemProgress) {
	for id, item := range completed {
		if strings.TrimSpace(item.Content) == "" {
			continue
		}
		label := analysisItemLabel[id]
		if label == "" {
			label = item.Label
		}
		if label == "" {
			label = id
		}
		existing[id] = map[string]any{
			"id":      id,
			"label":   label,
			"status":  "success",
			"content": item.Content,
		}
	}

	// 按前端期望的 ID 补一份别名，确保「项目概述」「技术评分要求」等卡片实时点亮。
	for frontID, agentID := range analysisAlias {
		src, ok := completed[agentID]
		if !ok || strings.TrimSpace(src.Content) == "" {
			continue
		}
		label := analysisItemLabel[agentID]
		if label == "" {
			label = src.Label
		}
		existing[frontID] = map[string]any{
			"id":      frontID,
			"label":   label,
			"status":  "success",
			"content": src.Content,
		}
	}

	for dst, srcID := range topLevelFieldSource {
		if src, ok := completed[srcID]; ok && strings.TrimSpace(src.Content) != "" {
			extra[dst] = src.Content
		}
	}
}

func extractStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, elem := range v {
			if s, ok := elem.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func computeEffectiveBidAnalysisProgress(selectedIDs []string, tasks map[string]any, fallback int) int {
	if len(selectedIDs) == 0 {
		if fallback < 0 {
			return 0
		}
		if fallback > 95 {
			return 95
		}
		return fallback
	}
	done := 0
	for _, id := range selectedIDs {
		m, ok := tasks[id].(map[string]any)
		if !ok {
			continue
		}
		st, _ := m["status"].(string)
		if st == "success" || st == "error" {
			done++
		}
	}
	if done == 0 {
		if fallback > 0 && fallback < 95 {
			return fallback
		}
		return 0
	}
	if done >= len(selectedIDs) {
		return 95
	}
	pct := done * 100 / len(selectedIDs)
	if pct < 5 {
		return 5
	}
	if pct > 95 {
		return 95
	}
	return pct
}

// MarkBidAnalysisFailed 在 Agent 失败且无产物时，把 pending/running 项标为 error，
// 避免界面一直显示「待解析」且下一步永远灰掉。
func (s *TechnicalPlanService) MarkBidAnalysisFailed(
	ctx context.Context,
	tenantID, projectID, taskID, message string,
) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	queries := s.q.WithTx(tx)
	meta, err := queries.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{
		ProjectID: pid, TenantID: tid,
	})
	if err != nil {
		return err
	}
	extra := map[string]any{}
	if len(meta.Extra) > 0 {
		_ = json.Unmarshal(meta.Extra, &extra)
	}
	if extra == nil {
		extra = map[string]any{}
	}
	prev, _ := extra["bidAnalysisTask"].(map[string]any)
	if prev["task_id"] != taskID {
		return nil
	}

	if message == "" {
		message = "招标文件解析失败"
	}

	tasks, _ := extra["bidAnalysisTasks"].(map[string]any)
	if tasks == nil {
		tasks = map[string]any{}
	}
	for id, raw := range tasks {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		status, _ := m["status"].(string)
		if status == "success" {
			continue
		}
		m["status"] = "error"
		m["error"] = message
		tasks[id] = m
	}
	extra["bidAnalysisTasks"] = tasks
	now := time.Now().UTC().Format(time.RFC3339)
	task := map[string]any{
		"task_id":      taskID,
		"type":         "bid-analysis",
		"status":       "error",
		"progress":     0,
		"error":        message,
		"message":      message,
		"completed_at": now,
	}
	if prev["started_at"] != nil {
		task["started_at"] = prev["started_at"]
	}
	extra["bidAnalysisTask"] = task

	raw, _ := json.Marshal(extra)
	if err := queries.UpdateTechnicalPlanExtra(ctx, store.UpdateTechnicalPlanExtraParams{
		TenantID: tid, ProjectID: pid, Extra: raw,
	}); err != nil {
		return fmt.Errorf("写入失败状态失败: %w", err)
	}
	return tx.Commit(ctx)
}

// LoadBidAnalysisRuntime 从 extra 取出任务态，供 SSE 最终事件和测试使用。
func (s *TechnicalPlanService) LoadBidAnalysisRuntime(ctx context.Context, tenantID, projectID string) (map[string]any, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	raw, err := s.q.GetTechnicalPlanExtra(ctx, store.GetTechnicalPlanExtraParams{
		TenantID: tid, ProjectID: pid,
	})
	if err != nil {
		return map[string]any{}, nil
	}
	out := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out, nil
}
