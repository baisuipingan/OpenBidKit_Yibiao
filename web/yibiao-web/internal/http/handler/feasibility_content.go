package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/feasibility"
	"github.com/patrick/yibiao-web/internal/store"
)

type feasibilityAdjustmentStats struct {
	Requirement string `json:"requirement"`
	Summary     string `json:"summary"`
}

type feasibilityContentStats struct {
	Phase           string                      `json:"phase"`
	ReviewNodeIDs   []string                    `json:"reviewNodeIds"`
	ReviewedNodeIDs []string                    `json:"reviewedNodeIds"`
	DraftHashes     map[string]string           `json:"draftHashes,omitempty"`
	Adjustment      *feasibilityAdjustmentStats `json:"adjustment,omitempty"`
}

// RecoverContentOnStartup makes saved drafts and review checkpoints resumable.
// Content workers run in the API process and cannot survive its restart.
func (h *Feasibility) RecoverContentOnStartup(ctx context.Context) error {
	const message = "上次正文生成因服务重启而暂停，可点击继续恢复。"
	_, err := h.pool.Exec(ctx, `UPDATE feasibility_reports
SET tasks = jsonb_set(tasks, '{contentTask}', (tasks->'contentTask') - 'error' || jsonb_build_object(
    'status', 'paused', 'updated_at', now(),
    'logs', (CASE WHEN jsonb_typeof(tasks #> '{contentTask,logs}') = 'array'
                  THEN tasks #> '{contentTask,logs}' ELSE '[]'::jsonb END) || jsonb_build_array($1::text)
)), updated_at = now()
WHERE tasks #>> '{contentTask,status}' IN ('running', 'pausing')`, message)
	return err
}

func (h *Feasibility) StartContent(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	var request struct {
		OnlyMissing bool `json:"onlyMissing"`
		Resume      bool `json:"resume"`
	}
	if err := c.Bind(&request); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	ctx := c.Request().Context()
	report, err := h.q.GetFeasibilityReport(ctx, store.GetFeasibilityReportParams{TenantID: tenantID, ProjectID: projectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.BadRequest("请先生成报告目录")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	if strings.TrimSpace(report.KeyParametersMarkdown) == "" {
		return httpx.BadRequest("请先保存关键参数")
	}
	var outline map[string]any
	if len(report.OutlineData) > 0 {
		if err := json.Unmarshal(report.OutlineData, &outline); err != nil {
			return httpx.Internal(err)
		}
	}
	chapters := feasibility.Chapters(outline)
	if len(chapters) == 0 {
		return httpx.BadRequest("请先生成报告目录")
	}
	provider, model, err := h.settings.Provider(ctx, tenantID.String())
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}
	references, err := h.feasibilityKnowledgeRows(ctx, tenantID, projectID, report.ReferenceDocumentIds, math.MaxInt32)
	if err != nil {
		return httpx.Internal(err)
	}
	knowledge := make([]feasibility.KnowledgeContent, 0, len(references))
	for _, reference := range references {
		body := strings.TrimSpace(reference.Content)
		if body == "" {
			continue
		}
		knowledge = append(knowledge, feasibility.KnowledgeContent{
			ID:    reference.DocumentID.String() + "::" + reference.ItemID,
			Title: reference.Title, Summary: reference.Resume, Content: body,
		})
	}

	updatedOutline := report.OutlineData
	if !request.Resume && !request.OnlyMissing {
		updatedOutline, _, err = feasibility.OutlineWithoutContent(report.OutlineData)
		if err != nil {
			return httpx.Internal(err)
		}
		if err := json.Unmarshal(updatedOutline, &outline); err != nil {
			return httpx.Internal(err)
		}
		chapters = feasibility.Chapters(outline)
	}

	now := time.Now().UTC()
	task := feasibilityTask{
		ID: uuid.NewString(), Type: "feasibility-content", Status: "running",
		Logs: []string{"开始生成报告正文"}, StartedAt: now, UpdatedAt: now,
	}
	task.Stats = &feasibilityContentStats{Phase: "generating", ReviewNodeIDs: []string{}, ReviewedNodeIDs: []string{}}
	var previous struct {
		Content *feasibilityTask `json:"contentTask"`
	}
	if request.Resume {
		_ = json.Unmarshal(report.Tasks, &previous)
		if previous.Content != nil && previous.Content.Stats != nil {
			task.Stats = previous.Content.Stats
			task.Progress = previous.Content.Progress
		}
		if task.Stats.Phase == "human-writing" {
			task.Logs = []string{"继续自然化审校"}
		} else {
			task.Logs = []string{"继续生成未完成的报告正文"}
		}
	}
	if task.Stats.DraftHashes == nil {
		task.Stats.DraftHashes = make(map[string]string)
	}
	for _, chapter := range chapters {
		if strings.TrimSpace(chapter.Content) == "" && !slices.Contains(task.Stats.ReviewNodeIDs, chapter.ID) {
			task.Stats.ReviewNodeIDs = append(task.Stats.ReviewNodeIDs, chapter.ID)
		}
	}
	raw, _ := json.Marshal(task)
	tag, err := h.pool.Exec(ctx, `UPDATE feasibility_reports
SET outline_data = $2::jsonb, tasks = jsonb_set(tasks - 'humanWritingTask', '{contentTask}', $3::jsonb), updated_at = now()
WHERE id = $1 AND outline_data = $4::jsonb AND project_info = $5::jsonb AND analysis_markdown = $6
  AND key_parameters_markdown = $7 AND reference_document_ids = $8
  AND (NOT $9 OR tasks #>> '{contentTask,task_id}' = $11 AND (
    tasks #>> '{contentTask,status}' IN ('paused', 'error') OR
    (tasks #>> '{contentTask,updated_at}')::timestamptz <= $10
  ))
  AND NOT EXISTS (
    SELECT 1 FROM jsonb_each(tasks) AS item(key, value)
    WHERE (
      value->>'status' IN ('running', 'pausing')
      AND COALESCE(value->>'updated_at', value->>'started_at')::timestamptz > $10
    ) OR (value->>'status' = 'paused' AND NOT ($9 AND key = 'contentTask'))
  )`, report.ID, updatedOutline, raw, report.OutlineData, report.ProjectInfo, report.AnalysisMarkdown,
		report.KeyParametersMarkdown, report.ReferenceDocumentIds, request.Resume, now.Add(-feasibilityTaskTimeout), contentTaskID(previous.Content))
	if err != nil {
		return httpx.Internal(err)
	}
	if tag.RowsAffected() != 1 {
		return httpx.Conflict("TASK_CHANGED", "可研资料或任务状态已变化，请重新加载后再试")
	}
	scope := events.Scope{TenantID: tenantID.String(), ProjectID: projectID.String()}
	h.publishFeasibilityTask(scope, "contentTask", task, map[string]any{"outlineData": updatedOutline})
	spec := agent.TextTaskSpec{TenantID: scope.TenantID, ProjectID: scope.ProjectID, Provider: provider, Model: model}
	go h.runContent(scope, report, task, outline, chapters, knowledge, spec)
	return httpx.OK(c, map[string]any{"task": json.RawMessage(raw), "outlineData": updatedOutline, "success": true})
}

func contentTaskID(task *feasibilityTask) string {
	if task == nil {
		return ""
	}
	return task.ID
}

func (h *Feasibility) PauseContent(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	var raw []byte
	err = h.pool.QueryRow(c.Request().Context(), `UPDATE feasibility_reports
SET tasks = jsonb_set(tasks, '{contentTask,status}', '"pausing"'), updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND tasks #>> '{contentTask,status}' IN ('running', 'pausing')
RETURNING tasks->'contentTask'`, tenantID, projectID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.Conflict("TASK_CHANGED", "当前没有可以暂停的正文生成任务")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	var task feasibilityTask
	if err := json.Unmarshal(raw, &task); err != nil {
		return httpx.Internal(err)
	}
	return feasibilityTaskStarted(c, task)
}

func (h *Feasibility) runContent(scope events.Scope, report store.FeasibilityReport, task feasibilityTask, outline map[string]any, chapters []feasibility.Chapter, knowledge []feasibility.KnowledgeContent, spec agent.TextTaskSpec) {
	ctx := context.Background()
	active, err := h.generateContentChapters(ctx, scope, report, &task, outline, chapters, knowledge, spec)
	if err == nil && active {
		active, err = h.reviewContentChapters(ctx, scope, report, &task, outline, spec)
	}
	if err == nil && active {
		task.Status, task.Progress, task.Stats.Phase = "success", 100, "done"
		task.Logs = append(task.Logs, "报告正文和自然化审校已完成")
		_, err = h.checkpointContent(ctx, scope, report.ID, &task, outline)
	}
	if err != nil {
		failCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		h.failFeasibilityTask(failCtx, scope, report.ID, "contentTask", task, err)
	}
}

func (h *Feasibility) generateContentChapters(ctx context.Context, scope events.Scope, report store.FeasibilityReport, task *feasibilityTask, outline map[string]any, chapters []feasibility.Chapter, knowledge []feasibility.KnowledgeContent, spec agent.TextTaskSpec) (bool, error) {
	if task.Stats.Phase == "human-writing" {
		return true, nil
	}
	words := max(200, int(report.TargetWords)/len(chapters))
	completed := 0
	for _, chapter := range chapters {
		if strings.TrimSpace(chapter.Content) != "" {
			completed++
		}
	}
	for _, chapter := range chapters {
		if strings.TrimSpace(chapter.Content) != "" {
			continue
		}
		task.Progress = 5 + completed*65/len(chapters)
		task.Logs = append(task.Logs, "正在撰写："+chapter.Title)
		active, err := h.checkpointContent(ctx, scope, report.ID, task, outline)
		if !active || err != nil {
			return false, err
		}
		markdown, err := feasibility.GenerateChapter(ctx, h.agent, spec, chapter, report.ProjectInfo, report.AnalysisMarkdown, report.KeyParametersMarkdown, knowledge, words)
		if err != nil {
			return false, err
		}
		if !updateOutlineNodeContent(outline, chapter.ID, markdown) {
			return false, errors.New("无法找到正在生成的章节")
		}
		task.Stats.DraftHashes[chapter.ID] = feasibilityDraftHash(markdown)
		completed++
		task.Progress = 5 + completed*65/len(chapters)
		task.Logs = append(task.Logs, "已生成："+chapter.Title)
		active, err = h.checkpointContent(ctx, scope, report.ID, task, outline)
		if !active || err != nil {
			return false, err
		}
	}
	task.Stats.Phase, task.Progress = "human-writing", 70
	task.Logs = append(task.Logs, "初稿已保存，开始自然化审校")
	return h.checkpointContent(ctx, scope, report.ID, task, outline)
}

func (h *Feasibility) reviewContentChapters(ctx context.Context, scope events.Scope, report store.FeasibilityReport, task *feasibilityTask, outline map[string]any, spec agent.TextTaskSpec) (bool, error) {
	for _, chapter := range feasibility.Chapters(outline) {
		if task.Stats.DraftHashes[chapter.ID] != feasibilityDraftHash(chapter.Content) || slices.Contains(task.Stats.ReviewedNodeIDs, chapter.ID) {
			continue
		}
		task.Logs = append(task.Logs, "正在审校："+chapter.Title)
		active, err := h.checkpointContent(ctx, scope, report.ID, task, outline)
		if !active || err != nil {
			return false, err
		}
		markdown, accepted, err := feasibility.ReviewChapter(ctx, h.agent, spec, chapter, report.ProjectInfo, report.KeyParametersMarkdown)
		if err != nil {
			return false, err
		}
		if accepted {
			if !updateOutlineNodeContent(outline, chapter.ID, markdown) {
				return false, errors.New("无法找到正在审校的章节")
			}
			task.Logs = append(task.Logs, "已审校："+chapter.Title)
		} else {
			task.Logs = append(task.Logs, "审校稿未通过事实核对，已保留原稿："+chapter.Title)
		}
		task.Stats.ReviewedNodeIDs = append(task.Stats.ReviewedNodeIDs, chapter.ID)
		task.Progress = 70 + len(task.Stats.ReviewedNodeIDs)*29/len(task.Stats.ReviewNodeIDs)
		active, err = h.checkpointContent(ctx, scope, report.ID, task, outline)
		if !active || err != nil {
			return false, err
		}
	}
	return true, nil
}

func feasibilityDraftHash(draft string) string {
	hash := sha256.Sum256([]byte(draft))
	return hex.EncodeToString(hash[:])
}

// checkpointContent writes completed chapters and their task status together.
// If a pause request won the race, this checkpoint also settles the pause.
func (h *Feasibility) checkpointContent(ctx context.Context, scope events.Scope, reportID uuid.UUID, task *feasibilityTask, outline map[string]any) (bool, error) {
	task.UpdatedAt = time.Now().UTC()
	raw, _ := json.Marshal(task)
	paused := *task
	paused.Status = "paused"
	message := "正文生成已暂停，可稍后继续"
	if task.Stats.Phase == "human-writing" {
		message = "自然化审校已暂停，可稍后继续"
	}
	paused.Logs = append(append([]string{}, task.Logs...), message)
	pausedRaw, _ := json.Marshal(paused)
	outlineRaw, err := json.Marshal(outline)
	if err != nil {
		return false, err
	}
	persist, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	var saved []byte
	err = h.pool.QueryRow(persist, `UPDATE feasibility_reports
SET outline_data = $3::jsonb, updated_at = now(),
    tasks = jsonb_set(tasks, '{contentTask}', CASE tasks #>> '{contentTask,status}'
      WHEN 'pausing' THEN $5::jsonb ELSE $4::jsonb END)
WHERE id = $1 AND tasks #>> '{contentTask,task_id}' = $2
  AND tasks #>> '{contentTask,status}' IN ('running', 'pausing')
RETURNING tasks->'contentTask'`, reportID, task.ID, outlineRaw, raw, pausedRaw).Scan(&saved)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(saved, task); err != nil {
		return false, err
	}
	h.publishFeasibilityTask(scope, "contentTask", *task, map[string]any{"outlineData": outlineRaw})
	return task.Status == "running", nil
}
