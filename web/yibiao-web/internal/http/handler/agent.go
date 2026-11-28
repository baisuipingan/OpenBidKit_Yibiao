package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/taskrun"
	"github.com/patrick/yibiao-web/internal/store"
)

// Agent 处理 Agent 相关接口。
type Agent struct {
	svc      *agent.Service
	metrics  *service.UsageRecorder
	settings *settings.Service
	projects *store.Queries
	taskRuns *taskrun.Service
	assets   *artifact.Service
	// toolDecls 可用的业务工具声明，由路由装配时注入
	toolDecls []any
}

// SetTools 注入可用工具声明。
func (h *Agent) SetTools(decls []any) {
	h.toolDecls = decls
}

// NewAgent 创建 handler。
func NewAgent(svc *agent.Service, metrics *service.UsageRecorder, settingsSvc *settings.Service, projects *store.Queries, taskRuns *taskrun.Service, assets *artifact.Service) *Agent {
	return &Agent{svc: svc, metrics: metrics, settings: settingsSvc, projects: projects, taskRuns: taskRuns, assets: assets}
}

// Register 注册路由。已登录。
func (h *Agent) Register(g *echo.Group) {
	admin := middleware.RequireAdministrator
	// 健康检查：确认 sidecar 可达
	g.POST("/agent/health", h.Health, admin)
	g.POST("/agent/get-status", h.Status)
	g.POST("/agent/monitor", h.Monitor, admin)
	g.POST("/agent/monitor-task", h.MonitorTask, admin)
	g.GET("/agent/monitor-task/:taskId/outputs/:assetId/download", h.DownloadMonitorTaskOutput, admin)
	g.POST("/developer-token-stats/get", h.TokenStats, admin)
	g.POST("/developer-token-stats/reset", h.ResetTokenStats, admin)

	// 自检：跑一个最小 Agent 任务，验证整条链路
	g.POST("/agent/self-check", h.SelfCheck, admin)

	// 取消任务
	g.POST("/agent/cancel", h.Cancel)
}

func (h *Agent) TokenStats(c echo.Context) error {
	return h.textTokenStats(c, false)
}

func (h *Agent) ResetTokenStats(c echo.Context) error {
	return h.textTokenStats(c, true)
}

func (h *Agent) textTokenStats(c echo.Context, reset bool) error {
	tenant, _ := identity(c)
	enabled, err := h.settings.DeveloperMode(c.Request().Context(), tenant)
	if err != nil {
		return httpx.Internal(err)
	}
	if !enabled {
		return httpx.Forbidden("请先启用开发者模式")
	}
	if reset {
		h.metrics.ResetText(tenant)
	}
	totals := h.metrics.Get(tenant)
	var ratio float64
	if totals.PromptTokens != 0 {
		ratio = float64(totals.CachedTokens) / float64(totals.PromptTokens)
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return httpx.OK(c, map[string]any{
		"request_count": totals.TextRequests,
		"input_tokens":  totals.PromptTokens,
		"output_tokens": totals.OutputTokens,
		"total_tokens":  totals.PromptTokens + totals.OutputTokens,
		"cached_tokens": totals.CachedTokens,
		"cache_ratio":   ratio,
	})
}

func (h *Agent) Status(c echo.Context) error {
	tenantID, userID := identity(c)
	project, err := projectID(c)
	if err != nil {
		return err
	}
	now := time.Now()
	phase, message, sessions := h.runtimeStatus(c.Request().Context(), tenantID, userID, project)
	active := make([]map[string]any, 0, len(sessions))
	for _, session := range sessions {
		active = append(active, map[string]any{
			"task_id": session.TaskID, "session_id": session.SessionID, "title": session.Type,
			"stage": "running", "progress_text": "正在执行", "started_at": session.StartedAt,
			"last_activity_at": session.StartedAt, "elapsed_seconds": int(now.Sub(session.StartedAt).Seconds()),
			"idle_seconds": 0,
		})
	}
	return httpx.OK(c, map[string]any{
		"runtime_id": "pi", "runtime_name": "Pi Agent", "phase": phase,
		"healthy": phase != "unhealthy", "message": message, "updated_at": now, "active_tasks": active,
	})
}

func (h *Agent) runtimeStatus(ctx context.Context, tenantID, userID, project string) (phase, message string, sessions []agent.SessionContext) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	healthErr := h.svc.Healthy(ctx)
	sessions = h.svc.ActiveSessions(tenantID, userID, project)
	switch {
	case healthErr != nil:
		return "unhealthy", "智能体暂不可用", sessions
	case len(sessions) != 0:
		return "running", "智能体正在执行任务", sessions
	default:
		return "idle", "智能体已就绪", sessions
	}
}

// Health 检查 sidecar 可用性。
func (h *Agent) Health(c echo.Context) error {
	ctx, cancel := context.WithTimeout(c.Request().Context(), 5*time.Second)
	defer cancel()

	if err := h.svc.Healthy(ctx); err != nil {
		return httpx.Fail(c, "AGENT_UNAVAILABLE", err.Error())
	}
	return httpx.OK(c, map[string]any{
		"available": true,
		"runtime":   "pi",
	})
}

// SelfCheckRequest 是自检请求。
type SelfCheckRequest struct {
	// Provider 是可选的模型配置。不传则用租户配置（与桌面版 configStore.load 一致）。
	Provider *struct {
		BaseURL string `json:"baseUrl"`
		APIKey  string `json:"apiKey"`
		Model   string `json:"model"`
	} `json:"provider"`
	// Prompt 自定义测试提示词（完整 Agent 任务链路时使用；设置页自检可不传）
	Prompt string `json:"prompt"`
}

// selfCheckStep 对应前端 AgentSelfCheckStep。
type selfCheckStep struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Status      string `json:"status"`
	Message     string `json:"message,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	StartedAt   string `json:"started_at,omitempty"`
	CompletedAt string `json:"completed_at,omitempty"`
	DurationMs  int64  `json:"duration_ms,omitempty"`
}

// SelfCheck 返回设置页期望的 AgentSelfCheckResult JSON。
//
// 桌面版：Settings 调 agent.selfCheck() 无参，Main 从 configStore 读模型配置。
// Web 版：bridge 发 POST /api/agent/self-check {}，必须回落到租户已保存配置；
// 且响应必须是 JSON 结果对象（不是 SSE），否则 bridge 会报 INVALID_RESPONSE。
func (h *Agent) SelfCheck(c echo.Context) error {
	tenantID, _ := identity(c)
	started := time.Now()
	checkedAt := started.UTC().Format(time.RFC3339Nano)

	var req SelfCheckRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	steps := []selfCheckStep{
		{ID: "environment", Label: "环境与模型配置", Status: "pending"},
		{ID: "runtime", Label: "Agent 运行时", Status: "pending"},
		{ID: "model-normal", Label: "模型普通请求", Status: "pending"},
		{ID: "model-stream", Label: "模型流式请求", Status: "pending"},
		{ID: "agent-tool", Label: "Pi 工具执行", Status: "pending"},
		{ID: "output", Label: "自检产物校验", Status: "pending"},
	}

	mark := func(id, status, message string) {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		for i := range steps {
			if steps[i].ID != id {
				continue
			}
			if status == "running" {
				steps[i].StartedAt = now
			} else {
				steps[i].CompletedAt = now
				if steps[i].StartedAt != "" {
					if t0, err := time.Parse(time.RFC3339Nano, steps[i].StartedAt); err == nil {
						steps[i].DurationMs = time.Since(t0).Milliseconds()
					}
				}
			}
			steps[i].Status = status
			steps[i].Message = message
			steps[i].UpdatedAt = now
			return
		}
	}
	skipPending := func(reason string) {
		for i := range steps {
			if steps[i].Status == "pending" {
				steps[i].Status = "skipped"
				steps[i].Message = reason
				steps[i].UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			}
		}
	}

	result := map[string]any{
		"report_version": 1,
		"check_id":       uuid.NewString(),
		"success":        false,
		"repaired":       false,
		"runtime_id":     "pi",
		"runtime_name":   "Pi Agent",
		"status":         "error",
		"message":        "",
		"checked_at":     checkedAt,
		"duration_ms":    0,
		"log_dir":        "",
		"log_file":       "",
		"runtime_root":   "",
		"workspace_dir":  "",
		"output_file":    "",
		"output_path":    "",
		"steps":          steps,
		"sections":       []any{},
		"detail_text":    "",
	}

	finish := func(success bool, status, message string) error {
		skipPending("因前置条件不足未执行")
		result["success"] = success
		result["status"] = status
		result["message"] = message
		var details strings.Builder
		fmt.Fprintf(&details, "Pi Agent 自检报告\n编号 %s\n时间 %s\n结果 %s\n", result["check_id"], checkedAt, message)
		for _, step := range steps {
			fmt.Fprintf(&details, "\n%s [%s] %d ms\n%s\n", step.Label, step.Status, step.DurationMs, step.Message)
		}
		result["detail_text"] = details.String()
		result["duration_ms"] = time.Since(started).Milliseconds()
		result["steps"] = steps
		if !success {
			result["error"] = map[string]any{"message": message}
			result["diagnostics"] = map[string]any{"message": message}
		}
		return httpx.OK(c, result)
	}

	// 1) 模型配置：请求优先，否则租户库（桌面版等价于 configStore.load）
	mark("environment", "running", "正在读取模型配置")
	provider, providerSource, err := h.resolveSelfCheckProvider(c, tenantID, req)
	if err != nil {
		mark("environment", "error", err.Error())
		return finish(false, "error", err.Error())
	}
	if strings.TrimSpace(provider.Model) == "" {
		message := "未配置模型名称，请在设置中选择文本模型"
		mark("environment", "error", message)
		return finish(false, "error", message)
	}
	mark("environment", "success", fmt.Sprintf("已加载文本模型配置（来源 %s）", providerSource))
	result["model_config"] = map[string]any{
		"base_url": diagnosticEndpoint(provider.BaseURL),
		"model":    provider.Model,
		"source":   providerSource,
		// 不回传 api_key
		"has_api_key": provider.APIKey != "",
	}

	ctx := c.Request().Context()
	mark("runtime", "running", "正在检查 Agent sidecar")
	healthErr := errors.New("Agent sidecar 未配置")
	if h.svc != nil {
		healthCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		healthErr = h.svc.Healthy(healthCtx)
		cancel()
	}
	if healthErr != nil {
		message := "无法连接 Pi Agent sidecar，请检查运行服务状态"
		mark("runtime", "error", message)
		return finish(false, "error", message)
	}
	mark("runtime", "success", "Agent sidecar 可达")

	probes := []struct {
		id       string
		stream   bool
		deadline time.Duration
		message  string
	}{
		{"model-normal", false, 8 * time.Second, "收到有效的模型文本响应"},
		{"model-stream", true, 10 * time.Second, "收到完整 SSE 文本流"},
	}
	var firstFailure string
	for _, probe := range probes {
		mark(probe.id, "running", "正在发送自检请求")
		probeCtx, cancel := context.WithTimeout(ctx, probe.deadline)
		err := agent.ProbeTextModel(probeCtx, provider, probe.stream)
		cancel()
		if err != nil {
			message := diagnosticStepError(err)
			mark(probe.id, "error", message)
			if firstFailure == "" {
				firstFailure = message
			}
			continue
		}
		mark(probe.id, "success", probe.message)
	}
	if firstFailure != "" {
		return finish(false, "error", firstFailure)
	}

	failedStep := "agent-tool"
	mark(failedStep, "running", "正在创建受控 Pi 会话并调用自检工具")
	toolCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	err = h.svc.CheckDiagnosticTool(toolCtx, provider, func() {
		mark("agent-tool", "success", "Pi 已成功调用自检工具")
		failedStep = "output"
		mark(failedStep, "running", "正在读取并比较本次自检产物")
	})
	if err != nil {
		message := diagnosticStepError(err)
		mark(failedStep, "error", message)
		return finish(false, "error", message)
	}
	mark("output", "success", "产物内容与本次自检值一致")
	return finish(true, "normal", "Pi Agent 自检通过：模型请求、工具执行和产物校验均已完成")
}

func diagnosticStepError(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "自检步骤超时"
	case errors.Is(err, context.Canceled):
		return "自检已取消"
	default:
		return err.Error()
	}
}

func diagnosticEndpoint(value string) string {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" {
		return ""
	}
	parsed.User, parsed.RawQuery, parsed.Fragment = nil, "", ""
	parsed.ForceQuery = false
	return parsed.String()
}

// resolveSelfCheckProvider 取自检用的模型配置。
func (h *Agent) resolveSelfCheckProvider(c echo.Context, tenantID string, req SelfCheckRequest) (agent.Provider, string, error) {
	if req.Provider != nil {
		baseURL := strings.TrimSpace(req.Provider.BaseURL)
		apiKey := strings.TrimSpace(req.Provider.APIKey)
		model := strings.TrimSpace(req.Provider.Model)
		if baseURL != "" && apiKey != "" && apiKey != configuredAPIKeyPlaceholder {
			return agent.Provider{BaseURL: baseURL, APIKey: apiKey, Model: model}, "request", nil
		}
	}

	if h.settings == nil {
		return agent.Provider{}, "", fmt.Errorf("请在请求中提供 provider（baseUrl/apiKey/model），或先在设置中配置模型")
	}

	p, _, err := h.settings.Provider(c.Request().Context(), tenantID)
	if err != nil {
		return agent.Provider{}, "", fmt.Errorf("请在请求中提供 provider（baseUrl/apiKey/model），或先在设置中配置模型")
	}
	if strings.TrimSpace(p.BaseURL) == "" || strings.TrimSpace(p.APIKey) == "" {
		return agent.Provider{}, "", fmt.Errorf("请在请求中提供 provider（baseUrl/apiKey/model），或先在设置中配置模型")
	}
	return p, "settings", nil
}

// buildSelfCheckInstructions 构造自检任务的工作区约定。
//
// 注意：明确列出可用工具及其用途。
// 否则 Agent 会去找「有没有 count_words」而浪费大量轮次。
func buildSelfCheckInstructions(decls []any) string {
	var sb strings.Builder
	sb.WriteString("你是标书工作台的自检任务。\n\n")
	sb.WriteString("## 可用工具\n\n")
	sb.WriteString("除了 read/write/bash/ls/grep/find 等原生工具外，你还有以下**业务工具**，")
	sb.WriteString("它们已注册在当前会话中，直接调用即可：\n\n")

	if len(decls) == 0 {
		sb.WriteString("（本会话未注册业务工具）\n")
	} else {
		for _, d := range decls {
			b, err := json.Marshal(d)
			if err != nil {
				continue
			}
			var m struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			}
			if json.Unmarshal(b, &m) == nil && m.Name != "" {
				sb.WriteString(fmt.Sprintf("- `%s`：%s\n", m.Name, m.Description))
			}
		}
	}

	sb.WriteString("\n## 工作要求\n\n")
	sb.WriteString("1. 需要这些能力时**直接调用工具**，不要先用 bash 去搜索工具是否存在\n")
	sb.WriteString("2. 不要读取软件自身的源码或安装目录，只操作当前工作区\n")
	sb.WriteString("3. 完成后不要输出总结，直接结束\n")
	return sb.String()
}

// customToolNames 从工具声明里提取工具名。
func customToolNames(decls []any) []string {
	out := make([]string, 0, len(decls))
	for _, d := range decls {
		if m, ok := d.(map[string]any); ok {
			if n, ok := m["name"].(string); ok && n != "" {
				out = append(out, n)
			}
			continue
		}
		// agenttool.Declaration 走反射拿不到，用 JSON 转一次
		b, err := json.Marshal(d)
		if err != nil {
			continue
		}
		var m struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(b, &m) == nil && m.Name != "" {
			out = append(out, m.Name)
		}
	}
	return out
}

// CancelRequest 是取消请求。
type CancelRequest struct {
	TaskID string `json:"taskId"`
}

// Cancel 取消运行中的任务。
func (h *Agent) Cancel(c echo.Context) error {
	var req CancelRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if req.TaskID == "" {
		return httpx.BadRequest("缺少 taskId")
	}

	ok := h.svc.CancelTask(req.TaskID)
	return httpx.OK(c, map[string]any{"canceled": ok})
}
