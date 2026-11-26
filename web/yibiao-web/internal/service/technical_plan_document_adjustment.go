package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/agent/outline"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/export"
	"github.com/patrick/yibiao-web/internal/service/image"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/store"
)

var ErrDocumentAdjustmentStale = errors.New("投标文件已经变化，请重新提交调整或重新导出")

type DocumentExportFailure struct {
	ID            string                    `json:"id"`
	SourceHash    string                    `json:"sourceHash"`
	Message       string                    `json:"message"`
	SectionID     string                    `json:"sectionId,omitempty"`
	SectionIssues []export.SectionBodyIssue `json:"sectionIssues,omitempty"`
	Format        json.RawMessage           `json:"format"`
	Scope         string                    `json:"scope"`
	Time          time.Time                 `json:"time"`
	Phase         string                    `json:"phase,omitempty"`
	Helper        *ExportHelperFailure      `json:"helper,omitempty"`
	Markup        string                    `json:"-"`
	MarkupAssetID string                    `json:"markupAssetId,omitempty"`
}

type ExportHelperFailure struct {
	Action     string                    `json:"action"`
	Kind       string                    `json:"kind,omitempty"`
	Diagnostic *openxml.ExportDiagnostic `json:"diagnostic,omitempty"`
}

type DocumentAdjustmentSession struct {
	ID               string `json:"id"`
	File             string `json:"file"`
	ProviderEndpoint string `json:"providerEndpoint"`
}

func (s *TechnicalPlanService) DocumentAdjustmentSession(ctx context.Context, tenant, project string) (DocumentAdjustmentSession, error) {
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return DocumentAdjustmentSession{}, err
	}
	raw, err := s.q.GetTechnicalPlanExtra(ctx, store.GetTechnicalPlanExtraParams{TenantID: tid, ProjectID: pid})
	if err != nil {
		return DocumentAdjustmentSession{}, err
	}
	var saved struct {
		Session DocumentAdjustmentSession `json:"documentAdjustmentSession"`
	}
	err = json.Unmarshal(raw, &saved)
	return saved.Session, err
}

type DocumentAdjustmentCandidate struct {
	Outline                []OutlineNode
	OutlineData            *OutlineData
	Sections               map[string]any
	ChangedIDs             []string
	Summary                string
	Structural             bool
	BusinessValues         []content.DocumentBusinessValue
	BusinessParagraphEdits []businesstemplate.ParagraphEdit
	FigureInputs           map[string]content.DocumentFigure
	Figures                map[string]*image.RenderedFigure
	business               *businessTemplateSnapshot
	businessWord           []byte
	businessBase           []byte
	rulePageResult         *RulePageRun
}

func DocumentAdjustmentSourceHash(state *PlanState) string {
	nodes := slices.Clone(state.Outline)
	slices.SortFunc(nodes, func(a, b OutlineNode) int { return strings.Compare(a.NodeID, b.NodeID) })
	var original TenderFile
	if state.OriginalPlanFile != nil {
		original = *state.OriginalPlanFile
		original.UpdatedAt = ""
	}
	raw, _ := json.Marshal([]any{
		nodes, state.ContentGenerationSections, state.ContentGenerationTask,
		state.TenderFiles, state.SelectedSectionID, state.GlobalFacts,
		state.BusinessTemplateBaseID, state.BusinessTemplateRevision, state.ReferenceKnowledgeIDs, original,
		state.BidAnalysisTask, state.BidAnalysisTasks, state.TechRequirements, state.ProjectOverview,
	})
	return storage.HashBytes(raw)
}

func DocumentAdjustmentBlocker(state *PlanState) string {
	for _, task := range []map[string]any{
		state.BidSectionExtractionTask, state.BidAnalysisTask, state.OutlineGenerationTask, state.OutlineAdjustmentTask,
		state.GlobalFactsTask, state.GlobalFactsAdjustmentTask, state.ContentGenerationTask,
		state.SectionAdjustmentTask, state.RulePageCompileTask, state.BidDocumentAdjustmentTask,
	} {
		switch task["status"] {
		case "running", "pausing", "paused", "pending", "waiting":
			return "当前投标任务未结束，请完成后再操作"
		}
	}
	return ""
}

func DocumentAdjustmentReady(state *PlanState) bool {
	if len(state.Outline) == 0 {
		return false
	}
	if state.ContentGenerationTask["status"] != "success" {
		return false
	}
	for _, node := range state.Outline {
		if input := sectionAdjustmentInput(state, node.NodeID); input != nil && strings.TrimSpace(input.Content) == "" {
			return false
		}
	}
	return true
}

func (s *TechnicalPlanService) CaptureDocumentExportFailure(ctx context.Context, tenant, project string, state *PlanState, failure DocumentExportFailure) (*DocumentExportFailure, error) {
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return nil, err
	}
	failure.ID, failure.SourceHash, failure.Time = uuid.NewString(), DocumentAdjustmentSourceHash(state), time.Now().UTC()
	if err := s.persistDocumentExportMarkup(ctx, tid, pid, &failure); err != nil {
		return nil, err
	}
	raw, err := encodeDocumentExportFailure(&failure)
	if err != nil {
		s.deleteDocumentExportMarkup(ctx, tid, failure.MarkupAssetID)
		return nil, err
	}
	_, err = s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{documentExportFailure}', $3::jsonb, true)
WHERE tenant_id = $1 AND project_id = $2`, tid, pid, raw)
	if err != nil {
		s.deleteDocumentExportMarkup(ctx, tid, failure.MarkupAssetID)
	}
	return &failure, err
}

// RefreshDocumentExportFailure records the latest replay failure for the same
// running repair, without changing what document or format may be replayed.
func (s *TechnicalPlanService) RefreshDocumentExportFailure(ctx context.Context, tenant, project, taskID string, original DocumentExportFailure, failure DocumentExportFailure) (*DocumentExportFailure, error) {
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return nil, err
	}
	failure.ID, failure.SourceHash, failure.Time = original.ID, original.SourceHash, time.Now().UTC()
	failure.Format, failure.Scope = original.Format, original.Scope
	if err := s.persistDocumentExportMarkup(ctx, tid, pid, &failure); err != nil {
		return nil, err
	}
	raw, err := encodeDocumentExportFailure(&failure)
	if err != nil {
		s.deleteDocumentExportMarkup(ctx, tid, failure.MarkupAssetID)
		return nil, err
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{documentExportFailure}', $5::jsonb)
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{bidDocumentAdjustmentTask,task_id}' = $3
  AND extra #>> '{bidDocumentAdjustmentTask,status}' = 'running'
  AND extra #>> '{documentExportFailure,id}' = $4`, tid, pid, taskID, original.ID, raw)
	if err != nil {
		s.deleteDocumentExportMarkup(ctx, tid, failure.MarkupAssetID)
		return nil, err
	}
	if tag.RowsAffected() != 1 {
		s.deleteDocumentExportMarkup(ctx, tid, failure.MarkupAssetID)
		return nil, ErrDocumentAdjustmentStale
	}
	if original.MarkupAssetID != "" && original.MarkupAssetID != failure.MarkupAssetID {
		s.deleteDocumentExportMarkup(ctx, tid, original.MarkupAssetID)
	}
	return &failure, nil
}

const DocumentExportInlineMarkupLimit = 1 << 20

func (s *TechnicalPlanService) persistDocumentExportMarkup(ctx context.Context, tenant, project uuid.UUID, failure *DocumentExportFailure) error {
	if len(failure.Markup) <= DocumentExportInlineMarkupLimit || s.artifacts == nil {
		return nil
	}
	asset, err := s.artifacts.Put(ctx, artifact.PutRequest{
		Scope: storage.Scope{TenantID: tenant.String(), ProjectID: project.String()},
		Name:  "document-export-failures/" + failure.ID + "/assembled.html", Kind: artifact.KindExport,
		MimeType: "text/html; charset=utf-8", Content: strings.NewReader(failure.Markup), Size: int64(len(failure.Markup)), Source: "export",
	})
	if err != nil {
		return fmt.Errorf("保存整本 Word 导出现场失败: %w", err)
	}
	failure.MarkupAssetID = asset.ID
	return nil
}

func (s *TechnicalPlanService) deleteDocumentExportMarkup(ctx context.Context, tenant uuid.UUID, assetID string) {
	if assetID == "" || s.artifacts == nil {
		return
	}
	if err := s.artifacts.Delete(ctx, tenant.String(), assetID); err != nil {
		s.log.Warn("清理未引用的 Word 导出现场失败", "asset_id", assetID, "error", err)
	}
}

func encodeDocumentExportFailure(failure *DocumentExportFailure) ([]byte, error) {
	if len(failure.Markup) > DocumentExportInlineMarkupLimit && failure.MarkupAssetID == "" {
		return nil, errors.New("整本 Word 导出现场尚未保存到资产库")
	}
	assembledHTML := failure.Markup
	if failure.MarkupAssetID != "" {
		assembledHTML = ""
	}
	return json.Marshal(struct {
		DocumentExportFailure
		AssembledHTML string `json:"assembledHtml,omitempty"`
	}{*failure, assembledHTML})
}

func (s *TechnicalPlanService) DocumentExportFailure(ctx context.Context, tenant, project, failureID string, state *PlanState) (*DocumentExportFailure, error) {
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return nil, err
	}
	raw, err := s.q.GetTechnicalPlanExtra(ctx, store.GetTechnicalPlanExtraParams{TenantID: tid, ProjectID: pid})
	if err != nil {
		return nil, err
	}
	var value struct {
		Failure *struct {
			DocumentExportFailure
			AssembledHTML string `json:"assembledHtml"`
		} `json:"documentExportFailure"`
	}
	if json.Unmarshal(raw, &value) != nil || value.Failure == nil || value.Failure.ID != failureID ||
		value.Failure.SourceHash != DocumentAdjustmentSourceHash(state) {
		return nil, ErrDocumentAdjustmentStale
	}
	value.Failure.Markup = value.Failure.AssembledHTML
	if value.Failure.Markup == "" && value.Failure.MarkupAssetID != "" {
		reader, _, err := s.artifacts.GetByID(ctx, tid.String(), value.Failure.MarkupAssetID)
		if err != nil {
			return nil, fmt.Errorf("读取整本 Word 导出现场失败: %w", err)
		}
		data, readErr := io.ReadAll(reader)
		closeErr := reader.Close()
		if readErr != nil {
			return nil, fmt.Errorf("读取整本 Word 导出现场失败: %w", readErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("关闭整本 Word 导出现场失败: %w", closeErr)
		}
		value.Failure.Markup = string(data)
	}
	return &value.Failure.DocumentExportFailure, nil
}

const documentAdjustmentHistoryLimit = 20

const (
	DocumentAdjustmentExportPrompt = "修复整本 Word 导出失败并按原配置再次转换。请依据 export-failure.json 确认问题，保留无关内容、图片和表格。"
	documentAdjustmentExportLabel  = "修复整本 Word 导出"
)

type DocumentAdjustmentRecord struct {
	TaskID         string   `json:"taskId"`
	Origin         string   `json:"origin,omitempty"`
	Requirement    string   `json:"requirement"`
	Status         string   `json:"status"`
	Summary        string   `json:"summary"`
	Timestamp      string   `json:"timestamp,omitempty"`
	SectionIDs     []string `json:"sectionIds,omitempty"`
	ExportVerified bool     `json:"exportVerified,omitempty"`
	RetryOfTaskID  string   `json:"retryOfTaskId,omitempty"`
}

type DocumentAdjustmentTurn struct {
	TaskID         string   `json:"taskId"`
	Origin         string   `json:"origin"`
	Requirement    string   `json:"requirement"`
	Status         string   `json:"status"`
	Reply          string   `json:"reply"`
	Timestamp      string   `json:"timestamp,omitempty"`
	SectionIDs     []string `json:"sectionIds,omitempty"`
	ExportVerified bool     `json:"exportVerified,omitempty"`
	RetryOfTaskID  string   `json:"retryOfTaskId,omitempty"`
}

// DocumentAdjustmentConversation projects the bounded audit history in reading order.
func DocumentAdjustmentConversation(history []DocumentAdjustmentRecord) []DocumentAdjustmentTurn {
	history = history[:min(len(history), documentAdjustmentHistoryLimit)]
	turns := make([]DocumentAdjustmentTurn, 0, len(history))
	for i := len(history) - 1; i >= 0; i-- {
		record := history[i]
		origin, requirement := record.Origin, record.Requirement
		if origin == "export" || record.ExportVerified || (origin == "" && requirement == DocumentAdjustmentExportPrompt) {
			origin, requirement = "export", documentAdjustmentExportLabel
		} else {
			origin = "user"
		}
		turns = append(turns, DocumentAdjustmentTurn{
			TaskID: record.TaskID, Origin: origin, Requirement: requirement, Status: record.Status,
			Reply: record.Summary, Timestamp: record.Timestamp, SectionIDs: record.SectionIDs,
			ExportVerified: record.ExportVerified, RetryOfTaskID: record.RetryOfTaskID,
		})
	}
	return turns
}

// ReplaceLatestDocumentAdjustment produces the terminal view even if a state reload fails.
func ReplaceLatestDocumentAdjustment(history []DocumentAdjustmentRecord, task map[string]any) []DocumentAdjustmentRecord {
	if len(history) > 0 && history[0].TaskID == task["task_id"] {
		history = history[1:]
	}
	return includeDocumentAdjustment(history, task)
}

func includeDocumentAdjustment(history []DocumentAdjustmentRecord, task map[string]any) []DocumentAdjustmentRecord {
	id, _ := task["task_id"].(string)
	if id == "" {
		return history[:min(len(history), documentAdjustmentHistoryLimit)]
	}
	stats, _ := task["stats"].(map[string]any)
	adjustment, _ := stats["adjustment"].(map[string]any)
	requirement, _ := adjustment["requirement"].(string)
	origin, _ := adjustment["origin"].(string)
	if origin == "export" {
		requirement = documentAdjustmentExportLabel
	}
	record := DocumentAdjustmentRecord{TaskID: id, Origin: origin, Requirement: requirement}
	record.RetryOfTaskID, _ = adjustment["retry_of_task_id"].(string)
	record.ExportVerified, _ = adjustment["export_verified"].(bool)
	// Live tasks contain []string and snapshots decoded from JSON contain []any.
	switch sections := adjustment["section_ids"].(type) {
	case []string:
		record.SectionIDs = slices.Clone(sections)
	case []any:
		for _, section := range sections {
			if sectionID, ok := section.(string); ok {
				record.SectionIDs = append(record.SectionIDs, sectionID)
			}
		}
	}
	record.Status, _ = task["status"].(string)
	switch record.Status {
	case "running":
		record.Summary = "正在调整投标文件"
	case "success":
		record.Summary, _ = adjustment["summary"].(string)
		if strings.TrimSpace(record.Summary) == "" {
			record.Summary = "投标文件调整完成"
		} else if summary := []rune(record.Summary); len(summary) > 1000 {
			record.Summary = string(summary[:1000]) + "…"
		}
	case "error":
		record.Summary = "调整失败，可以继续调整"
	case "interrupted":
		record.Summary = "调整已中断，可以继续调整"
	default:
		return history[:min(len(history), documentAdjustmentHistoryLimit)]
	}

	timestamp := task["finished_at"]
	if timestamp == nil {
		timestamp = task["started_at"]
	}
	switch value := timestamp.(type) {
	case string:
		record.Timestamp = value
	case time.Time:
		record.Timestamp = value.Format(time.RFC3339Nano)
	}
	return append([]DocumentAdjustmentRecord{record}, history[:min(len(history), documentAdjustmentHistoryLimit-1)]...)
}

func documentAdjustmentHistory(saved any, task map[string]any) []DocumentAdjustmentRecord {
	history := []DocumentAdjustmentRecord{}
	if saved != nil {
		if raw, err := json.Marshal(saved); err == nil {
			_ = json.Unmarshal(raw, &history)
		}
	}
	return includeDocumentAdjustment(history, task)
}

// StartDocumentAdjustment archives the previous result under the lock that replaces the current task.
func (s *TechnicalPlanService) StartDocumentAdjustment(ctx context.Context, tenant, project string, task map[string]any, session *DocumentAdjustmentSession) ([]DocumentAdjustmentRecord, error) {
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return nil, err
	}
	var history []DocumentAdjustmentRecord
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var previous map[string]any
		var archived []DocumentAdjustmentRecord
		if err := tx.QueryRow(ctx, `
SELECT extra->'bidDocumentAdjustmentTask', extra->'documentAdjustmentHistory'
FROM technical_plan_meta WHERE tenant_id = $1 AND project_id = $2 FOR UPDATE`, tid, pid).Scan(&previous, &archived); err != nil {
			return err
		}
		if previous["status"] == "running" {
			return ErrDocumentAdjustmentStale
		}
		archived = includeDocumentAdjustment(archived, previous)
		archived = archived[:min(len(archived), documentAdjustmentHistoryLimit-1)]
		patch, err := json.Marshal(map[string]any{
			"documentAdjustmentEnabled": true,
			"bidDocumentAdjustmentTask": task,
			"documentAdjustmentSession": session,
			"documentAdjustmentHistory": archived,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
UPDATE technical_plan_meta SET extra = extra || $3::jsonb, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2`, tid, pid, patch); err != nil {
			return err
		}
		history = includeDocumentAdjustment(archived, task)
		return nil
	})
	return history, err
}

func (s *TechnicalPlanService) SetDocumentAdjustmentState(ctx context.Context, tenant, project, expectedTask string, enable bool, task map[string]any) error {
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(task)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = extra || CASE WHEN $4 THEN '{"documentAdjustmentEnabled":true}'::jsonb ELSE '{}'::jsonb END
                  || CASE WHEN $5::jsonb = 'null'::jsonb THEN '{}'::jsonb ELSE jsonb_build_object('bidDocumentAdjustmentTask',$5::jsonb) END,
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
AND ($3 = '' OR (extra #>> '{bidDocumentAdjustmentTask,task_id}' = $3
    AND extra #>> '{bidDocumentAdjustmentTask,status}' = 'running'))`, tid, pid, expectedTask, enable, raw)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrDocumentAdjustmentStale
	}
	return err
}

// InterruptDocumentAdjustments makes unfinished requests available to the user's retry path.
func (s *TechnicalPlanService) InterruptDocumentAdjustments(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{bidDocumentAdjustmentTask}', (extra->'bidDocumentAdjustmentTask') ||
    '{"status":"interrupted","message":"投标文件调整已中断，可以继续调整","error":"投标文件调整已中断，可以继续调整"}'::jsonb)
WHERE extra #>> '{bidDocumentAdjustmentTask,status}' = 'running'`)
	return err
}

func DocumentAdjustmentInput(state *PlanState) ([]*outline.AdjustmentNode, map[string][]byte, error) {
	nodes := OutlineAdjustmentInput(state)
	files := make(map[string][]byte)
	for _, node := range state.Outline {
		body := node.Content
		if input := sectionAdjustmentInput(state, node.NodeID); input != nil {
			body = input.Content
		}
		if strings.TrimSpace(body) != "" {
			files["sections/"+node.NodeID+".txt"] = []byte(body)
		}
	}
	jsonOutline, err := json.MarshalIndent(map[string]any{"outline": nodes}, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	files[outline.CurrentOutlineFile] = jsonOutline
	return nodes, files, nil
}

func PrepareDocumentAdjustment(root *os.Root, before *PlanState, original []*outline.AdjustmentNode, targets []string, allowedImages map[string]bool) (*DocumentAdjustmentCandidate, error) {
	result, err := content.ReadDocumentAdjustment(root)
	if err != nil {
		return nil, err
	}
	nodes := original
	if result.Outline != nil {
		if len(targets) > 0 {
			return nil, errors.New("指定小节调整不能修改目录")
		}
		nodes = result.Outline
		if err := outline.ValidateAdjustment(nodes, original); err != nil {
			return nil, err
		}
	}
	current := make(map[string]OutlineNode, len(before.Outline))
	originalNodes := make(map[string]*outline.AdjustmentNode, len(before.Outline))
	var indexOriginal func([]*outline.AdjustmentNode)
	indexOriginal = func(items []*outline.AdjustmentNode) {
		for _, item := range items {
			originalNodes[item.ID] = item
			indexOriginal(item.Children)
		}
	}
	indexOriginal(original)
	for _, row := range before.Outline {
		current[row.NodeID] = row
	}
	allowed := make(map[string]bool, len(targets))
	for _, id := range targets {
		allowed[id] = true
	}
	if len(targets) > 0 && (len(result.BusinessValues) > 0 || len(result.BusinessParagraphEdits) > 0) {
		return nil, errors.New("指定小节调整不能修改商务模版")
	}
	candidate := &DocumentAdjustmentCandidate{
		Summary: result.Summary, Sections: maps.Clone(before.ContentGenerationSections), BusinessValues: result.BusinessValues,
		BusinessParagraphEdits: result.BusinessParagraphEdits,
	}
	if candidate.Sections == nil {
		candidate.Sections = map[string]any{}
	}
	allowedFigures, err := documentFigureReferences(result.Figures)
	if err != nil {
		return nil, err
	}
	candidate.FigureInputs = make(map[string]content.DocumentFigure)
	for reference := range allowedFigures {
		if allowedImages == nil {
			allowedImages = make(map[string]bool)
		}
		allowedImages[reference] = true
	}
	seenEdits := make(map[string]bool)
	usedKeys := make(map[string]bool)
	parents := make(map[string]bool)
	var businessBefore, businessAfter []OutlineNode
	var flatten func([]*outline.AdjustmentNode, *string, int32) error
	flatten = func(items []*outline.AdjustmentNode, parent *string, level int32) error {
		for index, item := range items {
			existing, exists := current[item.ID]
			next := existing
			next.NodeID = item.ID
			if result.Outline != nil {
				next.ParentNodeID, next.SortOrder, next.Level = parent, int32(index), level
				previous := originalNodes[item.ID]
				if previous == nil || previous.Title != item.Title {
					next.Title = item.Title
				}
				next.Description = item.Description
				if previous == nil || previous.ContentMode != item.ContentMode {
					next.ContentMode = optionalDocumentText(item.ContentMode)
				}
				if previous == nil || previous.RuleBasis != item.RuleBasis {
					next.RuleBasis = optionalDocumentText(item.RuleBasis)
				}
			}
			isTechnical := item.ContentMode == "ai-generate" && len(item.Children) == 0
			if len(item.Children) > 0 {
				parents[item.ID] = true
			}
			key := item.ID
			if item.ClientID != "" {
				if exists || current[item.ClientID].NodeID != "" {
					return fmt.Errorf("章节 %s 使用了无效的临时标识", item.Title)
				}
				key = item.ClientID
			}
			if usedKeys[key] {
				return fmt.Errorf("章节 %s 使用了重复的临时标识", item.Title)
			}
			usedKeys[key] = true
			previousBody := existing.Content
			if input := sectionAdjustmentInput(before, item.ID); input != nil {
				previousBody = input.Content
			}
			if path, modified := result.Sections[key]; modified {
				if !isTechnical || seenEdits[key] || (len(allowed) > 0 && !allowed[item.ID]) {
					return fmt.Errorf("章节 %s 不在本次可编辑的小节范围", item.Title)
				}
				seenEdits[key] = true
				body, err := readDocumentBody(root, path, previousBody, allowedImages)
				if err != nil {
					return fmt.Errorf("章节 %s：%w", item.Title, err)
				}
				for _, reference := range openxml.RestrictedBodyAssetReferences(body.Content) {
					if figure, ok := allowedFigures[reference]; ok {
						candidate.FigureInputs[reference] = figure
					}
				}
				next.Content = body.Content
				candidate.ChangedIDs = append(candidate.ChangedIDs, next.NodeID)
				candidate.Sections[next.NodeID] = map[string]any{
					"id": next.NodeID, "title": next.Title, "status": "success",
					"content": content.SectionPreview(body.Content, body.Text), "words": body.Words,
				}
			} else if isTechnical {
				if strings.TrimSpace(previousBody) == "" {
					return fmt.Errorf("请为技术章节 %s 提供完整正文", item.Title)
				}
			} else if len(item.Children) > 0 && strings.TrimSpace(previousBody) != "" {
				return fmt.Errorf("章节 %s 仍有正文，请保留为叶子章节或明确保留其正文位置", item.Title)
			}
			if item.ContentMode == "template-fill" || item.ContentMode == "manual-fill" || item.ContentMode == "rule-page" {
				businessAfter = append(businessAfter, next)
			}
			if !exists || next.Title != existing.Title || next.Description != existing.Description ||
				!reflect.DeepEqual(next.ParentNodeID, existing.ParentNodeID) || !reflect.DeepEqual(next.ContentMode, existing.ContentMode) ||
				!reflect.DeepEqual(next.RuleBasis, existing.RuleBasis) {
				candidate.Structural = true
			}
			candidate.Outline = append(candidate.Outline, next)
			if err := flatten(item.Children, &next.NodeID, level+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := flatten(nodes, nil, 1); err != nil {
		return nil, err
	}
	if len(seenEdits) != len(result.Sections) {
		return nil, errors.New("调整清单包含未找到的章节或临时标识")
	}
	if len(candidate.FigureInputs) != len(allowedFigures) {
		return nil, errors.New("调整清单包含正文未引用的新增配图")
	}
	for _, chapter := range businessTemplateInputs(before).Chapters {
		businessBefore = append(businessBefore, current[chapter.ID])
	}
	if before.BidTemplateExists {
		if len(businessBefore) != len(businessAfter) {
			return nil, errors.New("当前商务底稿已生成，请保留商务、人工和规则章节")
		}
		for index, old := range businessBefore {
			next := businessAfter[index]
			if old.NodeID != next.NodeID || old.Title != next.Title {
				return nil, errors.New("当前商务底稿已生成，请保留商务、人工和规则章节的原有顺序与标题")
			}
		}
	}
	for _, item := range candidate.Outline {
		delete(current, item.NodeID)
		if parents[item.NodeID] {
			delete(candidate.Sections, item.NodeID)
			if item.ExternalID != "" {
				delete(candidate.Sections, item.ExternalID)
			}
			continue
		}
		section, ok := candidate.Sections[item.NodeID].(map[string]any)
		if item.ExternalID != "" && item.ExternalID != item.NodeID {
			if !ok {
				section, ok = candidate.Sections[item.ExternalID].(map[string]any)
			}
			delete(candidate.Sections, item.ExternalID)
		}
		if ok && (section["title"] != item.Title || section["id"] != item.NodeID) {
			section = maps.Clone(section)
			section["title"], section["id"] = item.Title, item.NodeID
		}
		if ok {
			candidate.Sections[item.NodeID] = section
		}
	}
	if len(current) > 0 {
		candidate.Structural = true
		for id, removed := range current {
			delete(candidate.Sections, id)
			if removed.ExternalID != "" {
				delete(candidate.Sections, removed.ExternalID)
			}
		}
	}
	outlineRows := make([]store.TechnicalPlanOutlineNode, 0, len(candidate.Outline))
	for _, node := range candidate.Outline {
		row := store.TechnicalPlanOutlineNode{
			NodeID: uuid.MustParse(node.NodeID), Title: node.Title, Description: node.Description,
			Level: node.Level, SortOrder: node.SortOrder, Content: node.Content,
			ContentMode: textValue(node.ContentMode), RuleBasis: textValue(node.RuleBasis),
		}
		if node.ParentNodeID != nil {
			parent := uuid.MustParse(*node.ParentNodeID)
			row.ParentNodeID = &parent
		}
		outlineRows = append(outlineRows, row)
	}
	candidate.OutlineData = buildOutlineData(outlineRows)
	return candidate, nil
}

var documentFigureName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

func documentFigureReferences(inputs []content.DocumentFigure) (map[string]content.DocumentFigure, error) {
	figures := make(map[string]content.DocumentFigure, len(inputs))
	for _, input := range inputs {
		if !documentFigureName.MatchString(input.Name) || input.Width < 0 || input.Width > 1800 ||
			len(input.Prompt) > 8192 || len(input.Code)+len(input.HTML) > 65536 {
			return nil, errors.New("新增配图的名称、来源或尺寸无效")
		}
		reference := "adjustment-figures/" + input.Name + ".png"
		if _, duplicate := figures[reference]; duplicate {
			return nil, fmt.Errorf("新增配图名称 %s 重复", input.Name)
		}
		figures[reference] = input
	}
	return figures, nil
}

// RenderDocumentFigures turns referenced declarations into staged bytes and stable project asset names.
func RenderDocumentFigures(ctx context.Context, renderer *image.Service, scope storage.Scope, taskID string, candidate *DocumentAdjustmentCandidate, kinds map[string]bool, limit int) error {
	if len(candidate.FigureInputs) == 0 {
		return nil
	}
	if renderer == nil || len(candidate.FigureInputs) > limit {
		return errors.New("当前配图不可用或新增数量超过配图设置")
	}
	names := make(map[string]string, len(candidate.FigureInputs))
	candidate.Figures = make(map[string]*image.RenderedFigure, len(candidate.FigureInputs))
	for reference, figure := range candidate.FigureInputs {
		if !kinds[figure.Kind] {
			return fmt.Errorf("配图 %s 使用了未启用的生成方式", figure.Name)
		}
		rendered, err := renderer.Render(ctx, image.Request{
			Scope: scope, TaskID: taskID, FigureID: figure.Name, Generation: figure.Kind,
			Prompt: figure.Prompt, Code: figure.Code, HTML: figure.HTML, Width: figure.Width,
			StaticHTML: true, Alt: figure.Alt,
		})
		if err != nil {
			return err
		}
		name := "figures/" + taskID + "/" + figure.Name + "." + rendered.Format.Extension
		names[reference], candidate.Figures[name] = name, rendered
	}
	for index, node := range candidate.Outline {
		if !slices.Contains(candidate.ChangedIDs, node.NodeID) {
			continue
		}
		body, err := openxml.RenameRestrictedBodyAssets(node.Content, names)
		if err != nil {
			return err
		}
		candidate.Outline[index].Content = body
		if section, ok := candidate.Sections[node.NodeID].(map[string]any); ok {
			preview, _ := section["content"].(string)
			renamed, err := openxml.RenameRestrictedBodyAssets(preview, names)
			if err != nil {
				return err
			}
			section["content"] = renamed
		}
	}

	return nil
}

// DocumentBusinessFields provides the current editable field descriptions and values for Pi.
func (s *TechnicalPlanService) DocumentBusinessFields(ctx context.Context, tenant, project string, state *PlanState) ([]byte, error) {
	if !state.BidTemplateExists {
		return nil, nil
	}
	scope := storage.Scope{TenantID: tenant, ProjectID: project}
	snapshot, err := s.readBusinessTemplate(ctx, scope)
	if err != nil {
		return nil, err
	}
	type fieldInput struct {
		businesstemplate.Field
		Value    string   `json:"value,omitempty"`
		Selected []string `json:"selected,omitempty"`
		ImageID  string   `json:"image_id,omitempty"`
	}
	var fields []fieldInput
	for _, field := range snapshot.Fields.Fields {
		if _, linked := snapshot.Links[field.ID]; field.Signature || field.FillBy == "rule" || linked {
			continue
		}
		fields = append(fields, fieldInput{field, snapshot.Values[field.ID], snapshot.Selections[field.ID], snapshot.Attachments[field.ID]})
	}
	return json.MarshalIndent(map[string]any{"fields": fields, "chapters": snapshot.Fields.Chapters, "layout": snapshot.Layout}, "", "  ")
}

// PrepareDocumentBusinessChanges uses the current Word base with the proposed bidding outline.
func (s *TechnicalPlanService) PrepareDocumentBusinessChanges(ctx context.Context, client *openxml.Client, tenant, project string, state *PlanState, candidate *DocumentAdjustmentCandidate) (*RulePageInput, error) {
	hasEdits := len(candidate.BusinessParagraphEdits) > 0
	if !state.BidTemplateExists {
		if len(candidate.BusinessValues) > 0 || hasEdits {
			return nil, ErrBusinessTemplateUnavailable
		}
		return nil, nil
	}
	if len(candidate.BusinessValues) == 0 && !candidate.Structural && !hasEdits {
		return nil, nil
	}
	scope := storage.Scope{TenantID: tenant, ProjectID: project}
	snapshot, err := s.readBusinessTemplate(ctx, scope)
	if err != nil {
		return nil, err
	}
	if snapshot.Revision != state.BusinessTemplateRevision {
		return nil, ErrDocumentAdjustmentStale
	}
	if err := applyDocumentBusinessValues(snapshot, candidate.BusinessValues); err != nil {
		return nil, err
	}
	if hasEdits {
		if client == nil {
			return nil, errors.New("当前未配置商务模版 Word 助手")
		}
		base, err := s.readBusinessTemplateDoc(ctx, scope, snapshot.BaseID)
		if err != nil {
			return nil, err
		}
		edited, fields, err := businesstemplate.EditParagraphs(ctx, client, base, snapshot.Fields, candidate.BusinessParagraphEdits)
		if err != nil {
			return nil, err
		}
		layout, err := businesstemplate.Layout(ctx, client, edited, fields)
		if err != nil {
			return nil, err
		}
		snapshot.Fields, snapshot.Layout = fields, layout
		candidate.businessBase = edited
	}
	candidate.business = snapshot
	if !candidate.Structural && !hasEdits {
		return nil, nil
	}
	next := *state
	next.Outline, next.OutlineData = candidate.Outline, candidate.OutlineData
	rules, err := s.prepareRulePage(ctx, scope, &next, snapshot)
	if errors.Is(err, ErrRuleTablesUnavailable) && len(snapshot.RuleTables) == 0 {
		if len(candidate.BusinessValues) == 0 && !hasEdits {
			candidate.business = nil
		}
		return nil, nil
	}
	return rules, err
}

func applyDocumentBusinessValues(snapshot *businessTemplateSnapshot, inputs []content.DocumentBusinessValue) error {
	if len(inputs) == 0 {
		return nil
	}
	choices := make(map[string][]string)
	for _, field := range snapshot.Fields.Fields {
		if field.Kind == "choice" || field.Kind == "select" {
			choices[field.ID] = field.Options
		}
	}
	seen := make(map[string]bool, len(inputs))
	values := make([]BusinessReviewValue, 0, len(inputs))
	for _, input := range inputs {
		if input.Key == "" || seen[input.Key] {
			return errors.New("商务字段调整包含空白或重复的字段编号")
		}
		if _, linked := snapshot.Links[input.Key]; linked {
			return fmt.Errorf("商务字段 %s 的值由其他字段派生，请修改来源字段", input.Key)
		}
		seen[input.Key] = true
		for _, choice := range input.Selected {
			if !slices.Contains(choices[input.Key], choice) {
				return fmt.Errorf("商务字段 %s 包含未知选项", input.Key)
			}
		}
		values = append(values, BusinessReviewValue(input))
	}
	if snapshot.Values == nil {
		snapshot.Values = make(map[string]string)
	}
	if snapshot.Selections == nil {
		snapshot.Selections = make(map[string][]string)
	}
	if snapshot.Attachments == nil {
		snapshot.Attachments = make(map[string]string)
	}
	return applyBusinessReviewValues(snapshot, values)
}

// RenderDocumentBusinessChanges renders business fields and refreshed rule tables as one candidate Word form.
func (s *TechnicalPlanService) RenderDocumentBusinessChanges(ctx context.Context, client *openxml.Client, tenant, project string, candidate *DocumentAdjustmentCandidate, rules *RulePageRun, tables []businesstemplate.RuleTableFill) (*BusinessTemplateExport, error) {
	if candidate.business == nil {
		return nil, nil
	}
	if client == nil {
		return nil, errors.New("当前未配置商务模版 Word 助手")
	}
	snapshot := candidate.business
	if rules != nil {
		snapshot.RuleTables = tables
		finished := time.Now().UTC()
		rules.Status, rules.Phase, rules.Message = "success", "completed", "目录已调整，规则和页码已重新编制"
		rules.FinishedAt = &finished
	}
	scope := storage.Scope{TenantID: tenant, ProjectID: project}
	var document []byte
	var err error
	if len(candidate.businessBase) > 0 {
		document, err = s.fillBusinessTemplateBase(ctx, client, scope, candidate.businessBase, snapshot, snapshot.RuleTables)
	} else {
		document, err = s.renderBusinessTemplate(ctx, client, scope, snapshot, snapshot.RuleTables)
	}
	if err != nil {
		return nil, err
	}
	snapshot.Revision, snapshot.UpdatedAt = uuid.NewString(), time.Now().UTC()
	candidate.businessWord, candidate.rulePageResult = document, rules
	return businessTemplateForDocument(snapshot, document), nil
}

func optionalDocumentText(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func readDocumentBody(root *os.Root, path, previous string, allowedImages map[string]bool) (content.NormalizedSectionBody, error) {
	if !filepath.IsLocal(path) || filepath.Clean(path) != path || filepath.Dir(path) != "adjusted" || filepath.Ext(path) != ".html" {
		return content.NormalizedSectionBody{}, errors.New("调整文件必须是 adjusted 文件夹下的 HTML 文件")
	}
	file, err := root.Open(path)
	if err != nil {
		return content.NormalizedSectionBody{}, err
	}
	defer file.Close()
	const maxBytes = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return content.NormalizedSectionBody{}, errors.New("读取小节正文失败或超出大小限制")
	}
	return content.ValidateSectionAdjustment(string(raw), previous, allowedImages)
}

func (s *TechnicalPlanService) CommitDocumentAdjustment(ctx context.Context, tenant, project, owner, taskID, sourceHash string, candidate *DocumentAdjustmentCandidate, task map[string]any) error {
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT project_id FROM technical_plan_meta WHERE tenant_id = $1 AND project_id = $2 FOR UPDATE`, tid, pid); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT node_id FROM technical_plan_outline_nodes WHERE tenant_id = $1 AND project_id = $2 ORDER BY node_id FOR UPDATE`, tid, pid); err != nil {
			return err
		}
		q := s.q.WithTx(tx)
		meta, err := q.GetTechnicalPlanMeta(ctx, store.GetTechnicalPlanMetaParams{TenantID: tid, ProjectID: pid})
		if err != nil {
			return err
		}
		cfg, err := q.GetGenerationConfig(ctx, store.GetGenerationConfigParams{TenantID: tid, ProjectID: pid})
		if err != nil {
			return err
		}
		beforeRows, err := q.ListOutlineNodes(ctx, store.ListOutlineNodesParams{TenantID: tid, ProjectID: pid})
		if err != nil {
			return err
		}
		current := toPlanState(meta, beforeRows, nil, cfg)
		if current.BidDocumentAdjustmentTask["task_id"] != taskID || current.BidDocumentAdjustmentTask["status"] != "running" ||
			DocumentAdjustmentSourceHash(current) != sourceHash {
			return ErrDocumentAdjustmentStale
		}
		known := make(map[string]bool, len(beforeRows))
		for _, row := range beforeRows {
			known[row.NodeID.String()] = true
		}
		keep := make([]uuid.UUID, 0, len(candidate.Outline))
		for _, row := range candidate.Outline {
			id := uuid.MustParse(row.NodeID)
			keep = append(keep, id)
			var parent *uuid.UUID
			if row.ParentNodeID != nil {
				parsed := uuid.MustParse(*row.ParentNodeID)
				parent = &parsed
			}
			mode, basis := textValue(row.ContentMode), textValue(row.RuleBasis)
			if known[row.NodeID] {
				_, err = tx.Exec(ctx, `
UPDATE technical_plan_outline_nodes SET parent_node_id=$4, sort_order=$5, level=$6, title=$7,
    description=$8, content_mode=$9, rule_basis=$10, content=$11, updated_at=now()
WHERE tenant_id=$1 AND project_id=$2 AND node_id=$3`, tid, pid, id, parent, row.SortOrder, row.Level, row.Title, row.Description, mode, basis, row.Content)
			} else {
				err = q.InsertOutlineNode(ctx, store.InsertOutlineNodeParams{NodeID: id, ProjectID: pid, TenantID: tid,
					ParentNodeID: parent, SortOrder: row.SortOrder, Level: row.Level, Title: row.Title, Description: row.Description,
					ContentMode: mode, RuleBasis: basis, ExternalID: row.NodeID})
				if err == nil {
					err = q.UpdateOutlineNodeContent(ctx, store.UpdateOutlineNodeContentParams{ProjectID: pid, NodeID: id, Content: row.Content})
				}
			}
			if err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM technical_plan_outline_nodes WHERE tenant_id=$1 AND project_id=$2 AND NOT (node_id=ANY($3::uuid[]))`, tid, pid, keep); err != nil {
			return err
		}
		for _, id := range candidate.ChangedIDs {
			if err := q.UpsertContentSection(ctx, store.UpsertContentSectionParams{
				TenantID: tid, ProjectID: pid, NodeID: uuid.MustParse(id), Status: "success",
			}); err != nil {
				return err
			}
		}
		patch := map[string]any{"bidDocumentAdjustmentTask": task, "contentGenerationSections": candidate.Sections}
		for name, figure := range candidate.Figures {
			_, err := s.artifacts.WithTx(tx).Put(ctx, artifact.PutRequest{
				Scope: storage.Scope{TenantID: tenant, ProjectID: project}, OwnerID: owner,
				Name: name, Kind: artifact.KindImage, MimeType: figure.Format.MimeType, TaskID: taskID,
				Source: "agent", Content: bytes.NewReader(figure.Data), Size: int64(len(figure.Data)),
			})
			if err != nil {
				return err
			}
		}
		if candidate.business != nil {
			assets := s.artifacts.WithTx(tx)
			if len(candidate.businessBase) > 0 {
				base, err := assets.Put(ctx, artifact.PutRequest{
					Scope: storage.Scope{TenantID: tenant, ProjectID: project}, OwnerID: owner,
					Name: "business-template/base.docx", Kind: artifact.KindTemplate, MimeType: businessDocumentType,
					Source: "import", Content: bytes.NewReader(candidate.businessBase), Size: int64(len(candidate.businessBase)),
				})
				if err != nil {
					return err
				}
				candidate.business.BaseID = base.ID
				if candidate.rulePageResult != nil {
					candidate.rulePageResult.BaseID = base.ID
				}
			}
			asset, err := assets.Put(ctx, artifact.PutRequest{
				Scope: storage.Scope{TenantID: tenant, ProjectID: project}, OwnerID: owner,
				Name: "business-template/filled.docx", Kind: artifact.KindTemplate, MimeType: businessDocumentType,
				Source: "import", Content: bytes.NewReader(candidate.businessWord), Size: int64(len(candidate.businessWord)),
			})
			if err != nil {
				return err
			}
			candidate.business.CurrentID = asset.ID
			candidate.business.ReviewKeepsAllRows = true
			patch["businessTemplate"] = candidate.business
		}
		if candidate.rulePageResult != nil {
			patch["rulePageCompileTask"] = candidate.rulePageResult
		}
		raw, err := json.Marshal(patch)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE technical_plan_meta SET extra = (extra - 'documentExportFailure') || $3::jsonb, updated_at=now()
WHERE tenant_id=$1 AND project_id=$2`, tid, pid, raw)
		return err
	})
}

func textValue(value *string) pgtype.Text {
	if value == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *value, Valid: *value != ""}
}

func (s *TechnicalPlanService) ResetDocumentContent(ctx context.Context, tenant, project string) error {
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.DeleteContentSectionsByProject(ctx, store.DeleteContentSectionsByProjectParams{TenantID: tid, ProjectID: pid}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
UPDATE technical_plan_outline_nodes SET content='', updated_at=now()
WHERE tenant_id=$1 AND project_id=$2 AND (content_mode IS NULL OR content_mode IN ('ai-generate','technical'))`, tid, pid); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
UPDATE technical_plan_meta SET content_generation_runtime=NULL,
    extra=extra - ARRAY['documentAdjustmentEnabled','bidDocumentAdjustmentTask','documentAdjustmentHistory','documentExportFailure',
    'documentAdjustmentSession','sectionAdjustmentTask','contentGenerationTask','contentGenerationSections',
    'contentGenerationPlans','contentGenerationRuntime','businessContentReview','businessFillReview','businessAutoFill',
    'rulePageCompileTask','businessTemplate'] ||
    CASE WHEN coalesce(extra #>> '{businessTemplate,baseId}', '') = '' THEN '{}'::jsonb
      ELSE jsonb_build_object('businessTemplate', (extra->'businessTemplate') -
        ARRAY['ruleTables','confirmed','selections','attachments','unresolved'] || jsonb_build_object(
        'currentId', extra #>> '{businessTemplate,baseId}', 'values', '{}'::jsonb,
        'revision', $3::text, 'updatedAt', now())) END, updated_at=now()
WHERE tenant_id=$1 AND project_id=$2`, tid, pid, uuid.NewString())
		return err
	})
}
