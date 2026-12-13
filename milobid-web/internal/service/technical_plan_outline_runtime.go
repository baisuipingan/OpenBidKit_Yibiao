package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"milobid-web/internal/service/agent/outline"
	"milobid-web/internal/store"
)

// PersistOutlineGenerationStart 写入 running 态，供 get-active / load-state / SSE 使用。
func (s *TechnicalPlanService) PersistOutlineGenerationStart(
	ctx context.Context,
	tenantID, projectID, taskID string,
	reference *FoundationReference,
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
	delete(extra, "outlineRecovery")
	now := time.Now().UTC().Format(time.RFC3339)
	task := map[string]any{
		"task_id":    taskID,
		"type":       "outline-generation",
		"status":     "running",
		"progress":   5,
		"logs":       []string{"目录生成任务已启动"},
		"started_at": now,
		"updated_at": now,
		"message":    "目录生成进行中",
	}
	if reference != nil {
		task["foundationReference"] = reference
	}
	extra["outlineGenerationTask"] = task
	raw, _ := json.Marshal(extra)
	return s.q.UpdateTechnicalPlanExtra(ctx, store.UpdateTechnicalPlanExtraParams{
		TenantID: tid, ProjectID: pid, Extra: raw,
	})
}

// MarkOutlineFailed 在空产物或失败时写入 error，避免界面显示 100% 且 0 章。
func (s *TechnicalPlanService) MarkOutlineFailed(
	ctx context.Context,
	tenantID, projectID, taskID, message string,
) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	if message == "" {
		message = "目录生成失败"
	}
	_, err = s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra - 'outlineRecovery', '{outlineGenerationTask}',
      extra->'outlineGenerationTask' ||
      jsonb_build_object('status', 'error', 'progress', 0, 'error', $4::text,
        'message', $4::text, 'logs', jsonb_build_array($4::text), 'completed_at', now())),
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{outlineGenerationTask,task_id}' = $3
  AND extra #>> '{outlineGenerationTask,status}' = 'running'`, tid, pid, taskID, message)
	if err != nil {
		return fmt.Errorf("写入目录失败状态失败: %w", err)
	}
	return nil
}

// DeferGeneratedOutline records a storage failure while retaining the validated final artifact.
func (s *TechnicalPlanService) DeferGeneratedOutline(ctx context.Context, tenantID, projectID, taskID, finalHash string) (bool, error) {
	if finalHash == "" {
		return false, nil
	}
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return false, err
	}
	const message = "目录已生成，保存失败。服务重启后将继续保存。"
	result, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra=jsonb_set(extra, '{outlineGenerationTask}', extra->'outlineGenerationTask' ||
    jsonb_build_object('message', $5::text,
      'logs', coalesce(extra #> '{outlineGenerationTask,logs}', '[]'::jsonb) || jsonb_build_array($5::text))),
    updated_at=now()
WHERE tenant_id=$1 AND project_id=$2
  AND extra #>> '{outlineGenerationTask,task_id}'=$3
  AND extra #>> '{outlineGenerationTask,status}'='running'
  AND extra #>> '{outlineRecovery,word_adjustment,finalHash}'=$4`, tid, pid, taskID, finalHash, message)
	return err == nil && result.RowsAffected() == 1, err
}

func completeGeneratedOutline(ctx context.Context, tx pgx.Tx, tenant, project uuid.UUID, taskID string, nodeCount int) error {
	q := store.New(tx)
	if _, err := q.EnsureGenerationConfig(ctx, store.EnsureGenerationConfigParams{
		ProjectID: project, TenantID: tenant,
	}); err != nil {
		return err
	}
	message := fmt.Sprintf("目录生成完成（%d 个节点）", nodeCount)
	result, err := tx.Exec(ctx, `
UPDATE technical_plan_meta m
SET extra = jsonb_set(m.extra - 'outlineRecovery' - ARRAY[
        'documentAdjustmentEnabled', 'bidDocumentAdjustmentTask', 'documentAdjustmentHistory',
        'documentExportFailure', 'documentAdjustmentSession'], '{outlineGenerationTask}',
      jsonb_build_object('task_id', $3::text, 'type', 'outline-generation', 'status', 'success',
        'progress', 100, 'message', $4::text, 'logs', jsonb_build_array($4::text), 'completed_at', now())
      || CASE WHEN m.extra #> '{outlineGenerationTask,stats,outline}' IS NULL THEN '{}'::jsonb
              ELSE jsonb_build_object('stats', jsonb_build_object('outline', m.extra #> '{outlineGenerationTask,stats,outline}')) END)
      || CASE WHEN m.extra #> '{outlineGenerationTask,foundationReference}' IS NULL THEN '{}'::jsonb
              ELSE jsonb_build_object('documentFoundation', m.extra #> '{outlineGenerationTask,foundationReference}') END,
    outline_word_control_snapshot = jsonb_build_object(
      'minimumWords', coalesce(m.extra #> '{outlineRecovery,minimum_words}', to_jsonb(c.minimum_words)),
      'maximumWords', coalesce(m.extra #> '{outlineRecovery,maximum_words}', to_jsonb(c.maximum_words)),
      'sectionWords', coalesce(m.extra #> '{outlineRecovery,section_words}', to_jsonb(c.section_words))),
    updated_at = now()
FROM technical_plan_generation_config c
WHERE m.tenant_id = $1 AND m.project_id = $2
  AND c.tenant_id = m.tenant_id AND c.project_id = m.project_id
  AND m.extra #>> '{outlineGenerationTask,task_id}' = $3`,
		tenant, project, taskID, message)
	if err != nil {
		return fmt.Errorf("保存目录完成状态失败: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrOutlineSelectionChanged
	}
	_, err = tx.Exec(ctx, `
UPDATE task_runs
SET status='success', error='', finished_at=now(), heartbeat_at=now()
WHERE tenant_id=$1 AND project_id=$2 AND task_id::text=$3 AND kind='outline-generation'`,
		tenant, project, taskID)
	return err
}

// LoadOutlineRuntime 读取目录任务态，供最终 SSE 使用。
func (s *TechnicalPlanService) LoadOutlineRuntime(ctx context.Context, tenantID, projectID string) (map[string]any, error) {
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

// PersistContentGenerationStart 写入正文生成 running 态。
//
// pendingSections 可选：nodeID → {id,title,status}，启动时写入 pending，
// 避免 UI 在成功启动后仍显示全量「待生成」且任务态为空。
func (s *TechnicalPlanService) PersistContentGenerationStart(
	ctx context.Context,
	tenantID, projectID, taskID string,
	pendingSections map[string]any,
	review ...BusinessContentReview,
) error {
	_, err := s.PersistContentGenerationStartWithLayout(ctx, tenantID, projectID, taskID, pendingSections, false, TargetedContentGeneration{}, nil, ContentWordRange{}, nil, review...)
	return err
}

func (s *TechnicalPlanService) PersistContentGenerationStartWithLayout(
	ctx context.Context,
	tenantID, projectID, taskID string,
	pendingSections map[string]any,
	layoutEnabled bool,
	target TargetedContentGeneration,
	imagePlan *ContentImagePlan,
	wordRange ContentWordRange,
	postprocessing *ContentPostprocessing,
	review ...BusinessContentReview,
) (map[string]any, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	if _, err := s.q.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{ProjectID: pid, TenantID: tid}); err != nil {
		return nil, err
	}
	task := map[string]any{
		"task_id": taskID, "type": "content-generation", "status": "running",
		"progress": 5, "logs": []string{"正文生成任务已启动"}, "started_at": time.Now().UTC().Format(time.RFC3339),
	}
	if layoutEnabled {
		task["layout_enabled"] = true
	}
	if len(target.NodeIDs) > 0 {
		task["target"] = target
	}
	if imagePlan != nil {
		task["image_plan"] = imagePlan
	}
	if wordRange.Enabled() {
		task["word_range"] = wordRange
	}
	if postprocessing != nil {
		task["postprocessing"] = postprocessing
	}
	update := map[string]any{"contentGenerationTask": task}
	pendingSections = target.DropRetainedSections(pendingSections)
	if len(pendingSections) > 0 {
		update["contentGenerationSections"] = pendingSections
	}
	if len(review) == 1 {
		update["businessContentReview"] = review[0]
		if review[0].Only {
			task["status"], task["progress"] = "success", 100
			task["logs"] = []string{"商务模版填写完成"}
		}
	}
	raw, err := json.Marshal(update)
	if err != nil {
		return nil, err
	}
	var sectionState []byte
	err = s.pool.QueryRow(ctx, `
UPDATE technical_plan_meta SET extra = (
  CASE WHEN $3::jsonb ? 'businessContentReview' OR (
     $3::jsonb #> '{contentGenerationTask,target}' IS NULL AND
     extra #>> '{contentGenerationTask,task_id}' IS DISTINCT FROM $3::jsonb #>> '{contentGenerationTask,task_id}')
    THEN extra - 'businessAutoFill'
    ELSE extra END) || $3::jsonb ||
    CASE WHEN $3::jsonb #> '{contentGenerationTask,target}' IS NOT NULL AND $3::jsonb ? 'contentGenerationSections'
      THEN jsonb_build_object('contentGenerationSections',
        COALESCE(extra->'contentGenerationSections','{}'::jsonb) || ($3::jsonb->'contentGenerationSections'))
      ELSE '{}'::jsonb END,
  updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
RETURNING COALESCE(extra->'contentGenerationSections','{}'::jsonb)`, tid, pid, raw).Scan(&sectionState)
	if err != nil {
		return nil, err
	}
	var sections map[string]any
	err = json.Unmarshal(sectionState, &sections)
	return sections, err
}

// PersistOutlineGenerationProgress advances the currently registered outline task.
func (s *TechnicalPlanService) PersistOutlineGenerationProgress(
	ctx context.Context, tenantID, projectID, taskID, message string, progress int,
) (map[string]any, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	var raw []byte
	err = s.pool.QueryRow(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{outlineGenerationTask}', extra->'outlineGenerationTask' ||
  jsonb_build_object(
    'progress', GREATEST(COALESCE((extra->'outlineGenerationTask'->>'progress')::int, 0), $4::int),
    'message', $5::text,
    'updated_at', now(),
    'logs', CASE
      WHEN jsonb_array_length(COALESCE(extra->'outlineGenerationTask'->'logs', '[]'::jsonb)) > 0
        AND extra->'outlineGenerationTask'->'logs'->>(jsonb_array_length(extra->'outlineGenerationTask'->'logs') - 1) = $5::text
      THEN COALESCE(extra->'outlineGenerationTask'->'logs', '[]'::jsonb)
      ELSE COALESCE(extra->'outlineGenerationTask'->'logs', '[]'::jsonb) || jsonb_build_array($5::text)
    END)),
  updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
  AND extra->'outlineGenerationTask'->>'task_id' = $3
  AND extra->'outlineGenerationTask'->>'status' = 'running'
RETURNING extra->'outlineGenerationTask'
`, tid, pid, taskID, progress, message).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var task map[string]any
	err = json.Unmarshal(raw, &task)
	return task, err
}

func (s *TechnicalPlanService) PersistOutlineWordAdjustment(
	ctx context.Context, tenantID, projectID, taskID string, status outline.WordAdjustmentStatus,
) (map[string]any, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	stats, err := json.Marshal(status)
	if err != nil {
		return nil, err
	}
	var raw []byte
	err = s.pool.QueryRow(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{outlineGenerationTask,stats}',
    coalesce(extra #> '{outlineGenerationTask,stats}', '{}'::jsonb) || jsonb_build_object('outline', $4::jsonb)),
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{outlineGenerationTask,task_id}' = $3
  AND extra #>> '{outlineGenerationTask,status}' = 'running'
RETURNING extra->'outlineGenerationTask'
`, tid, pid, taskID, stats).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var task map[string]any
	err = json.Unmarshal(raw, &task)
	return task, err
}
