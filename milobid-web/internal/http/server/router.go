// Package server 装配 HTTP 路由。
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	echomw "github.com/labstack/echo/v4/middleware"

	"milobid-web/internal/auth"
	"milobid-web/internal/config"
	"milobid-web/internal/events"
	"milobid-web/internal/http/handler"
	"milobid-web/internal/http/httpx"
	"milobid-web/internal/http/middleware"
	"milobid-web/internal/service"
	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/agent/bidanalysis"
	"milobid-web/internal/service/agent/consistency"
	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/agent/globalfacts"
	"milobid-web/internal/service/agent/outline"
	"milobid-web/internal/service/agenttool"
	agenttoolbuiltin "milobid-web/internal/service/agenttool/tools"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/blind"
	"milobid-web/internal/service/charts"
	"milobid-web/internal/service/commercial"
	"milobid-web/internal/service/document"
	"milobid-web/internal/service/duplicate"
	"milobid-web/internal/service/evaluation"
	"milobid-web/internal/service/export"
	"milobid-web/internal/service/image"
	"milobid-web/internal/service/knowledge"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/rejection"
	"milobid-web/internal/service/render"
	"milobid-web/internal/service/secret"
	"milobid-web/internal/service/settings"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/service/taskrun"
	"milobid-web/internal/service/upload"
	"milobid-web/internal/service/variant"
	"milobid-web/internal/service/workspace"
	"milobid-web/internal/store"
	"strconv"
)

// Deps 是装配依赖。
type Deps struct {
	Context    context.Context
	Config     *config.Config
	Logger     *slog.Logger
	Pool       *pgxpool.Pool
	Bus        *events.Bus
	Version    string
	Workspaces *workspace.Manager
}

// New 创建 Echo 实例，并返回 HTTP 停止后执行的清理函数。
func New(d Deps) (*echo.Echo, func()) {
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true

	// 统一错误处理：所有 error 汇聚成 { ok, error } 信封
	e.HTTPErrorHandler = httpx.ErrorHandler

	// 中间件顺序有意义：RequestID → Recover → Logger → CORS
	e.Use(middleware.RequestID())
	e.Use(middleware.Recover(d.Logger))
	e.Use(middleware.Logger(d.Logger))
	e.Use(echomw.CORSWithConfig(echomw.CORSConfig{
		AllowOrigins:     d.Config.HTTP.AllowedOrigins,
		AllowMethods:     []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions},
		AllowHeaders:     []string{"Content-Type", "Authorization", "X-Project-Id", "X-Document-Id", "X-Request-Id"},
		ExposeHeaders:    []string{"X-Request-Id", "Content-Disposition", "X-Preview-Truncated", "X-Preview-Limit", "X-Preview-Total-Pages"},
		AllowCredentials: true,
		MaxAge:           3600,
	}))
	// 请求体大小限制
	e.Use(echomw.BodyLimit(byteSizeString(d.Config.HTTP.MaxUploadBytes)))

	// --- 装配服务 ---
	authMgr := auth.NewManager(d.Config.Auth)
	authSvc := service.NewAuthService(d.Pool, authMgr)
	// 注意：tpSvc 依赖 artifactSvc，装配顺序不能乱
	// （artifactSvc 在上面已创建）
	usageRec := service.NewUsageRecorder(d.Logger)

	// 存储后端：按配置选择 LocalFS 或 S3
	storageBackend, err := buildStorageBackend(context.Background(), d.Config.Store, d.Logger)
	if err != nil {
		// 存储不可用是致命错误，服务不该启动
		d.Logger.Error("初始化存储后端失败", slog.String("error", err.Error()))
		panic(err)
	}

	// 资产服务（个人资产库）
	artifactSvc := artifact.NewService(d.Pool, storageBackend, d.Logger)

	// 技术方案服务（依赖资产服务）
	tpSvc := service.NewTechnicalPlanService(d.Pool, artifactSvc, d.Logger)

	// 临时工作区管理
	wsMgr := d.Workspaces
	if wsMgr == nil {
		wsMgr, err = workspace.NewManager(d.Config.Agent.WorkspaceRoot, d.Logger)
		if err != nil {
			d.Logger.Error("初始化工作区管理器失败", slog.String("error", err.Error()))
			panic(err)
		}
	}

	// 密钥加密器：生产必须配 SECRETS_KEY，开发可降级明文
	var cipher settings.Cipher
	if c, err := secret.NewCipher(d.Config.Auth.SecretsKey); err == nil {
		cipher = c
	} else {
		d.Logger.Warn("未配置 SECRETS_KEY，API Key 将以 base64 形式存储（仅适合开发）",
			slog.String("error", err.Error()))
		cipher = secret.PlainCipher{}
	}

	settingsSvc := settings.NewService(d.Pool, cipher, d.Config.AI.DefaultBaseURL, d.Logger)
	settingsSvc.DisableLegacyOfficialIntegration()
	tpSvc.SetTenderParser(settingsSvc.ParseDocument)

	// 上传服务：处理前端文件上传（getPathForFile 伪路径）
	uploadSvc, err := upload.NewService(filepath.Join(d.Config.Store.Root, "_uploads"), d.Logger)
	if err != nil {
		d.Logger.Error("初始化上传服务失败", slog.String("error", err.Error()))
		panic(err)
	}

	// C# OpenXmlHelper（可选：未配置路径时不启用导出）
	// oc 提到外层：暗标检查也要用它
	var exportSvc *export.Service
	var openxmlClient *openxml.Client
	if d.Config.OpenXML.Binary != "" {
		oc, err := openxml.NewClient(d.Context, openxml.Config{
			Binary:     d.Config.OpenXML.Binary,
			PoolSize:   d.Config.OpenXML.PoolSize,
			JobTimeout: d.Config.OpenXML.JobTimeout,
		}, d.Logger)
		if err != nil {
			// 助手起不来不阻塞服务启动，只让导出不可用
			d.Logger.Error("OpenXmlHelper 初始化失败，导出功能不可用", slog.String("error", err.Error()))
		} else {
			openxmlClient = oc
			templatesDir := filepath.Join(d.Config.Store.Root, "templates")
			_ = os.MkdirAll(templatesDir, 0o755)
			exportSvc = export.NewService(oc, artifactSvc, templatesDir, d.Logger)
		}
	} else {
		d.Logger.Warn("未配置 OPENXML_BINARY，Word 导出功能不可用")
	}

	// 渲染服务（Mermaid / HTML 转图）
	var renderClient *render.Client
	if d.Config.Render.BaseURL != "" {
		renderClient = render.NewClient(d.Config.Render.BaseURL, d.Config.Agent.InternalToken)
		d.Logger.Info("渲染服务已配置", slog.String("url", d.Config.Render.BaseURL))
	}
	if exportSvc != nil {
		exportSvc.SetWordChromeRenderer(renderClient)
	}

	// Agent 业务工具注册表
	toolReg := agenttool.NewRegistry(
		"/api/agent-tools",
		d.Config.Agent.CallbackBaseURL,
		d.Logger,
	)
	if err := agenttoolbuiltin.RegisterAll(toolReg); err != nil {
		d.Logger.Error("注册内置工具失败", slog.String("error", err.Error()))
		panic(err)
	}
	imageSvc := image.NewService(renderClient, settingsSvc.ImageModelForGeneration, artifactSvc, d.Logger, settingsSvc.RenderLimits)
	if err := agenttoolbuiltin.RegisterImageTools(toolReg, imageSvc); err != nil {
		d.Logger.Warn("注册图片工具失败", slog.String("error", err.Error()))
	}

	d.Logger.Info("Agent 业务工具已注册", slog.Int("count", len(toolReg.Names())), slog.Any("tools", toolReg.Names()))

	// Agent sidecar 客户端
	agentClient := agent.NewClient(d.Config.Agent.BaseURL, d.Config.Agent.InternalToken)
	agentSvc := agent.NewService(agentClient, wsMgr, d.Logger)
	agentSvc.SetTextUsageRecorder(usageRec.RecordText)
	agentSvc.SetAutoAnswerPreference(settingsSvc.AgentAutoAnswer)
	agentSvc.SetModelPresetProviderResolver(func(ctx context.Context, tenantID, projectID, presetID string) (agent.Provider, agent.ModelConfig, error) {
		if strings.TrimSpace(presetID) != "" {
			return settingsSvc.ProviderForPreset(ctx, tenantID, presetID)
		}
		if strings.TrimSpace(projectID) != "" {
			return settingsSvc.ProviderForProject(ctx, tenantID, projectID)
		}
		return settingsSvc.Provider(ctx, tenantID)
	})
	agentSvc.SetStageCallbackURL(strings.TrimRight(d.Config.Agent.CallbackBaseURL, "/") + handler.AgentStageValidationPath)
	handler.RegisterAgentStageValidation(e, agentSvc, d.Config.Agent.InternalToken)

	// 任务运行记录：让重启后能看出「哪些任务被中断了」
	taskRunSvc := taskrun.NewService(d.Pool, d.Logger)
	agentSvc.SetTaskRunRecorder(&taskRunRecorderAdapter{svc: taskRunSvc})
	// 事件总线：把 sidecar 的提问推给前端
	agentSvc.SetEventPublisher(&eventPublisherAdapter{bus: d.Bus})

	// 启动时清理僵死任务（心跳超过 5 分钟）
	if n, err := taskRunSvc.RecoverOnStartup(context.Background(), 300); err != nil {
		d.Logger.Warn("清理僵死任务失败", slog.String("error", err.Error()))
	} else if n > 0 {
		d.Logger.Info("已清理僵死任务", slog.Int64("count", n))
	}
	if err := tpSvc.RecoverBidAnalyses(context.Background(), agentClient, wsMgr, artifactSvc, d.Logger); err != nil {
		d.Logger.Warn("检查未回写的招标解析任务失败", "error", err)
	}
	// taskH / contentH 在下方装配；完成回调通过闭包变量调用 MarkDone，
	// 不依赖 /tasks/events SSE 是否有订阅者。
	var taskH *handler.Task
	var contentH *handler.Content

	bidRunner := bidanalysis.NewRunner(agentSvc, artifactSvc, d.Logger)
	// 分析产物入库后回写到 technical_plan_meta，
	// 否则前端 loadState 拿不到分析结果。
	bidRunner.SetOnAnalysisDone(func(ctx context.Context, tenantID, projectID, taskID string, succeeded bool) {
		n, err := tpSvc.SyncBidAnalysisFromArtifacts(ctx, tenantID, projectID, taskID, artifactSvc, d.Logger)
		if err != nil {
			d.Logger.Warn("分析结果回写失败", slog.String("task_id", taskID), slog.String("error", err.Error()))
		}
		status := "success"
		if !succeeded || n == 0 {
			status = "error"
			msg := "招标文件解析失败：模型未返回有效结果（请检查文本模型 Base URL / API Key / 额度）"
			if markErr := tpSvc.MarkBidAnalysisFailed(ctx, tenantID, projectID, taskID, msg); markErr != nil {
				d.Logger.Warn("写入招标分析失败状态失败", slog.String("error", markErr.Error()))
			}
		}
		if taskH != nil {
			taskH.MarkDone(taskID, status)
		}
		// 推送最终任务事件，让仍连着 SSE 的页面立刻刷新；
		// 未连上的页面靠 load-state 里的 bidAnalysisTask / bidAnalysisTasks。
		if runtime, loadErr := tpSvc.LoadBidAnalysisRuntime(ctx, tenantID, projectID); loadErr == nil {
			taskPayload, _ := runtime["bidAnalysisTask"].(map[string]any)
			if taskPayload == nil {
				taskPayload = map[string]any{"task_id": taskID, "type": "bid-analysis", "status": status}
			} else {
				taskPayload["status"] = status
				taskPayload["task_id"] = taskID
				taskPayload["type"] = "bid-analysis"
			}
			d.Bus.Publish("task", events.Scope{TenantID: tenantID, ProjectID: projectID}, map[string]any{
				"projectId": projectID,
				"task":      taskPayload,
				"technicalPlanPatch": map[string]any{
					"bidAnalysisTask":     taskPayload,
					"bidAnalysisTasks":    runtime["bidAnalysisTasks"],
					"bidAnalysisProgress": runtime["bidAnalysisProgress"],
					"projectOverview":     runtime["projectOverview"],
					"techRequirements":    runtime["techRequirements"],
				},
			})
		}
	})
	outlineRunner := outline.NewRunner(agentSvc, artifactSvc, d.Logger)
	// 目录产物入库后写进节点表，否则前端目录页拿不到数据。
	outlineRunner.SetOnOutlineDone(func(ctx context.Context, tenantID, projectID, taskID, finalHash string, failure error) error {
		if failure == nil {
			var n int
			n, failure = tpSvc.SyncOutlineFromArtifacts(ctx, tenantID, projectID, taskID, artifactSvc, d.Logger)
			if failure == nil && n == 0 {
				failure = errors.New("未得到有效目录")
			}
		}
		status := "success"
		deferred := false
		if failure != nil {
			status = "error"
			failureCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if finalHash != "" && !errors.Is(failure, service.ErrOutlineSelectionChanged) {
				var deferErr error
				deferred, deferErr = tpSvc.DeferGeneratedOutline(failureCtx, tenantID, projectID, taskID, finalHash)
				if deferErr != nil {
					// A temporary database outage must not release a verified final workspace.
					deferred = true
					d.Logger.Warn("保存目录恢复状态失败", slog.String("error", deferErr.Error()))
				}
			}
			if deferred {
				failure = fmt.Errorf("%w: %w", agent.ErrCommitDeferred, failure)
			} else if markErr := tpSvc.MarkOutlineFailed(failureCtx, tenantID, projectID, taskID, failure.Error()); markErr != nil {
				d.Logger.Warn("写入目录失败状态失败", slog.String("error", markErr.Error()))
			}
			ctx = failureCtx
		}
		if taskH != nil {
			taskH.MarkDone(taskID, status)
		}
		// 目录和字数快照一并推送，生成完成后即可进入下一步。
		state, loadErr := tpSvc.LoadState(ctx, tenantID, projectID)
		if loadErr != nil {
			d.Logger.Warn("目录完成后读状态失败", slog.String("error", loadErr.Error()))
			return failure
		}
		taskPayload := state.OutlineGenerationTask
		if taskPayload == nil {
			taskPayload = map[string]any{"task_id": taskID, "type": "outline-generation", "status": status, "progress": 100}
		}
		d.Bus.Publish("task", events.Scope{TenantID: tenantID, ProjectID: projectID}, map[string]any{
			"projectId": projectID,
			"task":      taskPayload,
			"technicalPlanPatch": map[string]any{
				"outlineGenerationTask":      taskPayload,
				"outlineData":                state.OutlineData,
				"outlineWordControlSnapshot": state.OutlineWordControlSnapshot,
				"documentFoundation":         state.DocumentFoundation,
			},
		})
		return failure
	})
	contentRunner := content.NewRunner(agentSvc, artifactSvc, d.Logger)
	// 正文产物入库后写进节点表，否则前端看不到生成内容。
	contentRunner.SetOnContentDone(func(ctx context.Context, tenantID, projectID, taskID string, agentFailure, saveFailure error, restoration *content.OriginalRestorationStats) (func(), error) {
		if saveFailure == nil {
			syncContent := tpSvc.SyncPartialContentFromArtifacts
			if agentFailure == nil {
				syncContent = tpSvc.SyncContentFromArtifacts
			}
			n, err := syncContent(ctx, tenantID, projectID, taskID, artifactSvc, d.Logger)
			if err != nil {
				saveFailure = fmt.Errorf("正文回写失败：%w", err)
			} else if agentFailure == nil && n == 0 {
				saveFailure = errors.New("未得到有效章节")
			}
		}
		if restoration != nil {
			if err := tpSvc.PersistOriginalRestorationStats(ctx, tenantID, projectID, taskID, restoration); err != nil {
				d.Logger.Warn("写入原方案还原统计失败", "task_id", taskID, "error", err)
			}
		}

		publish := func() {
			publishCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			status := "success"
			if reason := errors.Join(agentFailure, saveFailure); reason != nil {
				status = "error"
				msg := "正文生成失败：" + reason.Error()
				persistFailure := tpSvc.PersistContentGenerationFailed
				if agentFailure == nil {
					msg = "正文已生成，保存失败，请重试保存：" + saveFailure.Error()
					persistFailure = tpSvc.PersistContentSaveFailed
				}
				if err := persistFailure(publishCtx, tenantID, projectID, taskID, msg); err != nil {
					d.Logger.Warn("写入正文失败状态失败", "task_id", taskID, "error", err)
				}
				if agentFailure != nil && contentH != nil {
					contentH.StopContentRule(publishCtx, tenantID, projectID, taskID)
				}
			}
			state, loadErr := tpSvc.LoadState(publishCtx, tenantID, projectID)
			if loadErr == nil && status == "success" && state.ContentGenerationTask["task_id"] == taskID {
				if current, ok := state.ContentGenerationTask["status"].(string); ok {
					status = current
				}
			}
			if status != "running" {
				if contentH != nil {
					contentH.MarkDone(taskID, status)
				}
				if taskH != nil {
					taskH.MarkDone(taskID, status)
				}
			}
			if loadErr != nil {
				return
			}
			taskPayload := state.ContentGenerationTask
			if taskPayload == nil {
				taskPayload = map[string]any{"task_id": taskID, "type": "content-generation", "status": status, "progress": 100}
			}
			d.Bus.Publish("task", events.Scope{TenantID: tenantID, ProjectID: projectID}, map[string]any{
				"projectId": projectID,
				"task":      taskPayload,
				"technicalPlanPatch": map[string]any{
					"contentGenerationTask":     taskPayload,
					"contentGenerationSections": state.ContentGenerationSections,
					"contentGenerationRuntime":  state.ContentGenerationRuntime,
					"outlineData":               state.OutlineData,
				},
			})
		}
		return publish, saveFailure
	})
	globalFactsRunner := globalfacts.NewRunner(agentSvc, artifactSvc, d.Logger)
	globalFactsRunner.SetOnDone(func(ctx context.Context, tenantID, projectID, taskID string, succeeded bool) {
		n, err := tpSvc.SyncGlobalFactsFromArtifacts(ctx, tenantID, projectID, taskID, artifactSvc, d.Logger)
		if err != nil {
			d.Logger.Warn("全局事实回写失败", slog.String("task_id", taskID), slog.String("error", err.Error()))
		}
		status := "success"
		if !succeeded || err != nil || n == 0 {
			status = "error"
			msg := "全局事实生成失败：未得到有效结果"
			if err != nil {
				msg = "全局事实生成失败：" + err.Error()
			}
			if markErr := tpSvc.MarkGlobalFactsFailed(ctx, tenantID, projectID, taskID, msg); markErr != nil {
				d.Logger.Warn("写入全局事实失败状态失败", slog.String("error", markErr.Error()))
			}
		}
		if taskH != nil {
			taskH.MarkDone(taskID, status)
		}
		state, loadErr := tpSvc.LoadState(ctx, tenantID, projectID)
		if loadErr != nil {
			d.Logger.Warn("全局事实完成后读状态失败", slog.String("error", loadErr.Error()))
			return
		}
		taskPayload := state.GlobalFactsTask
		if taskPayload == nil {
			taskPayload = map[string]any{
				"task_id": taskID, "type": globalfacts.TaskType, "status": status, "progress": 100,
			}
		}
		d.Bus.Publish("task", events.Scope{TenantID: tenantID, ProjectID: projectID}, map[string]any{
			"task": taskPayload,
			"technicalPlanPatch": map[string]any{
				"globalFactsTask": taskPayload,
				"globalFacts":     state.GlobalFacts,
			},
		})
	})
	consistencyRunner := consistency.NewRunner(agentSvc, d.Logger)

	// --- 装配 handler ---
	authH := handler.NewAuth(authSvc)

	// 演示旁路：解析默认管理员身份。失败则启动失败，避免半开半关。
	var demoIdentity *auth.DemoIdentity
	if d.Config.Auth.DemoAuthBypass {
		id, err := auth.ResolveDemoIdentity(context.Background(), d.Pool)
		if err != nil {
			d.Logger.Error("DEMO_AUTH_BYPASS 已开启但无法解析默认用户", slog.String("error", err.Error()))
			panic(err)
		}
		demoIdentity = id
		d.Logger.Warn("DEMO_AUTH_BYPASS 已开启：未登录请求将使用默认管理员身份",
			slog.String("email", id.Email),
			slog.String("tenant_id", id.TenantID),
			slog.String("user_id", id.UserID),
		)
	}
	tpH := handler.NewTechnicalPlan(tpSvc, uploadSvc)
	tpH.SetQueries(store.New(d.Pool))
	tpH.SetBusinessWord(openxmlClient)
	uploadH := handler.NewUpload(uploadSvc, d.Config.HTTP.MaxUploadBytes)
	healthH := handler.NewHealth(d.Pool, d.Bus, storageBackend, d.Version)
	rootH := handler.NewRoot(d.Version, d.Config.HTTP.SourceArchive)
	publicH := handler.NewPublic(d.Pool, demoIdentity != nil)
	agentH := handler.NewAgent(agentSvc, usageRec, settingsSvc, store.New(d.Pool), taskRunSvc, artifactSvc)
	eventH := handler.NewEvent(d.Bus, agentH)
	bidH := handler.NewBidAnalysis(bidRunner, usageRec, tpSvc)
	assetH := handler.NewAsset(artifactSvc)
	assetH.SetQueries(store.New(d.Pool))

	// 知识库
	knowledgeSvc := knowledge.New(d.Pool, artifactSvc,
		filepath.Join(d.Config.Store.Root, "_knowledge"), d.Logger)
	knowledgeSvc.SetDocumentParser(settingsSvc.ParseDocument)
	knowledgeExtract := knowledge.NewExtractor(store.New(d.Pool), agentSvc, d.Logger)
	knowledgeH := handler.NewKnowledge(d.Pool, knowledgeSvc, knowledgeExtract, settingsSvc, uploadSvc)

	// 标书查重
	duplicateSvc := duplicate.New(store.New(d.Pool), artifactSvc,
		filepath.Join(d.Config.Store.Root, "_duplicate"), d.Logger)
	duplicateH := handler.NewDuplicate(d.Pool, duplicateSvc, uploadSvc, artifactSvc)

	// 废标项检查
	rejectionSvc := rejection.New(d.Pool, agentSvc, d.Logger)
	rejectionH := handler.NewRejection(d.Pool, rejectionSvc, uploadSvc, settingsSvc, tpSvc)

	// 暗标检查
	blindWorkDir := filepath.Join(d.Config.Store.Root, "_blind")
	_ = os.MkdirAll(blindWorkDir, 0o755)
	blindSvc := blind.New(store.New(d.Pool), openxmlClient, blindWorkDir, d.Logger)
	blindH := handler.NewBlind(store.New(d.Pool), blindSvc, uploadSvc, blindWorkDir)
	blindH.SetTenderExtraction(agentSvc, settingsSvc, tpSvc)

	// 导出模板
	templateH := handler.NewTemplate(store.New(d.Pool), exportSvc)

	// 可行性研究报告
	feasibilityH := handler.NewFeasibility(d.Pool, uploadSvc, agentSvc, settingsSvc, d.Bus)

	// 资信库
	credentialH := handler.NewCredential(d.Pool, uploadSvc, artifactSvc, settingsSvc)

	// AI 连通性测试（设置页「测试」按钮）
	aiH := handler.NewAI(settingsSvc, uploadSvc)
	layoutH := handler.NewDeveloperLayout(aiH, imageSvc, exportSvc, store.New(d.Pool), filepath.Join(d.Config.Store.Root, "_developer_layout"))
	aiH.SetTextUsageRecorder(usageRec.RecordText)
	outlineH := handler.NewOutline(outlineRunner, tpSvc)
	taskH = handler.NewTask(tpSvc, outlineRunner, bidRunner, contentRunner, globalFactsRunner, settingsSvc, artifactSvc, d.Bus)
	taskH.SetTextAgent(agentSvc)
	taskH.SetRulePageWord(openxmlClient)
	taskH.SetDocumentAdjustmentImages(imageSvc)
	tpH.SetTasks(taskH)
	tpH.SetChecks(blindH, rejectionH, duplicateH)
	contentH = handler.NewContent(contentRunner, tpSvc, settingsSvc, artifactSvc, d.Bus)
	contentH.SetBusinessWord(openxmlClient)
	contentH.SetRulePageTasks(taskH)
	if d.Context != nil {
		go contentH.RunBusinessAutoConfirmations(d.Context)
	}

	consistencyH := handler.NewConsistency(consistencyRunner, tpSvc, settingsSvc)
	projectH := handler.NewProject(d.Pool)
	compatH := handler.NewCompat()
	taskRunH := handler.NewTaskRun(taskRunSvc)
	taskRunH.SetPlanService(tpSvc)

	// 始终注册导出路由：无 OpenXmlHelper 时仍返回 EXPORT_FAILED，避免前端落到 HTTP 404 Not Found。
	exportH := handler.NewExport(exportSvc, tpSvc, store.New(d.Pool))
	exportH.SetEventBus(d.Bus)
	exportH.SetTasks(taskH)
	contentH.SetLayoutServices(exportH, renderClient, agentSvc)
	contentH.EnableContentPlanning()
	configH := handler.NewConfig(settingsSvc, d.Bus)

	documentSvc := document.NewService(d.Pool, tpSvc, d.Logger)
	documentH := handler.NewDocument(documentSvc)
	variantSvc := variant.NewService(d.Pool, tpSvc, settingsSvc, agentSvc, taskRunSvc, d.Bus, d.Logger)
	variantH := handler.NewVariant(variantSvc)
	evaluationSvc := evaluation.NewService(d.Pool, tpSvc, settingsSvc, agentSvc, taskRunSvc, d.Bus, d.Logger)
	if n, err := evaluationSvc.RecoverStale(context.Background()); err != nil && d.Logger != nil {
		d.Logger.Warn("恢复历史遗留模拟评标任务失败", "err", err)
	} else if n > 0 && d.Logger != nil {
		d.Logger.Info("已将中断的模拟评标任务重置为异常状态", "count", n)
	}
	evaluationH := handler.NewEvaluation(evaluationSvc, taskH)
	chartsSvc := charts.NewService(d.Pool, tpSvc, settingsSvc, agentSvc, artifactSvc, renderClient, d.Logger)
	exportH.SetCharts(chartsSvc)
	chartsH := handler.NewCharts(chartsSvc)

	commercialSvc := commercial.NewService(
		d.Pool,
		cipher,
		settingsSvc,
		artifactSvc,
		d.Config.HTTP.PublicBaseURL,
		d.Config.Auth.JWTSecret,
		d.Logger,
	)
	exportH.SetCommercial(commercialSvc)
	assetH.SetCommercial(commercialSvc)
	assetH.BindChecks(blindH, rejectionH)
	commercialH := handler.NewCommercial(commercialSvc)
	commercialH.SetPlanService(tpSvc)

	// 工具回调：按 sessionId 反查上下文
	toolH := handler.NewAgentTool(toolReg, d.Config.Agent.InternalToken,
		func(c echo.Context, sessionID, taskID string) (agenttool.Invocation, error) {
			var sc *agent.SessionContext
			var ok bool
			if sessionID != "" {
				sc, ok = agentSvc.LookupSession(sessionID)
			}
			if !ok && taskID != "" {
				sc, ok = agentSvc.LookupTask(taskID)
			}
			if !ok {
				return agenttool.Invocation{}, fmt.Errorf("会话不存在或已结束")
			}
			return agenttool.Invocation{
				TenantID:              sc.TenantID,
				ProjectID:             sc.ProjectID,
				UserID:                sc.UserID,
				TaskID:                sc.TaskID,
				SessionID:             sc.SessionID,
				WorkspaceDir:          sc.WorkspaceDir,
				DocumentHTMLFigures:   sc.DocumentHTMLFigures,
				CheckHTMLFigureLayout: sc.CheckHTMLFigureLayout,
			}, nil
		}, &questionAnswerer{client: agentClient}, &questionLister{client: agentClient}, &eventPublisherAdapter{bus: d.Bus}, agentSvc.ActiveSessions)

	// --- 公开路由 ---
	healthH.Register(e)
	authH.Register(e.Group("/api/auth"))
	publicH.Register(e.Group("/api"))

	// --- 需要登录的路由 ---
	api := e.Group("/api")
	api.Use(middleware.Auth(authMgr, demoIdentity))
	api.Use(middleware.ProjectScope())
	api.Use(middleware.WorkspaceScope(d.Pool))

	// 当前用户
	api.GET("/auth/me", authH.Me)
	api.POST("/auth/logout", authH.Logout)

	// ROOT 层
	rootH.Register(api)

	// SSE
	eventH.Register(api)

	// 技术方案
	tpH.Register(api)

	// Agent
	agentH.SetTools(declsToAny(toolReg.Declarations()))
	agentH.Register(api)

	// 招标文件分析（第一个标书垂类 Agent 功能）
	bidH.SetTools(declsToAny(toolReg.Declarations()))
	bidH.Register(api)

	// 目录生成（第二个标书垂类 Agent 功能）
	outlineH.SetTools(declsToAny(toolReg.Declarations()))
	outlineH.SetTaskRunLister(taskRunSvc)
	outlineH.Register(api)

	// 前端 tasks.* 命名空间的桥接
	taskH.SetTools(declsToAny(toolReg.Declarations()))
	taskH.Register(api)

	// 配置（对应桌面版 user_config.json）
	configH.Register(api)

	// 文件上传（不需要项目作用域，但要登录）
	uploadH.Register(api)
	handler.NewStorageUsage(d.Pool, uploadSvc, layoutH, wsMgr, taskRunSvc).Register(api)

	// 正文生成（第三个标书垂类 Agent 功能）
	contentH.SetTools(declsToAny(toolReg.Declarations()))
	contentH.SetTaskRunLister(taskRunSvc)
	contentH.SetActiveTracker(taskH)

	// 知识库素材供技术目录及正文按项目选择引用。
	matcher := knowledge.NewMatcher(store.New(d.Pool), artifactSvc)
	contentH.SetKnowledge(matcher, d.Config.Knowledge.Enabled)
	if d.Config.Knowledge.Enabled {
		taskH.SetOutlineKnowledge(matcher)
	}
	contentH.Register(api)

	// 启动时调和僵尸正文任务：meta 仍 running 但内存/sidecar 已无。
	if err := tpSvc.RecoverBusinessAutoFill(context.Background()); err != nil {
		d.Logger.Warn("恢复商务模版填写状态失败", "error", err)
	}
	if err := tpSvc.RecoverRulePageRuns(context.Background()); err != nil {
		d.Logger.Warn("读取规则和页码编制恢复状态失败", "error", err)
	}
	go reconcileStaleContentTasks(context.Background(), tpSvc, taskRunSvc, taskH, artifactSvc, d.Logger)

	// 一致性检查
	consistencyH.Register(api)

	// 任务运行记录
	taskRunH.Register(api)

	// 项目管理（Web 版多项目必需）
	projectH.Register(api)

	// 桌面版专属接口的兼容实现（不能让前端拿 404）
	compatH.Register(api)

	// Word 导出（始终注册；无助手时 handler 返回 EXPORT_FAILED）
	exportH.Register(api)

	// 资产（个人资产库）
	assetH.Register(api)
	knowledgeH.Register(api)
	duplicateH.Register(api)
	rejectionH.Register(api)
	blindH.Register(api)
	templateH.Register(api)
	feasibilityH.Register(api)
	credentialH.Register(api)
	aiH.Register(api)
	layoutH.Register(api)
	documentH.Register(api)
	variantH.Register(api)
	evaluationH.Register(api)
	chartsH.Register(api)
	commercialH.Register(api)
	commercialH.RegisterPublic(e.Group("/api"))

	// 工具回调：独立分组，用内部令牌认证
	if err := blindH.RegisterVisionTool(toolReg); err != nil {
		d.Logger.Error("注册暗标图片复核工具失败", slog.String("error", err.Error()))
		panic(err)
	}
	toolH.Register(e.Group("/api"))
	toolH.SetQuestionTimers(agentSvc)
	toolH.RegisterClient(api)
	if d.Context != nil {
		if err := feasibilityH.RecoverContentOnStartup(d.Context); err != nil {
			d.Logger.Error("恢复中断的可研正文任务失败", "error", err)
		}
		if err := tpSvc.InterruptDocumentAdjustments(d.Context); err != nil {
			d.Logger.Error("恢复中断的投标文件调整任务失败", "error", err)
		}
		taskH.StartOutlineRecovery(d.Context)
	}

	return e, func() {
		if openxmlClient != nil {
			_ = openxmlClient.Close()
		}
	}
}

// eventPublisherAdapter 把 events.Bus 适配成 agent.EventPublisher。
type eventPublisherAdapter struct {
	bus *events.Bus
}

func (a *eventPublisherAdapter) PushQuestion(scope handler.EventScopeIn, payload map[string]any) {
	if a.bus == nil {
		return
	}
	a.bus.Publish("agent.question", events.Scope{
		TenantID:  scope.TenantID,
		UserID:    scope.UserID,
		ProjectID: scope.ProjectID,
	}, payload)
}

func (a *eventPublisherAdapter) Publish(topic string, scope agent.EventScope, payload any) {
	if a.bus == nil {
		return
	}
	a.bus.Publish(topic, events.Scope{
		TenantID:  scope.TenantID,
		UserID:    scope.UserID,
		ProjectID: scope.ProjectID,
	}, payload)
}

// questionAnswerer 把 agent.Client 适配成 handler.QuestionAnswerer。
type questionAnswerer struct {
	client *agent.Client
}

func (q *questionAnswerer) AnswerQuestion(ctx context.Context, sessionID, questionID, answer string) error {
	return q.client.AnswerQuestion(ctx, sessionID, questionID, answer)
}

// questionLister 把 agent.Client 适配成 handler.QuestionLister。
type questionLister struct {
	client *agent.Client
}

func (q *questionLister) ListQuestions(ctx context.Context, sessionID string) ([]map[string]any, error) {
	return q.client.ListQuestions(ctx, sessionID)
}

// taskRunRecorderAdapter 把 taskrun.Service 适配成 agent.TaskRunRecorder。
//
// 为什么需要：agent 包定义了接口但用 agent.TaskRunCreate，
// taskrun 用自己的 CreateParams，类型不同。
type taskRunRecorderAdapter struct {
	svc *taskrun.Service
}

func (a *taskRunRecorderAdapter) Create(ctx context.Context, p agent.TaskRunCreate) error {
	return a.svc.Create(ctx, taskrun.CreateParams{
		TenantID:     p.TenantID,
		ProjectID:    p.ProjectID,
		TaskID:       p.TaskID,
		Kind:         p.Kind,
		SessionID:    p.SessionID,
		WorkspaceDir: p.WorkspaceDir,
		OwnerID:      p.OwnerID,
	})
}

func (a *taskRunRecorderAdapter) Finish(ctx context.Context, taskID string, success bool, errMsg string) {
	a.svc.Finish(ctx, taskID, success, errMsg)
}

func (a *taskRunRecorderAdapter) UpdateProgress(ctx context.Context, taskID string, progress map[string]any) {
	a.svc.UpdateProgress(ctx, taskID, progress)
}

// declsToAny 把工具声明转成 []any（sidecar 请求体要求）。
func declsToAny(decls []agenttool.Declaration) []any {
	out := make([]any, 0, len(decls))
	for _, d := range decls {
		out = append(out, d)
	}
	return out
}

// buildStorageBackend 按配置创建存储后端。
//
// LocalFS 适合开发与单机部署，S3 适合生产多实例。
// 切换只改环境变量，业务代码不变。
func buildStorageBackend(ctx context.Context, cfg config.StoreConfig, log *slog.Logger) (storage.Backend, error) {
	switch cfg.Backend {
	case "", "local":
		log.Info("使用本地文件存储", slog.String("root", cfg.Root))
		return storage.NewLocalFS(cfg.Root)

	case "s3":
		log.Info("使用 S3 对象存储",
			slog.String("endpoint", cfg.S3Endpoint),
			slog.String("bucket", cfg.S3Bucket),
		)
		return storage.NewS3(ctx, storage.S3Config{
			Endpoint:  cfg.S3Endpoint,
			AccessKey: cfg.S3AccessKey,
			SecretKey: cfg.S3SecretKey,
			Bucket:    cfg.S3Bucket,
			Region:    cfg.S3Region,
			UseSSL:    cfg.S3UseSSL,
			PathStyle: cfg.S3PathStyle,
		})

	default:
		return nil, fmt.Errorf("未知的存储后端: %q（可选 local / s3）", cfg.Backend)
	}
}

// reconcileStaleContentTasks 处理进程重启后的僵尸正文 running 态。
//
// 规则：
//   - task_runs 已 success → 尝试恢复已完成的产物
//   - 否则标 interrupted，允许用户重新点「生成正文」
func reconcileStaleContentTasks(
	ctx context.Context,
	tpSvc *service.TechnicalPlanService,
	taskRuns *taskrun.Service,
	taskH *handler.Task,
	artifacts *artifact.Service,
	log *slog.Logger,
) {
	if tpSvc == nil {
		return
	}
	rows, err := tpSvc.ListProjectsWithRunningContentTask(ctx)
	if err != nil {
		if log != nil {
			log.Warn("扫描僵尸正文任务失败", slog.String("error", err.Error()))
		}
		return
	}
	for _, row := range rows {
		if row.TaskID == "" {
			continue
		}
		if taskH != nil && taskH.HasRunning(row.TaskID) {
			continue
		}
		runStatus := ""
		if taskRuns != nil {
			if view, getErr := taskRuns.Get(ctx, row.TaskID); getErr == nil && view != nil {
				runStatus = view.Status
			}
		}
		if runStatus == taskrun.StatusSuccess || runStatus == "completed" {
			n, syncErr := tpSvc.SyncContentFromArtifacts(ctx, row.TenantID, row.ProjectID, row.TaskID, artifacts, log)
			if (syncErr != nil || n == 0) && !row.Targeted {
				sections, written, buildErr := tpSvc.BuildContentSectionsFromNodes(ctx, row.TenantID, row.ProjectID)
				if buildErr == nil && written > 0 {
					_ = tpSvc.PersistContentGenerationSuccess(ctx, row.TenantID, row.ProjectID, row.TaskID, sections, written)
					if log != nil {
						log.Info("僵尸正文任务已按节点正文标为成功",
							slog.String("task_id", row.TaskID),
							slog.Int("written", written),
						)
					}
					continue
				}
			} else if syncErr == nil && n > 0 {
				if log != nil {
					log.Info("僵尸正文任务已同步为成功",
						slog.String("task_id", row.TaskID),
						slog.Int("written", n),
					)
				}
				continue
			}
		}
		if runStatus == taskrun.StatusRunning {
			if err := taskRuns.InterruptContentRun(ctx, row.TenantID, row.ProjectID, row.TaskID); err != nil {
				log.Warn("写入中断任务记录失败", slog.String("task_id", row.TaskID), slog.String("error", err.Error()))
				continue
			}
		}
		msg := "正文生成已中断（进程重启或任务丢失），可重新生成"
		marked, markErr := tpSvc.PersistContentGenerationInterrupted(ctx, row.TenantID, row.ProjectID, row.TaskID, msg)
		if markErr != nil {
			if log != nil {
				log.Warn("标记正文中断失败", slog.String("task_id", row.TaskID), slog.String("error", markErr.Error()))
			}
			continue
		}
		if marked && log != nil {
			log.Info("僵尸正文任务已标为 interrupted", slog.String("task_id", row.TaskID))
		}
	}
}

// byteSizeString 把字节数转成 echo BodyLimit 需要的格式。
func byteSizeString(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(int64(n), 10) + "B"
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return strconv.FormatInt(int64(n/div), 10) + string("KMGT"[exp]) + "B"
}
