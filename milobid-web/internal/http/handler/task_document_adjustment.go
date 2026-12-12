package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/agent/globalfacts"
	"milobid-web/internal/service/businesstemplate"
	"milobid-web/internal/service/export"
	"milobid-web/internal/service/image"
	"milobid-web/internal/service/storage"
)

func (t *Task) SetDocumentAdjustmentImages(images *image.Service) {
	t.documentAdjustmentImages = images
}

func (t *Task) prepareAdjustmentFigures(files map[string][]byte, options map[string]any) (map[string]bool, int, bool) {
	kinds := make(map[string]bool)
	for kind, key := range map[string]string{
		image.GenerationMermaid: "useMermaidImages", image.GenerationHTML: "useHtmlImages", image.GenerationAI: "useAiImages",
	} {
		if enabled, _ := options[key].(bool); enabled {
			kinds[kind] = true
		}
	}
	limit := mapInt(options, "imageQuantity")
	checkHTMLLayout, _ := options["htmlImageOptimization"].(bool)
	if t.documentAdjustmentImages != nil && limit > 0 && len(kinds) > 0 {
		files[content.AdjustmentFigureKindsFile], _ = json.Marshal(map[string]any{"kinds": kinds, "limit": limit})
	}
	return kinds, limit, checkHTMLLayout
}

const documentExportRepairRequirement = service.DocumentAdjustmentExportPrompt

type consistencyFix struct {
	Keys     []string `json:"issueKeys"`
	Subjects []string `json:"subjects"`
	Batch    bool     `json:"batch"`
}

func (f *consistencyFix) valid() bool {
	if f == nil {
		return true
	}
	if len(f.Keys) == 0 || len(f.Keys) > 200 || len(f.Keys) != len(f.Subjects) {
		return false
	}
	for i, key := range f.Keys {
		if key == "" || len(key) > 4096 || len(f.Subjects[i]) > 4096 {
			return false
		}
	}
	return true
}

type documentAdjustmentRequest struct {
	RetryTaskID   string          `json:"retryTaskId"`
	Fix           *consistencyFix `json:"consistencyFix,omitempty"`
	Requirement   string          `json:"requirement"`
	SectionIDs    []string        `json:"sectionIds"`
	Resume        bool            `json:"resume"`
	retryOfTaskID string
}

type documentAdjustmentStart struct {
	Success                        bool                               `json:"success"`
	TaskID                         string                             `json:"taskId"`
	Task                           map[string]any                     `json:"task"`
	DocumentAdjustmentHistory      []service.DocumentAdjustmentRecord `json:"documentAdjustmentHistory"`
	DocumentAdjustmentConversation []service.DocumentAdjustmentTurn   `json:"documentAdjustmentConversation"`
}

func (t *Task) EnableDocumentAdjustment(c echo.Context) error {
	var request struct {
		ExportFailureID string `json:"exportFailureId"`
	}
	if c.Request().ContentLength != 0 {
		if err := c.Bind(&request); err != nil {
			return httpx.BadRequest("请求体格式错误")
		}
	}
	tenant, owner := identity(c)
	project, err := projectID(c)
	if err != nil {
		return err
	}
	scope := bidScopeKey{tenant, project}
	release, err := t.reserveBidScope(scope)
	if err != nil {
		return err
	}
	defer releaseUnlessStarted(&release)
	ctx := c.Request().Context()
	state, err := t.tpSvc.LoadState(ctx, tenant, project)
	if err != nil {
		return httpx.Internal(err)
	}
	if message := service.DocumentAdjustmentBlocker(state); message != "" {
		return httpx.Conflict("TASK_RUNNING", message)
	}
	if !state.DocumentAdjustmentEnabled && !service.DocumentAdjustmentReady(state) {
		return httpx.Fail(c, "DOCUMENT_ADJUSTMENT_UNAVAILABLE", "请先完成所有小节的正文生成，再启用 AI 调整")
	}
	if request.ExportFailureID != "" {
		failure, err := t.tpSvc.DocumentExportFailure(ctx, tenant, project, request.ExportFailureID, state)
		if errors.Is(err, service.ErrDocumentAdjustmentStale) {
			return httpx.Conflict("DOCUMENT_ADJUSTMENT_STALE", err.Error())
		}
		if err != nil {
			return httpx.Internal(err)
		}
		req := documentAdjustmentRequest{Requirement: documentExportRepairRequirement}
		result, err := t.startDocumentAdjustment(ctx, scope, owner, state, req, failure, release)
		if err != nil {
			return err
		}
		release = nil
		state.BidDocumentAdjustmentTask = result.Task
		state.DocumentAdjustmentHistory = result.DocumentAdjustmentHistory
		state.DocumentAdjustmentConversation = result.DocumentAdjustmentConversation
	} else if err := t.tpSvc.SetDocumentAdjustmentState(ctx, tenant, project, "", true, nil); err != nil {
		return httpx.Internal(err)
	}
	state.DocumentAdjustmentEnabled = true
	return httpx.OK(c, state)
}

func (t *Task) StartBidDocumentAdjustment(c echo.Context) error {
	var req documentAdjustmentRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	tenant, owner := identity(c)
	project, err := projectID(c)
	if err != nil {
		return err
	}
	scope := bidScopeKey{tenant, project}
	release, err := t.reserveBidScope(scope)
	if err != nil {
		return err
	}
	defer releaseUnlessStarted(&release)
	ctx := c.Request().Context()
	state, err := t.tpSvc.LoadState(ctx, tenant, project)
	if err != nil {
		return httpx.Internal(err)
	}
	if message := service.DocumentAdjustmentBlocker(state); message != "" {
		return httpx.Conflict("TASK_RUNNING", message)
	}
	if !state.DocumentAdjustmentEnabled {
		return httpx.Fail(c, "DOCUMENT_ADJUSTMENT_UNAVAILABLE", "请先在正文页确认启用 AI 调整")
	}
	var failure *service.DocumentExportFailure
	if req.Resume {
		last := state.BidDocumentAdjustmentTask
		if req.RetryTaskID != "" && last["task_id"] != req.RetryTaskID {
			return httpx.BadRequest("方案或任务已变化，请刷新后重试")
		}
		if last["status"] != "error" && last["status"] != "interrupted" {
			return httpx.Fail(c, "DOCUMENT_ADJUSTMENT_UNAVAILABLE", "没有可继续的调整任务")
		}
		req.retryOfTaskID, _ = last["task_id"].(string)
		stats, _ := last["stats"].(map[string]any)
		details, _ := stats["adjustment"].(map[string]any)
		req.Requirement, _ = details["requirement"].(string)
		req.Fix = nil
		if raw, ok := last["consistencyFix"]; ok {
			data, _ := json.Marshal(raw)
			if json.Unmarshal(data, &req.Fix) != nil {
				req.Fix = nil
			}
		}
		if ids, ok := details["section_ids"].([]any); ok {
			req.SectionIDs = nil
			for _, id := range ids {
				if text, ok := id.(string); ok {
					req.SectionIDs = append(req.SectionIDs, text)
				}
			}
		}
		if id, _ := details["failure_id"].(string); id != "" {
			failure, err = t.tpSvc.DocumentExportFailure(ctx, tenant, project, id, state)
			if errors.Is(err, service.ErrDocumentAdjustmentStale) {
				return httpx.Conflict("DOCUMENT_ADJUSTMENT_STALE", err.Error())
			}
			if err != nil {
				return httpx.Internal(err)
			}
		}
	}
	if req.Fix != nil && (!state.SameLot() || state.DocumentID != c.Request().Header.Get("X-Document-Id")) {
		return httpx.BadRequest("当前标段或方案已变化，请刷新后核对")
	}
	for _, id := range req.SectionIDs {
		if uuid.Validate(id) != nil {
			return httpx.BadRequest("小节标识无效")
		}
	}
	req.Requirement = strings.TrimSpace(req.Requirement)
	if !req.Fix.valid() || req.Requirement == "" || utf8.RuneCountInString(req.Requirement) > 8000 {
		return httpx.BadRequest("请输入 1 到 8000 字的调整要求")
	}
	result, err := t.startDocumentAdjustment(ctx, scope, owner, state, req, failure, release)
	if err != nil {
		return err
	}
	release = nil
	return httpx.OK(c, result)
}

func releaseUnlessStarted(release *func()) {
	if *release != nil {
		(*release)()
	}
}

func (t *Task) startDocumentAdjustment(ctx context.Context, scope bidScopeKey, owner string, state *service.PlanState, req documentAdjustmentRequest, failure *service.DocumentExportFailure, release func()) (*documentAdjustmentStart, error) {
	if t.textAgent == nil || (failure != nil && (t.documentExport == nil || t.documentExport.svc == nil)) {
		return nil, httpx.NewAPIError(200, "NOT_CONFIGURED", "AI 调整或 Word 导出助手尚未就绪")
	}
	if state.OutlineData == nil || len(state.Outline) == 0 {
		return nil, httpx.NewAPIError(200, "NO_OUTLINE", "当前没有可调整的投标文件")
	}
	tenant, project := scope.tenantID, scope.projectID
	sourceHash := service.DocumentAdjustmentSourceHash(state)
	known := make(map[string]bool, len(state.Outline))
	for _, item := range state.Outline {
		known[item.NodeID] = true
	}
	for _, id := range req.SectionIDs {
		if !known[id] {
			return nil, httpx.BadRequest("指定小节不存在")
		}
	}

	provider, model, err := t.settings.ProviderForProject(ctx, tenant, project)
	if err != nil {
		return nil, httpx.NewAPIError(200, "MISSING_PROVIDER", err.Error())
	}
	session, err := t.tpSvc.DocumentAdjustmentSession(ctx, tenant, project)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	if err := t.textAgent.StopPreviousSession(ctx, session.ID); err != nil {
		return nil, httpx.NewAPIError(200, "TASK_FAILED", "上次 AI 会话尚未停止，请稍后继续")
	}
	endpoint := storage.HashBytes([]byte(provider.BaseURL))
	if session.ProviderEndpoint != endpoint {
		session.File = ""
	}

	original, sectionFiles, err := service.DocumentAdjustmentInput(state)
	if err != nil {
		return nil, httpx.Internal(err)
	}
	files := service.BuildGlobalFactsPrepareContent(state)
	figureKinds, figureLimit, checkHTMLFigureLayout := t.prepareAdjustmentFigures(files, state.ContentGenerationOptions)
	for name, data := range sectionFiles {
		files[name] = data
	}
	requirement := req.Requirement
	if len(req.SectionIDs) > 0 {
		requirement += "\n\n只调整以下技术小节 ID：" + strings.Join(req.SectionIDs, "、")
	}
	files[globalfacts.AdjustmentRequirementFile] = []byte(requirement)
	facts, err := json.MarshalIndent(map[string]any{"groups": state.GlobalFacts}, "", "  ")
	if err != nil {
		return nil, httpx.Internal(err)
	}
	files[globalfacts.CurrentFactsFile] = facts
	if len(req.SectionIDs) == 0 && !service.DocumentBusinessReviewPending(state) {
		businessFields, err := t.tpSvc.DocumentBusinessFields(ctx, tenant, project, state)
		if err != nil {
			return nil, httpx.Internal(err)
		}
		if len(businessFields) > 0 {
			files["business.current.json"] = businessFields
		}
	}
	if markdown, err := t.tpSvc.ReadTenderMarkdown(ctx, tenant, project); err == nil {
		files["tender.md"] = []byte(markdown)
	} else if !errors.Is(err, service.ErrTenderNotFound) {
		return nil, httpx.Internal(err)
	}
	if failure != nil {
		if err := addDocumentExportFailureFiles(files, *failure); err != nil {
			return nil, httpx.Internal(err)
		}
	}

	var mu sync.Mutex
	var candidate *service.DocumentAdjustmentCandidate
	var verified *export.Result
	var validationErr error
	var taskID string
	var startedAt time.Time
	var history []service.DocumentAdjustmentRecord
	persisted := make(chan struct{})
	started := false
	tools := []string{"read", "write", "edit", "grep", "find", "ls"}
	phase := func(phase string, progress int, message string) {
		task := documentAdjustmentTask(taskID, "running", phase, progress, message, req, failure, nil, nil)
		task["started_at"] = startedAt
		task["documentId"] = state.DocumentID
		if err := t.tpSvc.SetDocumentAdjustmentState(context.Background(), tenant, project, taskID, false, task); err == nil {
			t.publishDocumentAdjustment(scope, owner, task, nil, history)
		}
	}
	handle, err := t.textAgent.StartTask(ctx, agent.TaskSpec{
		TenantID: tenant, ProjectID: project, OwnerID: owner, Type: content.DocumentAdjustmentTaskType,
		Provider: provider, Model: model, Timeout: time.Hour, ActiveTools: tools, PrepareContent: files,
		ConversationFile:      session.File,
		WorkspaceInstructions: "只读取工作区中的项目资料。将结构化调整提交给程序，正式投标文件由程序验证后写入。",
		Stages: []agent.Stage{{
			ID: content.DocumentAdjustmentTaskType, Prompt: content.DocumentAdjustmentPrompt + "\n本次要求：\n" + requirement,
			OutputFile: content.DocumentAdjustmentFile, Tools: tools, MaxRetries: 2,
		}},
		StageValidators: map[string]agent.StageValidator{
			content.DocumentAdjustmentTaskType: func(runCtx context.Context, workspace string) error {
				<-persisted
				if !started {
					return errors.New("投标文件 AI 调整任务启动失败")
				}
				root, err := os.OpenRoot(workspace)
				if err != nil {
					return err
				}
				defer root.Close()
				mu.Lock()
				defer mu.Unlock()
				phase("verifying", 35, "正在核对修订内容与涉及章节")
				candidate, validationErr = service.PrepareDocumentAdjustment(root, state, original, req.SectionIDs, failure != nil)
				if validationErr != nil {
					return validationErr
				}
				if len(candidate.FigureInputs) > 0 {
					phase("verifying", 45, "正在生成调整后的正文配图")
					projectScope := storage.Scope{TenantID: tenant, ProjectID: project}
					validationErr = service.RenderDocumentFigures(runCtx, t.documentAdjustmentImages, projectScope, taskID, candidate, figureKinds, figureLimit, checkHTMLFigureLayout)
					if validationErr != nil {
						return validationErr
					}
				}
				rules, err := t.tpSvc.PrepareDocumentBusinessChanges(runCtx, t.rulePageWord, tenant, project, state, candidate)
				if err != nil {
					validationErr = err
					return err
				}
				var ruleTask *service.RulePageRun
				var tables []businesstemplate.RuleTableFill
				if rules != nil {
					phase("verifying", 65, "目录已变化，正在重新编制规则和页码")
					run := newRulePageRun(rules, "")
					ruleTask = &run
					spec := agent.TextTaskSpec{
						TenantID: tenant, ProjectID: project, Provider: provider, Model: model,
						Prompt: rules.Prompt, Timeout: 5 * time.Minute, MaxTokens: 16000,
					}
					tables, err = t.compileRuleTables(runCtx, spec, rules)
					if err != nil {
						validationErr = err
						return err
					}
				}
				business, err := t.tpSvc.RenderDocumentBusinessChanges(runCtx, t.rulePageWord, tenant, project, candidate, ruleTask, tables)
				if err != nil {
					validationErr = err
					return err
				}
				if failure == nil {
					return nil
				}
				phase("verifying", 80, "正在按原排版配置复核整本 Word")
				tryState := *state
				tryState.Outline, tryState.OutlineData = candidate.Outline, candidate.OutlineData
				tryState.ContentGenerationSections = candidate.Sections
				replay := export.Request{TenantID: tenant, ProjectID: project, OwnerID: owner, Format: failure.Format}
				if len(candidate.Figures) > 0 {
					replay.FigureData = make(map[string][]byte, len(candidate.Figures))
					for ref, figure := range candidate.Figures {
						replay.FigureData[ref] = figure.Data
					}
				}
				options := exportRequest{ExportScope: failure.Scope, CandidateBusiness: business}
				if validationErr = t.documentExport.prepareTechnicalExport(runCtx, &replay, options, &tryState); validationErr == nil {
					verified, validationErr = t.documentExport.svc.ExportWord(runCtx, replay)
				}
				if validationErr != nil {
					phase("adjusting", 45, "整本 Word 复核未通过，正在继续修复")
					if runCtx.Err() == nil {
						snapshot := documentExportFailure(validationErr, failure.Format, failure.Scope)
						refreshed, err := t.tpSvc.RefreshDocumentExportFailure(runCtx, tenant, project, taskID, *failure, snapshot)
						if err == nil {
							err = replaceDocumentExportFailureFiles(root, *refreshed)
						}
						if err != nil {
							t.logger.Warn("更新整本 Word 复核诊断失败", "task_id", taskID, "error", err)
							validationErr = fmt.Errorf("更新本轮 Word 导出诊断失败，请依据以下报错继续修复：%w", validationErr)
						} else {
							validationErr = fmt.Errorf("请重新读取 export-failure.json 和同目录下现有诊断文件，依据本轮复核问题继续修复：%w", validationErr)
						}
					}
				}
				return validationErr
			},
		},
		OnComplete: func(runCtx context.Context, _ string, id string, succeeded bool) error {
			<-persisted
			if !started {
				return errors.New("投标文件 AI 调整任务启动失败")
			}
			mu.Lock()
			defer mu.Unlock()
			err := validationErr
			if err == nil && (!succeeded || candidate == nil) {
				err = errors.New("投标文件 AI 调整未完成，可以继续调整")
			}
			var task map[string]any
			if err == nil {
				phase("saving", 95, "正在保存已核对的修订内容")
				task = documentAdjustmentTask(id, "success", "completed", 100, candidate.Summary, req, failure, candidate, verified)
				err = t.tpSvc.CommitDocumentAdjustment(runCtx, tenant, project, owner, id, sourceHash, candidate, task)
			}
			if err != nil {
				if verified != nil {
					if removeErr := t.artifacts.Delete(runCtx, tenant, verified.AssetID); removeErr != nil {
						t.logger.Warn("清理未确认的 Word 复核产物失败", "error", removeErr)
					}
				}
				task = documentAdjustmentTask(id, "error", "adjusting", 100, err.Error(), req, failure, nil, nil)
				if saveErr := t.tpSvc.SetDocumentAdjustmentState(runCtx, tenant, project, id, false, task); saveErr != nil {
					t.logger.Error("保存投标文件调整失败状态失败", "error", saveErr)
				}
			}
			t.MarkDone(id, task["status"].(string))
			latest, _ := t.tpSvc.LoadState(runCtx, tenant, project)
			if latest == nil {
				t.publishDocumentAdjustment(scope, owner, task, nil, service.ReplaceLatestDocumentAdjustment(history, task))
			} else if latest.BidDocumentAdjustmentTask["task_id"] == id {
				t.publishDocumentAdjustment(scope, owner, task, latest, latest.DocumentAdjustmentHistory)
			}
			return err
		},
	}, nil)
	if err != nil {
		return nil, httpx.NewAPIError(200, "TASK_FAILED", err.Error())
	}
	taskID = handle.TaskID
	message := "正在调整投标文件"
	if req.Fix != nil {
		message = fmt.Sprintf("正在修订 %d 项风险涉及的章节 · %s", len(req.Fix.Keys), req.Fix.Subjects[0])
	}
	task := documentAdjustmentTask(taskID, "running", "adjusting", 10, message, req, failure, nil, nil)
	task["documentId"] = state.DocumentID
	startedAt, _ = task["started_at"].(time.Time)
	nextSession := &service.DocumentAdjustmentSession{ID: handle.SessionID, File: handle.SessionFile, ProviderEndpoint: endpoint}
	history, err = t.tpSvc.StartDocumentAdjustment(ctx, tenant, project, task, nextSession)
	if err != nil {
		handle.Cancel()
		close(persisted)
		return nil, httpx.Internal(err)
	}
	t.track(taskID, content.DocumentAdjustmentTaskType, scope)
	t.publishDocumentAdjustment(scope, owner, task, nil, history)
	started = true
	close(persisted)
	go func() {
		<-handle.Done
		release()
	}()
	return &documentAdjustmentStart{
		Success: true, TaskID: taskID, Task: task,
		DocumentAdjustmentHistory: history, DocumentAdjustmentConversation: service.DocumentAdjustmentConversation(history),
	}, nil
}

func documentAdjustmentTask(id, status, phase string, progress int, message string, req documentAdjustmentRequest, failure *service.DocumentExportFailure, candidate *service.DocumentAdjustmentCandidate, verified *export.Result) map[string]any {
	task := adjustmentTask(id, status, req.Requirement, message)
	if req.Fix != nil {
		task["consistencyFix"] = req.Fix
	}
	task["type"], task["progress"] = content.DocumentAdjustmentTaskType, progress
	details := map[string]any{"origin": "user", "requirement": req.Requirement, "section_ids": req.SectionIDs, "phase": phase}
	if failure != nil {
		details["origin"], details["failure_id"] = "export", failure.ID
	}
	if req.retryOfTaskID != "" {
		details["retry_of_task_id"] = req.retryOfTaskID
	}
	if candidate != nil {
		details["summary"], details["changed_node_ids"] = candidate.Summary, candidate.ChangedIDs
	}
	if verified != nil {
		details["export_verified"] = true
		details["asset_id"] = verified.AssetID
		details["file_name"] = verified.FileName
		if verified.Warning != "" {
			details["warnings"] = strings.Split(verified.Warning, "\n")
		}
	}
	task["stats"] = map[string]any{"adjustment": details}
	return task
}

func (t *Task) publishDocumentAdjustment(scope bidScopeKey, owner string, task map[string]any, state *service.PlanState, history []service.DocumentAdjustmentRecord) {
	patch := map[string]any{"bidDocumentAdjustmentTask": task, "documentAdjustmentEnabled": true, "documentId": task["documentId"]}
	patch["documentAdjustmentHistory"] = history
	patch["documentAdjustmentConversation"] = service.DocumentAdjustmentConversation(history)
	if state != nil {
		patch["resolvedConsistencyIssues"] = state.ResolvedConsistencyIssues
		patch["documentId"] = state.DocumentID
		patch["outlineData"] = state.OutlineData
		patch["contentGenerationTask"] = state.ContentGenerationTask
		patch["contentGenerationSections"] = state.ContentGenerationSections
		patch["contentGenerationPlans"] = state.ContentGenerationPlans
		patch["contentGenerationRuntime"] = state.ContentGenerationRuntime
		patch["bidTemplateExists"] = state.BidTemplateExists
		patch["bidTemplateChapterIds"] = state.BidTemplateChapterIDs
		patch["rulePageCompileTask"] = state.RulePageCompileTask
	}
	t.publishTask(scope.tenantID, owner, scope.projectID, map[string]any{
		"projectId": scope.projectID, "task": task, "technicalPlanPatch": patch,
	})
}
