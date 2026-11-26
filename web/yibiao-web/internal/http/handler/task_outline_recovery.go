package handler

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/agent/outline"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func (t *Task) StartOutlineRecovery(ctx context.Context) {
	t.outlineRecoveryDone = make(chan struct{})
	go func() {
		defer close(t.outlineRecoveryDone)
		if err := t.recoverOutlineTasks(ctx); err != nil {
			t.logger.Error("恢复一级目录任务失败", "error", err)
		}
	}()
}

func (t *Task) recoverOutlineTasks(ctx context.Context) error {
	tasks, err := t.tpSvc.ListOutlineRestartTasks(ctx)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		recoveryCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		err := t.recoverOutlineTask(recoveryCtx, task)
		cancel()
		if err == nil || t.HasRunning(task.TaskID) {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		t.logger.Warn("目录任务无法恢复", "task_id", task.TaskID, "error", err)
		if err := t.tpSvc.InterruptOutlineAfterRestart(ctx, task); err != nil {
			t.logger.Error("写入目录任务中断状态失败", "task_id", task.TaskID, "error", err)
		}
	}
	return nil
}

func (t *Task) recoverOutlineTask(ctx context.Context, task service.OutlineRestartTask) error {
	if t.textAgent == nil || uuid.Validate(task.TaskID) != nil || t.HasRunning(task.TaskID) {
		return errors.New("目录运行记录无效")
	}
	if err := t.textAgent.StopPreviousSession(ctx, task.SessionID); err != nil {
		return err
	}
	plan := task.Plan
	if plan == nil || task.OwnerID == "" || task.WorkspaceDir != t.textAgent.WorkspacePath(task.TaskID) ||
		!validOutlineSession(t.textAgent.Workspaces().Root(), task) {
		return errors.New("缺少待确认目录或其有效会话")
	}
	for _, name := range []string{"outline-initial.json", "tender.md"} {
		if info, err := os.Stat(filepath.Join(task.WorkspaceDir, name)); err != nil || !info.Mode().IsRegular() {
			return errors.New("目录工作区缺少恢复材料")
		}
	}
	provider, model, err := t.settings.Provider(ctx, task.TenantID)
	if err != nil {
		return err
	}
	if plan.ProviderEndpoint != storage.HashBytes([]byte(provider.BaseURL)) {
		return errors.New("文本模型地址已变化")
	}
	var confirmed outline.Selection
	if plan.WordAdjustment != nil {
		confirmed, err = t.tpSvc.LoadConfirmedOutlineSelection(ctx, task.TenantID, task.ProjectID, task.TaskID)
		if err != nil {
			return err
		}
	}
	var wordSources []businesstemplate.WordSourceBlocks
	var markdownSources []outline.MarkdownSource
	if plan.WordAdjustment == nil && (plan.HasWordSources || plan.HasMarkdownSources) {
		state, err := t.tpSvc.LoadState(ctx, task.TenantID, task.ProjectID)
		if err != nil {
			return err
		}
		wordSources, markdownSources, err = t.outlineSources(ctx, task.TenantID, task.ProjectID, state)
		if err != nil {
			return err
		}
		if (len(wordSources) > 0) != plan.HasWordSources || (len(markdownSources) > 0) != plan.HasMarkdownSources {
			return errors.New("缺少上次生成一级目录时使用的原始招标文件")
		}
	}
	if err := t.tpSvc.PrepareOutlineRestart(ctx, task); err != nil {
		return err
	}

	scope := bidScopeKey{task.TenantID, task.ProjectID}
	ready := make(chan struct{})
	defer close(ready)
	originalPath := ""
	if plan.HasOriginal {
		originalPath = filepath.Join(task.WorkspaceDir, "original-plan.md")
	}
	_, err = t.outline.Start(ctx, outline.StartOptions{
		TenantID: task.TenantID, ProjectID: task.ProjectID, OwnerID: task.OwnerID,
		Provider: provider, Model: model, ToolDecls: t.toolDecls,
		Mode: plan.Mode, ProjectName: plan.ProjectName, MaxLevels: plan.MaxLevels,
		MinimumWords: plan.MinimumWords, MaximumWords: plan.MaximumWords, SectionWords: plan.SectionWords,
		OriginalMarkdownPath: originalPath, NoTechnicalScoreMode: plan.NoTechnicalScores,
		WordSources:          wordSources,
		MarkdownSources:      markdownSources,
		KnowledgeHashes:      plan.KnowledgeHashes,
		Resume:               &agent.ResumeSpec{TaskID: task.TaskID, WorkspaceDir: task.WorkspaceDir, SessionFile: plan.SessionFile},
		Ready:                ready,
		ResumeWordAdjustment: plan.WordAdjustment,
		ConfirmedSelection:   confirmed,
		SaveWordCheckpoint: func(ctx context.Context, id, sessionID string, state *outline.WordAdjustmentCheckpoint) error {
			return t.tpSvc.SaveOutlineWordAdjustmentCheckpoint(ctx, task.TenantID, task.ProjectID, id, sessionID, state)
		},
		OnWordAdjustment: func(ctx context.Context, id string, status outline.WordAdjustmentStatus) error {
			return t.publishOutlineWordAdjustment(ctx, task.TenantID, task.ProjectID, task.OwnerID, id, status)
		},
		ReviewSelection: func(ctx context.Context, taskID string, selection outline.Selection) (outline.Selection, error) {
			return t.waitForOutlineSelection(ctx, task.TenantID, task.ProjectID, task.OwnerID, taskID, selection, plan)
		},
		OnEvent: func(event agent.TaskEvent) {
			t.recordAndPublishOutlineStage(event, task.TenantID, task.ProjectID, task.OwnerID, task.TaskID)
		},
	})
	if err == nil {
		t.track(task.TaskID, "outline-generation", scope)
	}
	return err
}

func validOutlineSession(root string, task service.OutlineRestartTask) bool {
	file := task.Plan.SessionFile
	if filepath.Dir(file) != filepath.Join(root, "_sessions", task.TenantID) || filepath.Ext(file) != ".jsonl" {
		return false
	}
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	input, err := os.Open(file)
	if err != nil {
		return false
	}
	defer input.Close()
	var header struct {
		Type string `json:"type"`
		CWD  string `json:"cwd"`
	}
	line, err := bufio.NewReader(io.LimitReader(input, 4096)).ReadBytes('\n')
	return err == nil && json.Unmarshal(line, &header) == nil &&
		header.Type == "session" && filepath.Clean(header.CWD) == task.WorkspaceDir
}
