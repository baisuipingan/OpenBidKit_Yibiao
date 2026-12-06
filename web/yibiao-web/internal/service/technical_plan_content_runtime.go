package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/imageplan"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/textutil"
	"github.com/patrick/yibiao-web/internal/store"
)

// TargetedContentGeneration records the selected chapters and their retry instruction.
type TargetedContentGeneration struct {
	NodeIDs         []string `json:"nodeIds"`
	Requirement     string   `json:"requirement,omitempty"`
	RetainedNodeIDs []string `json:"retainedNodeIds,omitempty"`
}

// RetainsExistingBody keeps an already-written section visible until its replacement is accepted.
func (t TargetedContentGeneration) RetainsExistingBody(nodeID string) bool {
	return slices.Contains(t.RetainedNodeIDs, nodeID)
}

func (t TargetedContentGeneration) DropRetainedSections(sections map[string]any) map[string]any {
	if len(t.RetainedNodeIDs) == 0 {
		return sections
	}
	filtered := maps.Clone(sections)
	for _, id := range t.RetainedNodeIDs {
		delete(filtered, id)
	}
	return filtered
}

// ContentImagePlan keeps the original allocations and HTML image instructions for retries.
type ContentImagePlan struct {
	Plan      imageplan.Plan `json:"plan"`
	HTMLTypes string         `json:"htmlTypes,omitempty"`
}

type ContentPostprocessing struct {
	Audit            bool   `json:"audit,omitempty"`
	TableRequirement string `json:"tableRequirement"`
}

func SavedContentPostprocessing(task map[string]any) (ContentPostprocessing, bool) {
	raw, ok := task["postprocessing"].(map[string]any)
	audit, _ := raw["audit"].(bool)
	requirement, _ := raw["tableRequirement"].(string)
	return ContentPostprocessing{Audit: audit, TableRequirement: requirement}, ok
}

func (p ContentPostprocessing) CleanTables() bool {
	return p.TableRequirement == "none"
}

type ContentWordRange struct {
	Minimum int `json:"minimum,omitempty"`
	Maximum int `json:"maximum,omitempty"`
}

func SavedContentWordRange(task map[string]any) ContentWordRange {
	raw, _ := task["word_range"].(map[string]any)
	minimum, _ := raw["minimum"].(float64)
	maximum, _ := raw["maximum"].(float64)
	return ContentWordRange{Minimum: int(minimum), Maximum: int(maximum)}
}

func (r ContentWordRange) Enabled() bool {
	return r.Minimum > 0 || r.Maximum > 0
}

func SavedContentImagePlan(task map[string]any) (*ContentImagePlan, error) {
	if task["image_plan"] == nil {
		return nil, nil
	}
	raw, err := json.Marshal(task["image_plan"])
	if err != nil {
		return nil, err
	}
	var snapshot ContentImagePlan
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func ContentGenerationTarget(task map[string]any) TargetedContentGeneration {
	var target TargetedContentGeneration
	raw, _ := task["target"].(map[string]any)
	ids, _ := raw["nodeIds"].([]any)
	for _, item := range ids {
		if id, ok := item.(string); ok && id != "" {
			target.NodeIDs = append(target.NodeIDs, id)
		}
	}
	retained, _ := raw["retainedNodeIds"].([]any)
	for _, item := range retained {
		if id, ok := item.(string); ok && slices.Contains(target.NodeIDs, id) {
			target.RetainedNodeIDs = append(target.RetainedNodeIDs, id)
		}
	}
	target.Requirement, _ = raw["requirement"].(string)
	return target
}

// PersistContentGenerationCheckpoint updates the run and its last complete sections together.
func (s *TechnicalPlanService) PersistContentGenerationCheckpoint(
	ctx context.Context, tenantID, projectID, taskID, status string, progress int,
	sections map[string]any, completed map[string]string, restoration *content.OriginalRestorationStats,
) (task, sectionState map[string]any, err error) {
	var message string
	var allowed []string
	switch status {
	case "paused":
		message, allowed = "正文生成已暂停", []string{"running"}
	case "success":
		message, allowed = "正文生成已完成", []string{"paused", "interrupted", "error"}
	default:
		return nil, nil, fmt.Errorf("未知正文生成状态: %s", status)
	}
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		meta, err := s.q.WithTx(tx).EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{
			ProjectID: pid, TenantID: tid,
		})
		if err != nil {
			return err
		}
		extra := map[string]any{}
		if err := json.Unmarshal(meta.Extra, &extra); err != nil {
			return err
		}
		task, _ = extra["contentGenerationTask"].(map[string]any)
		if task["task_id"] != taskID {
			return fmt.Errorf("正文生成任务已变更")
		}
		task["status"] = status
		task["progress"] = progress
		task["message"] = message
		task["logs"] = append(contentTaskLogs(task), message)
		delete(task, "error")
		delete(task, "completed_at")
		if status == "success" {
			task["completed_at"] = time.Now().UTC().Format(time.RFC3339)
		}
		for _, value := range sections {
			if section, ok := value.(map[string]any); ok && section["status"] == "running" {
				section["status"] = "pending"
			}
		}
		setOriginalRestorationStats(task, meta.OriginalPlanMarkdownHash, restoration)
		target := ContentGenerationTarget(task)
		sectionState = sections
		if status == "paused" {
			sections = target.DropRetainedSections(sections)
		}
		if len(target.NodeIDs) > 0 {
			sectionState, _ = extra["contentGenerationSections"].(map[string]any)
			if sectionState == nil {
				sectionState = make(map[string]any)
			}
			maps.Copy(sectionState, sections)
		}
		extra["contentGenerationSections"] = sectionState
		if status == "paused" {
			if review, ok := extra["businessContentReview"].(map[string]any); ok && review["task_id"] == taskID {
				delete(review, "auto_answer_at")
			}
		}
		raw, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		for nodeID, body := range completed {
			if status == "paused" && target.RetainsExistingBody(nodeID) {
				continue
			}
			if _, err := tx.Exec(ctx, `
UPDATE technical_plan_outline_nodes SET content = $4, updated_at = now()
WHERE project_id = $1 AND tenant_id = $2 AND node_id = $3
`, pid, tid, nodeID, body); err != nil {
				return err
			}
		}
		if err := s.q.WithTx(tx).UpdateTechnicalPlanExtra(ctx, store.UpdateTechnicalPlanExtraParams{
			ProjectID: pid, TenantID: tid, Extra: raw,
		}); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `
UPDATE task_runs SET status = $4, error = '', heartbeat_at = now(), finished_at = now()
WHERE project_id = $1 AND tenant_id = $2 AND task_id = $3 AND kind = 'content-generation' AND status = ANY($5::text[])
`, pid, tid, taskID, status, allowed)
		if err == nil && result.RowsAffected() != 1 {
			return fmt.Errorf("正文任务运行记录已变更")
		}
		return err
	})
	return task, sectionState, err
}

func contentTaskLogs(task map[string]any) []string {
	var logs []string
	if previous, ok := task["logs"].([]any); ok {
		for _, item := range previous {
			if line, ok := item.(string); ok {
				logs = append(logs, line)
			}
		}
	}
	return logs
}

// PersistContentGenerationProgress 增量写入正文进度（小节状态 + 任务进度）。
//
// sections contains the current run's progress. The result includes all project sections for SSE.
func (s *TechnicalPlanService) PersistContentGenerationProgress(
	ctx context.Context,
	tenantID, projectID, taskID string,
	progress int,
	logLine string,
	sections map[string]any,
) (map[string]any, error) {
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

	prev, _ := extra["contentGenerationTask"].(map[string]any)
	if prev["task_id"] != taskID || prev["status"] != "running" {
		return nil, nil
	}
	logs := contentTaskLogs(prev)
	if logLine != "" {
		logs = append(logs, logLine)
		if len(logs) > 40 {
			logs = logs[len(logs)-30:]
		}
	}
	if progress < 5 {
		progress = 5
	}
	if progress > 99 {
		progress = 99
	}
	task := prev
	task["progress"] = progress
	task["logs"] = logs
	if task["started_at"] == nil {
		task["started_at"] = time.Now().UTC().Format(time.RFC3339)
	}
	update := map[string]any{"contentGenerationTask": task}
	if sections != nil {
		update["contentGenerationSections"] = sections
	}
	raw, err := json.Marshal(update)
	if err != nil {
		return nil, err
	}
	var sectionState []byte
	err = tx.QueryRow(ctx, `
UPDATE technical_plan_meta SET extra = extra || $4::jsonb ||
  CASE WHEN extra #> '{contentGenerationTask,target}' IS NOT NULL AND $4::jsonb ? 'contentGenerationSections'
    THEN jsonb_build_object('contentGenerationSections',
      COALESCE(extra->'contentGenerationSections','{}'::jsonb) || ($4::jsonb->'contentGenerationSections'))
    ELSE '{}'::jsonb END,
  updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND extra #>> '{contentGenerationTask,task_id}' = $3
  AND extra #>> '{contentGenerationTask,status}' = 'running'
RETURNING COALESCE(extra->'contentGenerationSections','{}'::jsonb)`, tid, pid, taskID, raw).Scan(&sectionState)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var persisted map[string]any
	if err := json.Unmarshal(sectionState, &persisted); err != nil {
		return nil, err
	}
	return persisted, tx.Commit(ctx)
}

// PersistContentGenerationSuccess 写入正文成功态与小节 success 映射。
func (s *TechnicalPlanService) PersistContentGenerationSuccess(
	ctx context.Context,
	tenantID, projectID, taskID string,
	sections map[string]any,
	written int,
) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	if _, err := s.q.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{ProjectID: pid, TenantID: tid}); err != nil {
		return err
	}
	extra := map[string]any{}
	if sections == nil {
		built, n, buildErr := s.BuildContentSectionsFromNodes(ctx, tenantID, projectID)
		if buildErr == nil {
			sections = built
			if written <= 0 {
				written = n
			}
		}
	}
	msg := fmt.Sprintf("正文生成完成（%d 节）", written)
	extra["contentGenerationTask"] = map[string]any{
		"task_id":      taskID,
		"type":         "content-generation",
		"status":       "success",
		"progress":     100,
		"message":      msg,
		"logs":         []string{msg},
		"completed_at": time.Now().UTC().Format(time.RFC3339),
	}
	if sections != nil {
		extra["contentGenerationSections"] = sections
	}
	raw, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = extra || $3::jsonb || jsonb_build_object('contentGenerationTask',
  CASE WHEN extra #>> '{contentGenerationTask,task_id}' = $3::jsonb #>> '{contentGenerationTask,task_id}'
       AND (extra #>> '{contentGenerationTask,layout_enabled}' = 'true'
            OR extra #> '{contentGenerationTask,stats,content,consistency_issue_details}' IS NOT NULL
            OR extra #> '{contentGenerationTask,target}' IS NOT NULL OR extra #> '{contentGenerationTask,image_plan}' IS NOT NULL
            OR extra #> '{contentGenerationTask,word_range}' IS NOT NULL
            OR extra #> '{contentGenerationTask,postprocessing}' IS NOT NULL)
    THEN ((extra->'contentGenerationTask') - ARRAY['error', 'progress_detail']::text[]) ||
        ($3::jsonb->'contentGenerationTask') ||
        jsonb_build_object('logs', COALESCE(extra #> '{contentGenerationTask,logs}', '[]'::jsonb) ||
          ($3::jsonb #> '{contentGenerationTask,logs}'))
    ELSE $3::jsonb->'contentGenerationTask' END) ||
  CASE WHEN extra #>> '{contentGenerationTask,task_id}' = $3::jsonb #>> '{contentGenerationTask,task_id}'
             AND extra #> '{contentGenerationTask,target}' IS NOT NULL AND $3::jsonb ? 'contentGenerationSections'
    THEN jsonb_build_object('contentGenerationSections', COALESCE(extra->'contentGenerationSections','{}'::jsonb) ||
      COALESCE((SELECT jsonb_object_agg(key, value) FROM jsonb_each($3::jsonb->'contentGenerationSections')
                WHERE (extra #> '{contentGenerationTask,target,nodeIds}') ? key), '{}'::jsonb))
    ELSE '{}'::jsonb END,
  updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
  AND COALESCE(extra #>> '{contentGenerationTask,task_id}', extra #>> '{contentGenerationTask,taskId}',
      $3::jsonb #>> '{contentGenerationTask,task_id}') = $3::jsonb #>> '{contentGenerationTask,task_id}'`, tid, pid, raw)
	return err
}

// PersistContentGenerationInterrupted 把僵尸 running 标成 interrupted/error，允许重新生成。
func (s *TechnicalPlanService) PersistContentGenerationInterrupted(
	ctx context.Context,
	tenantID, projectID, taskID, message string,
) (bool, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return false, err
	}
	if message == "" {
		message = "正文生成已中断，可重新生成"
	}
	result, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = extra || jsonb_build_object('contentGenerationTask',
    (extra->'contentGenerationTask') || jsonb_build_object(
      'task_id', $3::text, 'type', 'content-generation', 'status', 'interrupted', 'progress', 0,
      'error', $4::text, 'message', $4::text, 'completed_at', $5::text,
      'logs', CASE WHEN jsonb_typeof(extra #> '{contentGenerationTask,logs}') = 'array'
                THEN extra #> '{contentGenerationTask,logs}' ELSE '[]'::jsonb END || jsonb_build_array($4::text)
    )) ||
  CASE WHEN jsonb_typeof(extra->'contentGenerationSections') = 'object'
    THEN jsonb_build_object('contentGenerationSections',
      (extra->'contentGenerationSections') ||
      COALESCE((SELECT jsonb_object_agg(key, value || '{"status":"pending"}'::jsonb)
                FROM jsonb_each(extra->'contentGenerationSections')
                WHERE value->>'status' = 'running' AND COALESCE(value->>'content', '') !~ '[^[:space:]]'
                  AND (extra #> '{contentGenerationTask,target,nodeIds}' IS NULL
                    OR (extra #> '{contentGenerationTask,target,nodeIds}') ? key)), '{}'::jsonb))
    ELSE '{}'::jsonb END,
  updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
  AND COALESCE(extra #>> '{contentGenerationTask,task_id}', extra #>> '{contentGenerationTask,taskId}') = $3
  AND extra #>> '{contentGenerationTask,status}' IN ('running', 'pausing')`, tid, pid, taskID, message, time.Now().UTC().Format(time.RFC3339))
	return err == nil && result.RowsAffected() == 1, err
}

// PersistContentGenerationFailed 写入正文失败态。
func (s *TechnicalPlanService) PersistContentGenerationFailed(
	ctx context.Context,
	tenantID, projectID, taskID, message string,
) error {
	return s.persistContentGenerationFailed(ctx, tenantID, projectID, taskID, message, "")
}

func (s *TechnicalPlanService) PersistContentSaveFailed(ctx context.Context, tenantID, projectID, taskID, message string) error {
	return s.persistContentGenerationFailed(ctx, tenantID, projectID, taskID, message, "saving")
}

func (s *TechnicalPlanService) persistContentGenerationFailed(ctx context.Context, tenantID, projectID, taskID, message, phase string) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	if _, err := s.q.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{ProjectID: pid, TenantID: tid}); err != nil {
		return err
	}
	extra := map[string]any{}
	if message == "" {
		message = "正文生成失败"
	}
	extra["contentGenerationTask"] = map[string]any{
		"task_id":      taskID,
		"type":         "content-generation",
		"status":       "error",
		"progress":     0,
		"error":        message,
		"message":      message,
		"logs":         []string{message},
		"completed_at": time.Now().UTC().Format(time.RFC3339),
	}
	raw, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = extra || $3::jsonb || jsonb_build_object('contentGenerationTask',
  CASE WHEN extra #>> '{contentGenerationTask,task_id}' = $3::jsonb #>> '{contentGenerationTask,task_id}'
       AND (extra #> '{contentGenerationTask,stats}' IS NOT NULL OR $4::text <> ''
            OR extra #>> '{contentGenerationTask,layout_enabled}' = 'true'
            OR extra #> '{contentGenerationTask,target}' IS NOT NULL OR extra #> '{contentGenerationTask,image_plan}' IS NOT NULL
            OR extra #> '{contentGenerationTask,word_range}' IS NOT NULL
            OR extra #> '{contentGenerationTask,postprocessing}' IS NOT NULL)
    THEN ((extra->'contentGenerationTask') - ARRAY['error', 'progress_detail']::text[]) ||
        ($3::jsonb->'contentGenerationTask') ||
        jsonb_build_object('logs', COALESCE(extra #> '{contentGenerationTask,logs}', '[]'::jsonb) ||
          ($3::jsonb #> '{contentGenerationTask,logs}')) ||
        CASE WHEN $4::text <> '' THEN jsonb_build_object('stats',
          COALESCE(extra #> '{contentGenerationTask,stats}', '{}'::jsonb) ||
          jsonb_build_object('content', COALESCE(extra #> '{contentGenerationTask,stats,content}', '{}'::jsonb) ||
            jsonb_build_object('phase', $4::text))) ELSE '{}'::jsonb END
    ELSE $3::jsonb->'contentGenerationTask' END) ||
  CASE WHEN extra #>> '{contentGenerationTask,task_id}' = $3::jsonb #>> '{contentGenerationTask,task_id}'
             AND extra #> '{contentGenerationTask,target}' IS NOT NULL
    THEN jsonb_build_object('contentGenerationSections',
      COALESCE(extra->'contentGenerationSections','{}'::jsonb) ||
      COALESCE((SELECT jsonb_object_agg(key, value || jsonb_build_object(
        'status','error', 'error', COALESCE(NULLIF(value->>'error',''), $3::jsonb #>> '{contentGenerationTask,error}')))
        FROM jsonb_each(COALESCE(extra->'contentGenerationSections','{}'::jsonb))
        WHERE (extra #> '{contentGenerationTask,target,nodeIds}') ? key
          AND NOT COALESCE((extra #> '{contentGenerationTask,target,retainedNodeIds}') ? key, false)
          AND value->>'status' IS DISTINCT FROM 'success'), '{}'::jsonb))
    ELSE '{}'::jsonb END,
  updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
  AND COALESCE(extra #>> '{contentGenerationTask,task_id}', extra #>> '{contentGenerationTask,taskId}',
      $3::jsonb #>> '{contentGenerationTask,task_id}') = $3::jsonb #>> '{contentGenerationTask,task_id}'`, tid, pid, raw, phase)
	return err
}

// BuildContentSectionsFromNodes 从目录节点正文构造 contentGenerationSections。
func (s *TechnicalPlanService) BuildContentSectionsFromNodes(
	ctx context.Context,
	tenantID, projectID string,
) (map[string]any, int, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, 0, err
	}
	nodes, err := s.q.ListOutlineNodes(ctx, store.ListOutlineNodesParams{
		ProjectID: pid, TenantID: tid,
	})
	if err != nil {
		return nil, 0, err
	}
	hasChild := map[string]bool{}
	for _, n := range nodes {
		if n.ParentNodeID != nil {
			hasChild[n.ParentNodeID.String()] = true
		}
	}
	out := map[string]any{}
	written := 0
	for _, n := range nodes {
		id := n.NodeID.String()
		if hasChild[id] {
			continue
		}
		source := strings.TrimSpace(n.Content)
		plain := source
		status := "pending"
		body, marked, parseErr := openxml.DecodeRestrictedBody(source)
		if marked && parseErr == nil {
			plain = body.Text
		}
		if (marked && parseErr == nil) || (!marked && len([]rune(source)) > 50) {
			status = "success"
			written++
		}
		entry := map[string]any{
			"id":      id,
			"title":   n.Title,
			"status":  status,
			"content": content.SectionPreview(source, plain),
		}
		if words := textutil.CountReadableWords(plain); words > 0 {
			entry["words"] = words
		}
		out[id] = entry
	}
	return out, written, nil
}

// ContentTaskSnapshot 是 meta 里正文任务的精简视图。
type ContentTaskSnapshot struct {
	TaskID string
	Status string
}

// LoadContentTaskSnapshot 读取 contentGenerationTask。
func (s *TechnicalPlanService) LoadContentTaskSnapshot(
	ctx context.Context,
	tenantID, projectID string,
) (*ContentTaskSnapshot, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	raw, err := s.q.GetTechnicalPlanExtra(ctx, store.GetTechnicalPlanExtraParams{
		TenantID: tid, ProjectID: pid,
	})
	if err != nil || len(raw) == 0 {
		return nil, nil
	}
	extra := map[string]any{}
	if err := json.Unmarshal(raw, &extra); err != nil {
		return nil, nil
	}
	task, _ := extra["contentGenerationTask"].(map[string]any)
	if task == nil {
		return nil, nil
	}
	id, _ := task["task_id"].(string)
	if id == "" {
		id, _ = task["taskId"].(string)
	}
	status, _ := task["status"].(string)
	if id == "" {
		return nil, nil
	}
	return &ContentTaskSnapshot{TaskID: id, Status: status}, nil
}

// ListProjectsWithRunningContentTask 列出 meta 中正文仍标为 running 的项目。
func (s *TechnicalPlanService) ListProjectsWithRunningContentTask(ctx context.Context) ([]struct {
	TenantID  string
	ProjectID string
	TaskID    string
	Targeted  bool
}, error) {
	rows, err := s.pool.Query(ctx, `
SELECT tenant_id::text, project_id::text,
       COALESCE(extra->'contentGenerationTask'->>'task_id', extra->'contentGenerationTask'->>'taskId', '') AS task_id,
       extra #> '{contentGenerationTask,target}' IS NOT NULL AS targeted
  FROM technical_plan_meta
 WHERE extra->'contentGenerationTask'->>'status' IN ('running', 'pausing')
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]struct {
		TenantID  string
		ProjectID string
		TaskID    string
		Targeted  bool
	}, 0)
	for rows.Next() {
		var tenantID, projectID, taskID string
		var targeted bool
		if err := rows.Scan(&tenantID, &projectID, &taskID, &targeted); err != nil {
			continue
		}
		out = append(out, struct {
			TenantID  string
			ProjectID string
			TaskID    string
			Targeted  bool
		}{TenantID: tenantID, ProjectID: projectID, TaskID: taskID, Targeted: targeted})
	}
	return out, rows.Err()
}

// PersistOriginalRestorationStats attaches verified source coverage to the current task.
func (s *TechnicalPlanService) PersistOriginalRestorationStats(
	ctx context.Context, tenantID, projectID, taskID string, stats *content.OriginalRestorationStats,
) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := s.q.WithTx(tx)
		meta, err := queries.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{
			ProjectID: pid, TenantID: tid,
		})
		if err != nil {
			return err
		}
		var extra map[string]any
		if err := json.Unmarshal(meta.Extra, &extra); err != nil {
			return err
		}
		task, _ := extra["contentGenerationTask"].(map[string]any)
		if task["task_id"] != taskID || !setOriginalRestorationStats(task, meta.OriginalPlanMarkdownHash, stats) {
			return nil
		}
		raw, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		return queries.UpdateTechnicalPlanExtra(ctx, store.UpdateTechnicalPlanExtraParams{
			ProjectID: pid, TenantID: tid, Extra: raw,
		})
	})
}

func setOriginalRestorationStats(task map[string]any, sourceHash string, restoration *content.OriginalRestorationStats) bool {
	if restoration == nil || sourceHash != restoration.SourceHash {
		return false
	}
	stats, _ := task["stats"].(map[string]any)
	if stats == nil {
		stats = make(map[string]any)
		task["stats"] = stats
	}
	contentStats, _ := stats["content"].(map[string]any)
	if contentStats == nil {
		contentStats = make(map[string]any)
		stats["content"] = contentStats
	}
	if task["status"] == "success" {
		contentStats["phase"] = "done"
	} else if contentStats["phase"] == nil {
		contentStats["phase"] = "generating"
	}
	contentStats["original_restoration"] = restoration
	return true
}
