package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"milobid-web/internal/service/workspace"
)

// TaskSpec 描述一个要执行的 Agent 任务。
type TaskSpec struct {
	TenantID  string
	ProjectID string
	// OwnerID 操作者 user_id，记入资产归属与工具调用上下文
	OwnerID string
	Type    string // bid-analysis | outline | global-facts | content | ...
	// ModelPresetID 可选指定管理员配置的模型预设 ID；设置后在存在预设路由器时优先按预设路由模型。
	ModelPresetID string

	// Provider 模型配置。生产环境从租户配置解密得到。
	Provider Provider
	Model    ModelConfig

	// Stages 阶段定义，由业务层构造（含 Prompt）
	Stages          []Stage
	StageValidators map[string]StageValidator
	StagePreparers  map[string]StagePreparer

	// WorkspaceInstructions 工作区约定（AGENTS.md 内容）
	WorkspaceInstructions string

	// ActiveTools 初始工具集
	ActiveTools []string

	// PrepareFiles 在创建会话前写入工作区。
	// 键是相对路径（如 "tender.md"），值是源文件绝对路径。
	// 必须在会话开始前就位，否则 Agent 第一次读文件会失败。
	PrepareFiles map[string]string

	// PrepareContent 在创建会话前写入工作区（直接给内容而非文件路径）。
	PrepareContent map[string][]byte

	// CustomTools 业务工具声明。由上层从 agenttool.Registry 取。
	// sidecar 会把它转成 HTTP 回调工具交给 Agent。
	CustomTools           []any
	DocumentHTMLFigures   bool
	CheckHTMLFigureLayout bool

	// OnComplete 任务结束后回调，用于把产物提交到资产库。
	// 参数：workspaceDir（产物所在目录）、succeeded（是否成功）。
	//
	// 这是「沙箱 → 资产库」的唯一出口。调研结论：
	// Agent 写文件 ≠ 用户能拿到文件，必须有显式的登记步骤。
	OnComplete func(ctx context.Context, workspaceDir string, taskID string, succeeded bool) error
	// Finalize replaces OnComplete and can publish the result after the task record is saved.
	Finalize func(ctx context.Context, workspaceDir, taskID string, agentFailure error) (publish func(), err error)
	// FinishAfterCommit keeps the task recoverable until its business state is saved.
	FinishAfterCommit bool
	OnPause           func(ctx context.Context, workspaceDir string, taskID string) error

	// ResumeFrom 从旧任务恢复时指定。
	//
	// 复用旧工作区及任务 ID。业务层指定续跑阶段，也可提供已落盘的 Pi 会话文件。
	ResumeFrom *ResumeSpec

	// ConversationFile loads prior Pi messages while creating a new task workspace.
	ConversationFile string

	Timeout time.Duration
}

// ErrCommitDeferred retains a completed task workspace for replay.
var ErrCommitDeferred = errors.New("task commit deferred")

// ResumeSpec 是任务恢复参数。
type ResumeSpec struct {
	// TaskID 旧任务 ID（工作区目录名就是它）
	TaskID string
	// WorkspaceDir 旧工作区绝对路径
	WorkspaceDir string
	SessionFile  string
}

// TaskHandle 是运行中任务的句柄。
type TaskHandle struct {
	TaskID      string
	SessionID   string
	SessionFile string
	// WorkspaceDir 工作区路径（调用方可能需要直接读产物）
	WorkspaceDir string
	Cancel       context.CancelFunc
	Pause        func(context.Context) error
	Done         <-chan struct{}
}

// TaskEvent 是转发给业务层的事件。
type TaskEvent struct {
	Type string
	Data json.RawMessage
}

// SessionContext 记录一个 Agent 会话的归属信息。
//
// 用途：sidecar 回调工具时，通过 sessionId 反查租户/项目/工作区。
// 这样工具 handler 不信任请求体里的 scope 字段，防越权。
type SessionContext struct {
	Type                  string
	TenantID              string
	ProjectID             string
	UserID                string
	TaskID                string
	SessionID             string
	WorkspaceDir          string
	SessionFile           string
	StartedAt             time.Time
	DocumentHTMLFigures   bool
	CheckHTMLFigureLayout bool
	stageValidators       map[string]StageValidator
	stagePreparers        map[string]StagePreparer
}

// Service 编排 Agent 任务。
type Service struct {
	client  *Client
	manager *Manager
	log     *slog.Logger
	// ws 管理临时工作区（任务结束即回收）
	ws *workspace.Manager

	mu               sync.RWMutex
	sessions         map[string]*SessionContext
	stageCallbackURL string

	// taskRuns 是任务运行记录（可为 nil，表示不做持久化）
	taskRuns        TaskRunRecorder
	recordTextUsage func(context.Context, string, string, int, int, int)

	// bus 是事件总线（可为 nil）。用于把 sidecar 的提问推给前端。
	bus                    EventPublisher
	autoAnswerEnabled      func(context.Context, string) (bool, error)
	presetProviderResolver ModelPresetProviderResolver
	questionTimers         sync.Map
	monitorHistory         monitorHistory
}

// MonitorTopic carries scoped timeline events and state refresh notices.
const MonitorTopic = "agent.monitor"

func (s *Service) notifyMonitor(spec TaskSpec) {
	s.publishMonitor(spec, struct{}{})
}

func (s *Service) publishMonitor(spec TaskSpec, payload any) {
	if s.bus == nil || spec.TenantID == "" || spec.OwnerID == "" || spec.ProjectID == "" {
		return
	}
	scope := EventScope{
		TenantID:  spec.TenantID,
		UserID:    spec.OwnerID,
		ProjectID: spec.ProjectID,
	}
	if item, ok := payload.(MonitorTimelineEvent); ok {
		var err error
		payload, err = s.monitorHistory.record(scope, item)
		if err != nil {
			s.log.Warn("记录执行监视器事件失败", "error", err)
			return
		}
	}
	s.bus.Publish(MonitorTopic, scope, payload)
}

// EventPublisher 是事件发布接口。
//
// 定义在 agent 包是为了避免依赖 events 包的具体实现。
type EventPublisher interface {
	Publish(topic string, scope EventScope, payload any)
}

// EventScope 是事件作用域。
type EventScope struct {
	TenantID  string
	UserID    string
	ProjectID string
}

// SetEventPublisher 注入事件发布器。
func (s *Service) SetEventPublisher(bus EventPublisher) {
	s.bus = bus
}

// SetAutoAnswerPreference sets the tenant-level auto-answer toggle reader.
func (s *Service) SetAutoAnswerPreference(read func(context.Context, string) (bool, error)) {
	s.autoAnswerEnabled = read
}

// ModelPresetProviderResolver 根据租户、项目与模型预设 ID 解析模型提供方配置。
type ModelPresetProviderResolver func(ctx context.Context, tenantID, projectID, presetID string) (Provider, ModelConfig, error)

// SetModelPresetProviderResolver 注入模型预设路由解析器。
func (s *Service) SetModelPresetProviderResolver(resolver ModelPresetProviderResolver) {
	s.presetProviderResolver = resolver
}

func (s *Service) resolvePresetProvider(ctx context.Context, tenantID, projectID, presetID string, current Provider, currentModel ModelConfig) (Provider, ModelConfig) {
	if s.presetProviderResolver == nil || tenantID == "" {
		return current, currentModel
	}
	// 仅在调用方明确传入 ModelPresetID，或尚未传入 Provider 但提供了 ProjectID 时自动按项目预设路由。
	if strings.TrimSpace(presetID) == "" && (current.BaseURL != "" || strings.TrimSpace(projectID) == "") {
		return current, currentModel
	}
	routed, routedModel, err := s.presetProviderResolver(ctx, tenantID, projectID, presetID)
	if err != nil || routed.BaseURL == "" || routed.APIKey == "" {
		return current, currentModel
	}
	if s.log != nil {
		s.log.Info("已按模型预设路由文本模型",
			"tenant_id", tenantID,
			"project_id", projectID,
			"model_preset_id", presetID,
			"model", routed.Model,
		)
	}
	return routed, routedModel
}

type questionTimer struct {
	deadline time.Time
	timer    *time.Timer
}

func (s *Service) QuestionAutoAnswerAt(id string) time.Time {
	if entry, ok := s.questionTimers.Load(id); ok {
		return entry.(questionTimer).deadline
	}
	return time.Time{}
}

func (s *Service) SuppressQuestionAutoAnswer(id string) {
	if entry, ok := s.questionTimers.LoadAndDelete(id); ok {
		entry.(questionTimer).timer.Stop()
	}
}

func (s *Service) scheduleQuestionAutoAnswer(ctx context.Context, scope EventScope, sessionID, questionID, answer string) time.Time {
	if s.autoAnswerEnabled == nil || answer == "" {
		return time.Time{}
	}
	enabled, err := s.autoAnswerEnabled(ctx, scope.TenantID)
	if err != nil || !enabled {
		return time.Time{}
	}
	const delay = 8 * time.Second
	deadline := time.Now().Add(delay)
	timer := time.AfterFunc(delay, func() {
		if _, scheduled := s.questionTimers.LoadAndDelete(questionID); !scheduled || ctx.Err() != nil {
			return
		}
		answerCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		enabled, err := s.autoAnswerEnabled(answerCtx, scope.TenantID)
		if err == nil && enabled {
			_ = s.client.AnswerQuestion(answerCtx, sessionID, questionID, answer)
		}
	})
	s.questionTimers.Store(questionID, questionTimer{deadline, timer})
	return deadline
}

// TaskRunRecorder 是任务记录的接口。
//
// 定义在 agent 包是为了避免循环依赖：
//
//	taskrun 依赖 store，agent 不直接依赖 taskrun 实现。
type TaskRunRecorder interface {
	Create(ctx context.Context, params TaskRunCreate) error
	Finish(ctx context.Context, taskID string, success bool, errMsg string)
	UpdateProgress(ctx context.Context, taskID string, progress map[string]any)
}

// TaskRunCreate 是创建任务记录的参数。
type TaskRunCreate struct {
	TenantID     string
	ProjectID    string
	TaskID       string
	Kind         string
	SessionID    string
	WorkspaceDir string
	OwnerID      string
}

// SetTaskRunRecorder 注入任务记录器。
func (s *Service) SetTaskRunRecorder(rec TaskRunRecorder) {
	s.taskRuns = rec
}

func (s *Service) SetTextUsageRecorder(record func(context.Context, string, string, int, int, int)) {
	s.recordTextUsage = record
}

// NewService 创建服务。
func NewService(client *Client, wsMgr *workspace.Manager, log *slog.Logger) *Service {
	return &Service{
		client:   client,
		manager:  NewManager(client),
		log:      log,
		ws:       wsMgr,
		sessions: make(map[string]*SessionContext),
	}
}

// LookupSession 按 sessionId 反查会话上下文。
func (s *Service) LookupSession(sessionID string) (*SessionContext, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ctx, ok := s.sessions[sessionID]
	return ctx, ok
}

// LookupTask 按 taskId 反查会话上下文。
func (s *Service) LookupTask(taskID string) (*SessionContext, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ctx := range s.sessions {
		if ctx.TaskID == taskID {
			return ctx, true
		}
	}
	return nil, false
}

func (s *Service) ActiveSessions(tenantID, userID, projectID string) []SessionContext {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sessions := make([]SessionContext, 0, len(s.sessions))
	for _, session := range s.sessions {
		if session.TenantID == tenantID && session.UserID == userID && session.ProjectID == projectID {
			sessions = append(sessions, *session)
		}
	}
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].StartedAt.Before(sessions[j].StartedAt)
	})
	return sessions
}

func (s *Service) registerSession(ctx *SessionContext) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[ctx.SessionID] = ctx
}

// truncateErr 截断错误信息，避免数据库里存超长文本。
func truncateErr(msg string) string {
	const limit = 500
	if len(msg) <= limit {
		return msg
	}
	return msg[:limit] + "…"
}

func (s *Service) unregisterSession(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, sessionID)
}

// StartTask 启动任务并返回句柄。事件通过 onEvent 回调推送。
//
// 生命周期：
//  1. 建工作目录
//  2. 建 sidecar 会话
//  3. 后台 goroutine 订阅事件流并转发
//  4. 启动任务
//  5. 任务结束时清理
func (s *Service) StartTask(ctx context.Context, spec TaskSpec, onEvent func(TaskEvent)) (*TaskHandle, error) {
	spec.Provider, spec.Model = s.resolvePresetProvider(ctx, spec.TenantID, spec.ProjectID, spec.ModelPresetID, spec.Provider, spec.Model)
	if spec.Provider.BaseURL == "" || spec.Provider.APIKey == "" {
		return nil, fmt.Errorf("未配置模型服务，请联系工作区管理员配置 API Key")
	}
	if len(spec.Stages) == 0 {
		return nil, fmt.Errorf("任务至少需要一个阶段")
	}
	if len(spec.StageValidators) > 0 || len(spec.StagePreparers) > 0 {
		if s.stageCallbackURL == "" {
			return nil, fmt.Errorf("Agent 阶段校验回调尚未配置")
		}
		spec.Stages = append([]Stage(nil), spec.Stages...)
		for i := range spec.Stages {
			if spec.StagePreparers[spec.Stages[i].ID] != nil {
				spec.Stages[i].PrepareURL = s.stageCallbackURL
			}
			if spec.StageValidators[spec.Stages[i].ID] != nil {
				spec.Stages[i].ValidateURL = s.stageCallbackURL
			}
		}
	}

	// 恢复模式：复用旧工作区和旧 taskID
	var taskID string
	var workspaceDir string
	var err error

	if spec.ResumeFrom != nil && spec.ResumeFrom.TaskID != "" {
		taskID = spec.ResumeFrom.TaskID
		workspaceDir = spec.ResumeFrom.WorkspaceDir
		if workspaceDir == "" {
			return nil, fmt.Errorf("恢复任务缺少工作区路径")
		}
		// 校验目录还在（可能被清理任务回收了）
		if _, statErr := os.Stat(workspaceDir); statErr != nil {
			return nil, fmt.Errorf("恢复失败：工作区不存在（%s）", workspaceDir)
		}
		s.log.Info("从旧工作区恢复任务",
			slog.String("task_id", taskID),
			slog.String("workspace", workspaceDir),
		)
	} else {
		taskID = uuid.NewString()
		// 工作区是临时的：<wsRoot>/<taskID>/
		// 生命周期由 workspace.Manager 管，任务结束标记回收
		workspaceDir, err = s.ws.Create(taskID)
		if err != nil {
			return nil, fmt.Errorf("创建工作区失败: %w", err)
		}
	}

	// 关键时序：必须在创建会话之前把输入文件放进工作区，
	// 否则 Agent 第一轮读文件就会失败。
	//
	// 恢复模式下只补缺失的输入文件（如 tender.md 还可能被清理），
	// **不覆盖已有的产物**（sections/*.md、manifest）——
	// 覆盖就等于把上次的成果清零了。
	if err := s.prepareInputs(workspaceDir, spec, spec.ResumeFrom != nil); err != nil {
		return nil, fmt.Errorf("准备工作区文件失败: %w", err)
	}

	// 会话持久化目录（跨重启恢复用）
	// 放在工作区根目录下的 _sessions，与临时工作区区分开
	sessionsDir := filepath.Join(s.ws.Root(), "_sessions", spec.TenantID)

	sessionFile := spec.ConversationFile
	if spec.ResumeFrom != nil {
		sessionFile = spec.ResumeFrom.SessionFile
	} else if sessionFile != "" {
		if filepath.Dir(sessionFile) != sessionsDir || filepath.Ext(sessionFile) != ".jsonl" {
			return nil, fmt.Errorf("Pi 会话文件位置无效")
		}
		info, err := os.Lstat(sessionFile)
		if os.IsNotExist(err) {
			sessionFile = ""
		} else if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("无法恢复 Pi 会话文件")
		}
	}
	summary := false
	created, err := s.client.CreateSession(ctx, CreateSessionRequest{
		WorkspaceDir:          workspaceDir,
		SessionsDir:           sessionsDir,
		SessionFile:           sessionFile,
		Provider:              spec.Provider,
		ModelConfig:           spec.Model,
		WorkspaceInstructions: spec.WorkspaceInstructions,
		ActiveTools:           spec.ActiveTools,
		CustomTools:           spec.CustomTools,
		SummaryEnabled:        &summary,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 Agent 会话失败: %w", err)
	}

	// 注册会话上下文：供工具回调反查
	s.registerSession(&SessionContext{
		Type:                  spec.Type,
		TenantID:              spec.TenantID,
		ProjectID:             spec.ProjectID,
		UserID:                spec.OwnerID,
		TaskID:                taskID,
		SessionID:             created.SessionID,
		WorkspaceDir:          workspaceDir,
		SessionFile:           created.SessionFile,
		StartedAt:             time.Now(),
		DocumentHTMLFigures:   spec.DocumentHTMLFigures,
		CheckHTMLFigureLayout: spec.CheckHTMLFigureLayout,
		stageValidators:       spec.StageValidators,
		stagePreparers:        spec.StagePreparers,
	})

	// 持久化任务记录（失败不影响任务本身）
	if s.taskRuns != nil {
		if err := s.taskRuns.Create(ctx, TaskRunCreate{
			TenantID:     spec.TenantID,
			ProjectID:    spec.ProjectID,
			TaskID:       taskID,
			Kind:         spec.Type,
			SessionID:    created.SessionID,
			WorkspaceDir: workspaceDir,
			OwnerID:      spec.OwnerID,
		}); err != nil {
			if spec.OnPause != nil || spec.ResumeFrom != nil {
				s.unregisterSession(created.SessionID)
				cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cleanupCancel()
				_ = s.client.Delete(cleanupCtx, created.SessionID)
				return nil, err
			}
			s.log.Warn("写任务记录失败", slog.String("error", err.Error()))
		}
	}

	if spec.ResumeFrom != nil {
		if err := s.ws.Reopen(taskID); err != nil {
			s.unregisterSession(created.SessionID)
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cleanupCancel()
			_ = s.client.Delete(cleanupCtx, created.SessionID)
			if s.taskRuns != nil {
				s.taskRuns.Finish(ctx, taskID, false, truncateErr(err.Error()))
			}
			s.notifyMonitor(spec)
			return nil, fmt.Errorf("恢复工作区失败: %w", err)
		}
	}

	s.log.Info("Agent 会话已创建",
		slog.String("task_id", taskID),
		slog.String("session_id", created.SessionID),
		slog.String("type", spec.Type),
		slog.String("workspace", workspaceDir),
	)

	// 任务级 context：取消时同时停事件流和任务
	taskCtx, cancel := context.WithCancel(context.Background())
	if spec.Timeout > 0 {
		taskCtx, cancel = context.WithTimeout(context.Background(), spec.Timeout)
	}

	done := make(chan struct{})
	var pauseMu sync.Mutex
	var pauseRequested, finalizing bool
	var pauseErr error
	handle := &TaskHandle{
		TaskID:       taskID,
		SessionID:    created.SessionID,
		SessionFile:  created.SessionFile,
		WorkspaceDir: workspaceDir,
		Cancel:       cancel,
		Done:         done,
	}
	if spec.OnPause != nil {
		handle.Pause = func(ctx context.Context) error {
			pauseMu.Lock()
			if !pauseRequested && !finalizing {
				pauseRequested = true
				if err := s.client.cancelAndWait(ctx, created.SessionID); err != nil {
					pauseRequested = false
					pauseMu.Unlock()
					return err
				}
				cancel()
			}
			pauseMu.Unlock()
			select {
			case <-done:
				return pauseErr
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	s.manager.Register(taskID, cancel)
	s.notifyMonitor(spec)

	// 任务成功标志：由事件流里的 task_end 设置
	var successFlag int32
	// 失败原因：从 stage_failed / task_end.error / 事件流异常里收集
	var failureReason string

	// 后台订阅事件流
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		var pendingQuestionID string
		defer func() {
			if pendingQuestionID != "" {
				s.SuppressQuestionAutoAnswer(pendingQuestionID)
				if s.bus != nil {
					s.bus.Publish("agent.question", EventScope{
						TenantID: spec.TenantID, UserID: spec.OwnerID, ProjectID: spec.ProjectID,
					}, nil)
				}
				pendingQuestionID = ""
			}
			wg.Done()
		}()
		var timeline *monitorTimeline
		if s.bus != nil && spec.OwnerID != "" && spec.ProjectID != "" {
			timeline = newMonitorTimeline(taskID, spec)
		}
		err := s.client.StreamEvents(taskCtx, created.SessionID, func(raw json.RawMessage) {
			// 解析类型
			var head struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(raw, &head)
			if timeline != nil {
				if item, ok := timeline.event(head.Type, raw); ok {
					s.publishMonitor(spec, item)
				}
			}
			if head.Type == "text_usage" && s.recordTextUsage != nil {
				var usage struct {
					Input  int `json:"input"`
					Output int `json:"output"`
					Cached int `json:"cached"`
				}
				if json.Unmarshal(raw, &usage) == nil {
					s.recordTextUsage(taskCtx, spec.TenantID, spec.Provider.Model, usage.Input, usage.Output, usage.Cached)
				}
			}

			// 转发给业务层
			if onEvent != nil {
				onEvent(TaskEvent{Type: head.Type, Data: raw})
			}

			// 任务结束：记录成败并触发清理
			if head.Type == "task_end" {
				var tail struct {
					Status string `json:"status"`
					Error  string `json:"error"`
				}
				_ = json.Unmarshal(raw, &tail)
				if tail.Status == "success" {
					atomic.StoreInt32(&successFlag, 1)
				} else if tail.Error != "" && failureReason == "" {
					failureReason = truncateErr(strings.ReplaceAll(tail.Error, spec.Provider.APIKey, "（已隐藏）"))
				}
				cancel()
			}

			// 提问：推给前端（SSE topic agent.question）
			//
			// 前端 AgentQuestionDialogProvider 订阅这个 topic，
			// 收到后弹窗让用户回答。
			if head.Type == "user_question" {
				var q struct {
					QuestionID    string   `json:"questionId"`
					SessionID     string   `json:"sessionId"`
					Question      string   `json:"question"`
					Options       []string `json:"options"`
					DefaultAnswer string   `json:"defaultAnswer"`
					CustomOption  string   `json:"customOption"`
				}
				_ = json.Unmarshal(raw, &q)
				pendingQuestionID = q.QuestionID

				if s.bus != nil {
					opts, recommended := QuestionOptions(q.Options, q.DefaultAnswer, q.CustomOption)

					scope := EventScope{
						TenantID:  spec.TenantID,
						UserID:    spec.OwnerID,
						ProjectID: spec.ProjectID,
					}
					payload := map[string]any{
						"question_id": q.QuestionID,
						"task_id":     taskID,
						"session_id":  q.SessionID,
						"project_id":  spec.ProjectID,
						"task_title":  spec.Type,
						"question":    q.Question,
						"options":     opts,
						"asked_at":    time.Now().Format(time.RFC3339),
						"is_primary":  true,
					}
					if autoAt := s.scheduleQuestionAutoAnswer(taskCtx, scope, q.SessionID, q.QuestionID, recommended); !autoAt.IsZero() {
						payload["auto_answer_at"] = autoAt
					}
					s.bus.Publish("agent.question", scope, payload)
				}
			}

			if head.Type == "tool_end" {
				var tool struct {
					ToolName string `json:"toolName"`
					Result   struct {
						Details struct {
							QuestionID string `json:"questionId"`
						} `json:"details"`
					} `json:"result"`
				}
				if json.Unmarshal(raw, &tool) == nil && tool.ToolName == "ask_user" {
					qid := tool.Result.Details.QuestionID
					if qid == "" {
						qid = pendingQuestionID
					}
					if qid != "" {
						s.SuppressQuestionAutoAnswer(qid)
					}
					if qid == "" || pendingQuestionID == qid {
						pendingQuestionID = ""
					}
					if s.bus != nil {
						s.bus.Publish("agent.question", EventScope{
							TenantID: spec.TenantID, UserID: spec.OwnerID, ProjectID: spec.ProjectID,
						}, nil)
					}
				}
			}

			// 阶段失败：记下原因
			if head.Type == "stage_failed" && failureReason == "" {
				var sf struct {
					Error string `json:"error"`
				}
				_ = json.Unmarshal(raw, &sf)
				if sf.Error != "" {
					failureReason = truncateErr(strings.ReplaceAll(sf.Error, spec.Provider.APIKey, "（已隐藏）"))
				}
			}

			// 空闲超时：记下原因
			if head.Type == "idle_timeout" && failureReason == "" {
				failureReason = "任务卡死（长时间无活动）"
			}
		})
		if err != nil && taskCtx.Err() == nil {
			if failureReason == "" {
				failureReason = truncateErr("事件流异常: " + err.Error())
			}
			s.log.Error("事件流异常",
				slog.String("task_id", taskID),
				slog.String("error", err.Error()),
			)
			if timeline != nil {
				if item, ok := timeline.event("stream_error", json.RawMessage("{}")); ok {
					s.publishMonitor(spec, item)
				}
			}
			if onEvent != nil {
				errEvent, _ := json.Marshal(map[string]any{
					"type":  "stream_error",
					"error": err.Error(),
				})
				onEvent(TaskEvent{Type: "stream_error", Data: errEvent})
			}
		}
	}()

	// 启动任务
	runReq := RunRequest{
		TaskID: taskID,
		Stages: spec.Stages,
	}
	if spec.Timeout > 0 {
		runReq.TimeoutMs = spec.Timeout.Milliseconds()
	}

	if _, err := s.client.Run(ctx, created.SessionID, runReq); err != nil {
		cancel()
		s.manager.Unregister(taskID)
		s.unregisterSession(created.SessionID)
		if s.taskRuns != nil {
			s.taskRuns.Finish(ctx, taskID, false, truncateErr(err.Error()))
		}
		// 清理已创建的会话
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = s.client.Delete(cleanupCtx, created.SessionID)
		s.notifyMonitor(spec)
		return nil, fmt.Errorf("启动 Agent 任务失败: %w", err)
	}

	// 任务结束时：提交产物 → 清理会话 → 标记工作区可回收
	go func() {
		defer close(done)
		<-taskCtx.Done()
		wg.Wait()
		s.manager.Unregister(taskID)

		// 判断任务是否成功（由 onEvent 记录，见下方 succeeded 变量）
		succeeded := atomic.LoadInt32(&successFlag) == 1
		pauseMu.Lock()
		finalizing = true
		paused := pauseRequested && !succeeded
		pauseMu.Unlock()

		finish := func() {
			if s.taskRuns == nil || paused {
				return
			}
			if !succeeded && failureReason == "" {
				failureReason = "任务未成功完成（原因未知）"
			}
			s.taskRuns.Finish(context.Background(), taskID, succeeded, failureReason)
		}
		if !spec.FinishAfterCommit {
			finish()
		}

		commitDeferred := false
		var publish func()
		// 关键：先把产物提交到资产库，再清理。
		// 顺序不能反，否则产物就丢了。
		if !paused && (spec.OnComplete != nil || spec.Finalize != nil) {
			commitCtx, commitCancel := context.WithTimeout(context.Background(), 3*time.Minute)
			var err error
			if spec.Finalize != nil {
				var agentFailure error
				if !succeeded {
					if failureReason == "" {
						failureReason = "任务未成功完成（原因未知）"
					}
					agentFailure = errors.New(failureReason)
				}
				publish, err = spec.Finalize(commitCtx, workspaceDir, taskID, agentFailure)
			} else {
				err = spec.OnComplete(commitCtx, workspaceDir, taskID, succeeded)
			}
			if err != nil {
				s.log.Error("提交产物失败",
					slog.String("task_id", taskID),
					slog.String("error", err.Error()),
				)
				if spec.FinishAfterCommit {
					commitDeferred = errors.Is(err, ErrCommitDeferred)
					if succeeded || failureReason == "" || commitDeferred {
						failureReason = truncateErr(err.Error())
					}
					succeeded = false
				}
			}
			commitCancel()
		}
		if spec.FinishAfterCommit {
			finish()
		}
		// 清理 sidecar 会话
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if err := s.client.Delete(cleanupCtx, created.SessionID); err != nil {
			s.log.Warn("清理会话失败",
				slog.String("session_id", created.SessionID),
				slog.String("error", err.Error()),
			)
		}

		// 注销会话上下文
		s.unregisterSession(created.SessionID)

		// 标记工作区可回收（不立即删除，留时间排查）
		if paused {
			checkpointCtx, checkpointCancel := context.WithTimeout(context.Background(), 3*time.Minute)
			pauseErr = spec.OnPause(checkpointCtx, workspaceDir, taskID)
			checkpointCancel()
			if pauseErr != nil && s.taskRuns != nil {
				s.taskRuns.Finish(context.Background(), taskID, false, truncateErr(pauseErr.Error()))
			}
		} else if !commitDeferred {
			if err := s.ws.Release(taskID, succeeded); err != nil {
				s.log.Warn("标记工作区回收失败",
					slog.String("task_id", taskID),
					slog.String("error", err.Error()),
				)
			}
		}

		if publish != nil {
			publish()
		}
		s.notifyMonitor(spec)
		s.log.Info("Agent 任务已清理", slog.String("task_id", taskID))
	}()

	return handle, nil
}

// prepareInputs 把任务所需的输入文件写入工作区。
func (s *Service) prepareInputs(workspace string, spec TaskSpec, resume bool) error {
	for rel, src := range spec.PrepareFiles {
		dst := filepath.Join(workspace, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}

		// 恢复模式：已存在的文件不覆盖。
		// tender.md 等输入文件如果还在，内容是一样的，不必重写；
		// 如果真的丢了（被清理），这里会补上。
		if resume {
			if _, statErr := os.Stat(dst); statErr == nil {
				continue
			}
		}

		data, err := os.ReadFile(src)
		if err != nil {
			return fmt.Errorf("读取 %s 失败: %w", src, err)
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return fmt.Errorf("写入 %s 失败: %w", dst, err)
		}
	}

	for rel, content := range spec.PrepareContent {
		dst := filepath.Join(workspace, rel)

		// 恢复模式：**绝不覆盖已存在的进度文件**。
		// content-manifest.json 记录着上次生成到哪一节，
		// 覆盖就等于把断点信息清零，恢复也就没意义了。
		if resume {
			if _, statErr := os.Stat(dst); statErr == nil {
				continue
			}
		}

		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, content, 0o644); err != nil {
			return fmt.Errorf("写入 %s 失败: %w", dst, err)
		}
	}
	return nil
}

// CancelTask 取消任务。
func (s *Service) CancelTask(taskID string) bool {
	return s.manager.Cancel(taskID)
}

// Healthy 检查 sidecar 是否可用。
func (s *Service) Healthy(ctx context.Context) error {
	return s.client.Health(ctx)
}

// WorkspacePath 返回某任务的绝对工作目录。
func (s *Service) WorkspacePath(taskID string) string {
	return s.ws.Path(taskID)
}

// Workspaces 暴露工作区管理器（供清理任务使用）。
func (s *Service) Workspaces() *workspace.Manager { return s.ws }
