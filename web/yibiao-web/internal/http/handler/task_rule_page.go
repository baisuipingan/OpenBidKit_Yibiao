package handler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func (t *Task) SetRulePageWord(client *openxml.Client) {
	t.rulePageWord = client
}

func (t *Task) StartRulePageCompile(c echo.Context) error {
	if t.textAgent == nil || t.rulePageWord == nil {
		return httpx.Fail(c, "NOT_CONFIGURED", "规则编制或 Word 助手尚未就绪")
	}
	tenant, user := identity(c)
	project, err := projectID(c)
	if err != nil {
		return err
	}
	scope := bidScopeKey{tenant, project}
	release, err := t.reserveBidScope(scope)
	if err != nil {
		return err
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()

	ctx := c.Request().Context()
	state, err := t.tpSvc.LoadState(ctx, tenant, project)
	if err != nil {
		return err
	}
	switch state.ContentGenerationTask["status"] {
	case "running", "pausing", "paused":
		return httpx.Conflict("TASK_RUNNING", "请先完成或重置当前正文任务")
	}
	input, err := t.tpSvc.PrepareRulePage(ctx, tenant, project, state)
	if err != nil {
		if errors.Is(err, service.ErrBusinessTemplateUnavailable) || errors.Is(err, service.ErrRuleTablesUnavailable) {
			return httpx.Fail(c, "MISSING_RULE_TABLES", err.Error())
		}
		return err
	}
	provider, model, err := t.settings.Provider(ctx, tenant)
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}
	run := newRulePageRun(input, "")
	if err := t.tpSvc.SaveRulePageRun(ctx, tenant, project, "", "", run); err != nil {
		return httpx.Fail(c, "TASK_FAILED", err.Error())
	}
	started = true
	t.startRulePage(scope, user, input, run, provider, model, release)
	return httpx.OK(c, map[string]any{"success": true, "status": "running", "taskId": run.TaskID, "task": run.View()})
}

func newRulePageRun(input *service.RulePageInput, contentTaskID string) service.RulePageRun {
	run := service.RulePageRun{
		TaskID: uuid.NewString(), ContentTaskID: contentTaskID,
		Type: service.RulePageTaskType, Status: "running", Phase: "compiling", StartedAt: time.Now().UTC(),
		Message: "正在编制规则和页码",
	}
	if input != nil {
		run.BaseID, run.InputHash = input.BaseID(), input.Fingerprint()
	}
	return run
}

var (
	errRulePagePaused      = errors.New("规则和页码编制已暂停，可继续原任务")
	errRulePageInterrupted = errors.New("正文任务已结束，规则和页码编制已中断")
)

type rulePageWorker struct {
	stop context.CancelCauseFunc
	done chan struct{}
	err  error // read after done closes
}

func (t *Task) startRulePage(scope bidScopeKey, owner string, input *service.RulePageInput, run service.RulePageRun, provider agent.Provider, model agent.ModelConfig, release func()) {
	runCtx, cancel := context.WithCancelCause(context.Background())
	worker := &rulePageWorker{stop: cancel, done: make(chan struct{})}
	t.mu.Lock()
	t.rulePageWorkers[run.TaskID] = worker
	t.mu.Unlock()
	t.track(run.TaskID, service.RulePageTaskType, scope)
	t.publishRulePageState(scope, owner, run)
	go func() {
		defer close(worker.done)
		defer cancel(nil)
		if release != nil {
			defer release()
		}
		ctx, timeout := context.WithTimeout(runCtx, 12*time.Minute)
		defer timeout()
		err := t.executeRulePage(ctx, scope, owner, input, &run, provider, model)
		status := "success"
		if err != nil {
			status = "error"
			run.Message, run.Error = err.Error(), err.Error()
			switch context.Cause(ctx) {
			case errRulePagePaused:
				status, run.Message, run.Error = "paused", errRulePagePaused.Error(), ""
			case errRulePageInterrupted:
				status, run.Message, run.Error = "interrupted", errRulePageInterrupted.Error(), ""
			}
			run.Status = status
			if status == "error" {
				finishedAt := time.Now().UTC()
				run.FinishedAt = &finishedAt
			}
			finalCtx, finish := context.WithTimeout(context.Background(), 10*time.Second)
			defer finish()
			worker.err = t.tpSvc.SaveRulePageRun(finalCtx, scope.tenantID, scope.projectID, run.TaskID, "running", run)
			if worker.err != nil {
				t.logger.Warn("无法保存规则和页码任务状态", "task_id", run.TaskID, "error", worker.err)
			}
		}
		t.MarkDone(run.TaskID, status)
		t.mu.Lock()
		delete(t.rulePageWorkers, run.TaskID)
		t.mu.Unlock()
		t.publishRulePageState(scope, owner, run)
	}()
}

func (t *Task) executeRulePage(ctx context.Context, scope bidScopeKey, owner string, input *service.RulePageInput, run *service.RulePageRun, provider agent.Provider, model agent.ModelConfig) error {
	if run.Phase != "rendering" {
		spec := agent.TextTaskSpec{
			TenantID: scope.tenantID, ProjectID: scope.projectID, Provider: provider, Model: model,
			Prompt: input.Prompt, Timeout: 5 * time.Minute, MaxTokens: 16000,
		}
		tables, err := t.compileRuleTables(ctx, spec, input)
		if err != nil {
			return err
		}
		next := *run
		next.Tables, next.Phase, next.Message = tables, "rendering", "正在回填规则和页码 Word"
		if err := t.tpSvc.SaveRulePageRun(ctx, scope.tenantID, scope.projectID, run.TaskID, "running", next); err != nil {
			return err
		}
		*run = next
		t.publishRulePageState(scope, owner, *run)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	result := *run
	result.Status, result.Phase, result.Message = "success", "completed", "规则和页码编制完成"
	finishedAt := time.Now().UTC()
	result.FinishedAt = &finishedAt
	result.Tables = nil
	if err := t.tpSvc.FinishRulePage(ctx, t.rulePageWord, input, owner, run.Tables, result); err != nil {
		return err
	}
	*run = result
	return nil
}

func (t *Task) stopRulePage(ctx context.Context, run *service.RulePageRun, reason error) error {
	if run == nil || run.Status != "running" {
		return nil
	}
	t.mu.RLock()
	worker := t.rulePageWorkers[run.TaskID]
	t.mu.RUnlock()
	if worker == nil {
		return nil
	}
	worker.stop(reason)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-worker.done:
		return worker.err
	}
}

func (t *Task) compileRuleTables(ctx context.Context, spec agent.TextTaskSpec, input *service.RulePageInput) ([]businesstemplate.RuleTableFill, error) {
	response, err := t.textAgent.RunTextTask(ctx, spec)
	if err != nil {
		return nil, err
	}
	tables, err := businesstemplate.ReadRuleTableFills(response.Text, input.Tables, input.Outline)
	if err == nil {
		return tables, nil
	}
	spec.Prompt += "\n上一次输出无法写入。请依据模版修正以下问题，重新输出完整 JSON：" + err.Error()
	response, err = t.textAgent.RunTextTask(ctx, spec)
	if err != nil {
		return nil, err
	}
	return businesstemplate.ReadRuleTableFills(response.Text, input.Tables, input.Outline)
}

func (t *Task) publishRulePageState(scope bidScopeKey, owner string, run service.RulePageRun) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	state, err := t.tpSvc.LoadState(ctx, scope.tenantID, scope.projectID)
	if err != nil || state.RulePageCompileTask["task_id"] != run.TaskID {
		return
	}
	t.publishTask(scope.tenantID, owner, scope.projectID, map[string]any{
		"projectId": scope.projectID, "task": state.RulePageCompileTask,
		"technicalPlanPatch": map[string]any{"rulePageCompileTask": state.RulePageCompileTask,
			"contentGenerationRuntime": state.ContentGenerationRuntime},
	})
	if run.ContentTaskID != "" && t.contentHandler != nil && state.ContentGenerationTask["task_id"] == run.ContentTaskID {
		t.contentHandler.publishRulePageParentState(scope, owner, state)
	}
}

func (t *Task) rulePageAvailable() error {
	if t.textAgent == nil || t.rulePageWord == nil {
		return fmt.Errorf("规则编制或 Word 助手尚未就绪")
	}
	return nil
}
