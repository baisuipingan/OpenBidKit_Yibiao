package variant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"milobid-web/internal/events"
	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/agent/consistency"
	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/settings"
	"milobid-web/internal/service/taskrun"
	"milobid-web/internal/service/textutil"
	"milobid-web/internal/store"
)

// Service 管理多方案版本快照、多策略批量生成队列与一键设为主投标版。
type Service struct {
	pool     *pgxpool.Pool
	q        *store.Queries
	tpSvc    *service.TechnicalPlanService
	settings *settings.Service
	agentSvc *agent.Service
	taskRuns *taskrun.Service
	bus      *events.Bus
	log      *slog.Logger

	mu              sync.RWMutex
	batches         map[string]*BatchTaskStatus
	activeByProject map[string]string
}

// NewService 创建多方案管理服务。
func NewService(
	pool *pgxpool.Pool,
	tpSvc *service.TechnicalPlanService,
	settingsSvc *settings.Service,
	agentSvc *agent.Service,
	taskRuns *taskrun.Service,
	bus *events.Bus,
	log *slog.Logger,
) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		pool:            pool,
		q:               store.New(pool),
		tpSvc:           tpSvc,
		settings:        settingsSvc,
		agentSvc:        agentSvc,
		taskRuns:        taskRuns,
		bus:             bus,
		log:             log,
		batches:         make(map[string]*BatchTaskStatus),
		activeByProject: make(map[string]string),
	}
}

// List 列出当前项目全部候选方案与批量任务状态。
func (s *Service) List(ctx context.Context, tenantID, projectID string) (*ListResult, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListBidPlanVariants(ctx, tid, pid)
	if err != nil {
		return nil, fmt.Errorf("查询候选方案失败: %w", err)
	}
	items := make([]VariantSummary, 0, len(rows))
	for _, row := range rows {
		items = append(items, toVariantSummary(row))
	}
	return &ListResult{
		Items:     items,
		BatchTask: s.projectBatchStatus(projectID),
	}, nil
}

// Snapshot 将当前技术方案工作副本保存为一个候选方案快照。
func (s *Service) Snapshot(ctx context.Context, tenantID, projectID, name, strategyNote string) (*VariantSummary, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	count, err := s.q.CountBidPlanVariants(ctx, tid, pid)
	if err != nil {
		return nil, fmt.Errorf("统计候选方案数量失败: %w", err)
	}

	meta, err := s.q.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{ProjectID: pid, TenantID: tid})
	if err != nil {
		return nil, fmt.Errorf("读取项目元数据失败: %w", err)
	}
	cfg, err := s.q.EnsureGenerationConfig(ctx, store.EnsureGenerationConfigParams{ProjectID: pid, TenantID: tid})
	if err != nil {
		return nil, fmt.Errorf("读取生成配置失败: %w", err)
	}
	nodes, err := s.q.ListOutlineNodes(ctx, store.ListOutlineNodesParams{ProjectID: pid, TenantID: tid})
	if err != nil {
		return nil, fmt.Errorf("读取目录节点失败: %w", err)
	}
	if len(nodes) == 0 {
		return nil, httpx.BadRequest("当前项目尚未生成目录大纲，无法保存方案快照")
	}

	state, err := s.tpSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}

	snap, totalWords := buildSnapshotFromDB(meta, cfg, nodes, state)
	estimatedPages := EstimatePagesFromWords(totalWords)
	consistencySum := extractConsistencySummary(state)

	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = fmt.Sprintf("方案 V%d · 快照版本", count+1)
	}
	cleanNote := strings.TrimSpace(strategyNote)
	if cleanNote == "" {
		cleanNote = "基于当前工作副本保存的完整方案快照"
	}

	snapRaw, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	factsRaw, err := json.Marshal(state.GlobalFacts)
	if err != nil {
		factsRaw = []byte("[]")
	}
	consRaw, err := json.Marshal(consistencySum)
	if err != nil {
		consRaw = []byte("{}")
	}

	created, err := s.q.CreateBidPlanVariant(ctx, store.CreateBidPlanVariantParams{
		ProjectID:          pid,
		TenantID:           tid,
		Name:               cleanName,
		StrategyNote:       cleanNote,
		ServiceTier:        normalizePresetID(cfg.ServiceTier),
		BidFormatMode:      normalizeFormat(cfg.BidFormatMode),
		IsActive:           true,
		TotalWords:         int32(totalWords),
		EstimatedPages:     estimatedPages,
		OutlineSnapshot:    snapRaw,
		GlobalFacts:        factsRaw,
		ConsistencySummary: consRaw,
	})
	if err != nil {
		return nil, fmt.Errorf("保存方案快照失败: %w", err)
	}
	// 同步镜像至 bid_documents，确保在项目看板「本项目方案与文本」中立即可见
	s.mirrorVariantToDocument(ctx, created, cfg.TargetPages)
	summary := toVariantSummary(created)
	return &summary, nil
}

// Activate 将指定候选方案还原到当前项目工作副本并设为主投标版本。
func (s *Service) Activate(ctx context.Context, tenantID, projectID, variantID string) (*ActivateResult, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	vid, err := uuid.Parse(variantID)
	if err != nil {
		return nil, httpx.BadRequest("无效的方案标识")
	}
	variantRow, err := s.q.GetBidPlanVariant(ctx, tid, pid, vid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.NotFound("候选方案不存在或已被删除")
	}
	if err != nil {
		return nil, fmt.Errorf("读取候选方案失败: %w", err)
	}

	var snap OutlineSnapshot
	if err := json.Unmarshal(variantRow.OutlineSnapshot, &snap); err != nil {
		return nil, fmt.Errorf("解析方案目录快照失败: %w", err)
	}
	if len(snap.Nodes) == 0 {
		return nil, httpx.BadRequest("该方案快照缺少目录节点数据，无法激活")
	}

	var globalFacts []any
	if len(variantRow.GlobalFacts) > 0 {
		_ = json.Unmarshal(variantRow.GlobalFacts, &globalFacts)
	}
	if globalFacts == nil {
		globalFacts = []any{}
	}

	// 按层级升序确保父节点先于子节点插入，满足外键自引用约束。
	sortedNodes := append([]SnapshotNode(nil), snap.Nodes...)
	sort.SliceStable(sortedNodes, func(i, j int) bool {
		if sortedNodes[i].Level != sortedNodes[j].Level {
			return sortedNodes[i].Level < sortedNodes[j].Level
		}
		return sortedNodes[i].SortOrder < sortedNodes[j].SortOrder
	})

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		qt := s.q.WithTx(tx)
		meta, err := qt.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{ProjectID: pid, TenantID: tid})
		if err != nil {
			return err
		}
		if _, err := qt.EnsureGenerationConfig(ctx, store.EnsureGenerationConfigParams{ProjectID: pid, TenantID: tid}); err != nil {
			return err
		}
		if err := qt.DeleteContentSectionsByProject(ctx, store.DeleteContentSectionsByProjectParams{ProjectID: pid, TenantID: tid}); err != nil {
			return err
		}
		if err := qt.DeleteOutlineNodesByProjectTx(ctx, store.DeleteOutlineNodesByProjectTxParams{ProjectID: pid, TenantID: tid}); err != nil {
			return err
		}

		sectionsMap := map[string]any{}
		sectionWords := map[string]int{}
		totalWords := 0
		hasContent := false

		for _, n := range sortedNodes {
			nodeUUID, parseErr := uuid.Parse(n.NodeID)
			if parseErr != nil {
				nodeUUID = uuid.New()
			}
			var parentUUID *uuid.UUID
			if n.ParentNodeID != nil && *n.ParentNodeID != "" {
				if p, pErr := uuid.Parse(*n.ParentNodeID); pErr == nil {
					parentUUID = &p
				}
			}
			var contentMode pgtype.Text
			if n.ContentMode != nil && *n.ContentMode != "" {
				contentMode = pgtype.Text{String: *n.ContentMode, Valid: true}
			}
			var contentModeNote pgtype.Text
			if n.ContentModeNote != nil && *n.ContentModeNote != "" {
				contentModeNote = pgtype.Text{String: *n.ContentModeNote, Valid: true}
			}
			var ruleBasis pgtype.Text
			if n.RuleBasis != nil && *n.RuleBasis != "" {
				ruleBasis = pgtype.Text{String: *n.RuleBasis, Valid: true}
			}
			var reqIDPg, reqTitlePg pgtype.Text
			if n.SourceRequirementID != "" {
				reqIDPg = pgtype.Text{String: n.SourceRequirementID, Valid: true}
			}
			if n.SourceRequirementTitle != "" {
				reqTitlePg = pgtype.Text{String: n.SourceRequirementTitle, Valid: true}
			}
			knowledgeRaw := []byte("[]")
			if len(n.KnowledgeItemIDs) > 0 {
				if encoded, err := json.Marshal(n.KnowledgeItemIDs); err == nil {
					knowledgeRaw = encoded
				}
			}
			externalID := n.ExternalID
			if externalID == "" {
				externalID = nodeUUID.String()
			}

			if _, err := tx.Exec(ctx, `
INSERT INTO technical_plan_outline_nodes (
  node_id, project_id, tenant_id, parent_node_id, sort_order, level,
  title, description, content_mode, content_mode_note, rule_basis,
  source_requirement_id, source_requirement_title, knowledge_item_ids, content, external_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
				nodeUUID, pid, tid, parentUUID, n.SortOrder, n.Level,
				n.Title, n.Description, contentMode, contentModeNote, ruleBasis,
				reqIDPg, reqTitlePg, knowledgeRaw, n.Content, externalID,
			); err != nil {
				return fmt.Errorf("还原目录节点 %q 失败: %w", n.Title, err)
			}

			if strings.TrimSpace(n.Content) != "" {
				hasContent = true
				if err := qt.UpsertContentSection(ctx, store.UpsertContentSectionParams{
					TenantID: tid, ProjectID: pid, NodeID: nodeUUID, Status: "success",
				}); err != nil {
					return err
				}
				plain := readableTextFromBody(n.Content)
				w := textutil.CountReadableWords(plain)
				if w > 0 {
					sectionWords[nodeUUID.String()] = w
					totalWords += w
				}
				sectionsMap[nodeUUID.String()] = map[string]any{
					"id":      nodeUUID.String(),
					"title":   n.Title,
					"status":  "success",
					"content": content.SectionPreview(n.Content, plain),
					"words":   w,
				}
			}
		}

		extra := map[string]any{}
		if len(meta.Extra) > 0 {
			_ = json.Unmarshal(meta.Extra, &extra)
		}
		if extra == nil {
			extra = map[string]any{}
		}
		extra["globalFacts"] = globalFacts
		if len(snap.ContentSections) > 0 && len(sectionsMap) == 0 {
			extra["contentGenerationSections"] = snap.ContentSections
		} else {
			extra["contentGenerationSections"] = sectionsMap
		}
		if len(snap.AppliedOutline) > 0 && string(snap.AppliedOutline) != "null" {
			var applied any
			if json.Unmarshal(snap.AppliedOutline, &applied) == nil {
				extra["appliedOutline"] = applied
			}
		}
		delete(extra, "documentAdjustmentEnabled")
		delete(extra, "bidDocumentAdjustmentTask")
		delete(extra, "sectionAdjustmentTask")

		if hasContent {
			extra["contentGenerationTask"] = map[string]any{
				"task_id":      uuid.NewString(),
				"type":         "content-generation",
				"status":       "success",
				"progress":     100,
				"message":      fmt.Sprintf("已切换为主投标版本：%s", variantRow.Name),
				"completed_at": time.Now().UTC().Format(time.RFC3339),
			}
		}

		extraRaw, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		runtimeRaw, _ := json.Marshal(map[string]any{
			"section_words":      sectionWords,
			"total_words":        totalWords,
			"phase":              "idle",
			"paused":             false,
			"generation_started": hasContent,
		})
		wordControlRaw, _ := json.Marshal(snap.WordControl)
		step := "outline-generation"
		if hasContent {
			step = "content-edit"
		}

		if _, err := tx.Exec(ctx, `
UPDATE technical_plan_meta
SET step = $3,
    outline_project_name = $4,
    outline_project_overview = $5,
    outline_word_control_snapshot = CASE WHEN $6::text = 'null' OR $6::text = '{}' THEN outline_word_control_snapshot ELSE $6::jsonb END,
    content_generation_runtime = $7::jsonb,
    extra = $8::jsonb,
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2`,
			tid, pid, step, snap.OutlineProjectName, snap.OutlineProjectOverview,
			string(wordControlRaw), runtimeRaw, extraRaw,
		); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
UPDATE technical_plan_generation_config
SET service_tier = $3,
    bid_format_mode = $4,
    target_pages = CASE WHEN $5 > 0 THEN $5 ELSE target_pages END,
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2`,
			tid, pid, normalizePresetID(variantRow.ServiceTier), normalizeFormat(variantRow.BidFormatMode), snap.TargetPages,
		); err != nil {
			return err
		}

		return qt.SetActiveBidPlanVariant(ctx, tid, pid, vid)
	})
	if err != nil {
		return nil, fmt.Errorf("设为主投标版本失败: %w", err)
	}

	updatedRow, err := s.q.GetBidPlanVariant(ctx, tid, pid, vid)
	if err != nil {
		return nil, err
	}
	state, err := s.tpSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	return &ActivateResult{
		Variant: toVariantSummary(updatedRow),
		State:   state,
	}, nil
}

// Delete 删除指定候选方案，不影响当前工作副本。
func (s *Service) Delete(ctx context.Context, tenantID, projectID, variantID string) error {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return err
	}
	vid, err := uuid.Parse(variantID)
	if err != nil {
		return httpx.BadRequest("无效的方案标识")
	}
	deleted, err := s.q.DeleteBidPlanVariant(ctx, tid, pid, vid)
	if err != nil {
		return fmt.Errorf("删除候选方案失败: %w", err)
	}
	if !deleted {
		return httpx.NotFound("候选方案不存在")
	}
	return nil
}

// StartBatchGenerate 启动同项目多策略顺序批量生成队列，通过 SSE 推送每份候选方案进度。
func (s *Service) StartBatchGenerate(ctx context.Context, tenantID, projectID, ownerID string, req BatchGenerateRequest) (*BatchTaskStatus, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}

	strategies := normalizeStrategies(req)
	if len(strategies) == 0 {
		return nil, httpx.BadRequest("请至少指定 1 份候选生成策略")
	}

	existingCount, err := s.q.CountBidPlanVariants(ctx, tid, pid)
	if err != nil {
		return nil, fmt.Errorf("统计候选方案数量失败: %w", err)
	}

	s.mu.Lock()
	if activeID := s.activeByProject[projectID]; activeID != "" {
		if active := s.batches[activeID]; active != nil && active.Status == "running" {
			s.mu.Unlock()
			return nil, httpx.Conflict("TASK_RUNNING", "当前项目已有批量多方案生成任务正在运行")
		}
	}
	s.mu.Unlock()

	state, err := s.tpSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	if len(state.Outline) == 0 {
		return nil, httpx.NewAPIError(http.StatusOK, "NO_OUTLINE", "请先在「标书编制」阶段生成目录大纲，再发起多方案批量生成")
	}

	provider, modelCfg, err := s.settings.ProviderForProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, httpx.NewAPIError(http.StatusOK, "MISSING_PROVIDER", err.Error())
	}

	meta, err := s.q.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{ProjectID: pid, TenantID: tid})
	if err != nil {
		return nil, err
	}
	cfg, err := s.q.EnsureGenerationConfig(ctx, store.EnsureGenerationConfigParams{ProjectID: pid, TenantID: tid})
	if err != nil {
		return nil, err
	}
	nodes, err := s.q.ListOutlineNodes(ctx, store.ListOutlineNodesParams{ProjectID: pid, TenantID: tid})
	if err != nil {
		return nil, err
	}
	tenderMD, _ := s.tpSvc.ReadTenderMarkdown(ctx, tenantID, projectID)

	// 若用户尚未保存工作副本且有正文，可选自动保留一份基线快照。
	if req.AutoSnapshotCurrent && existingCount == 0 && hasGeneratedNodeContent(nodes) {
		_, _ = s.Snapshot(ctx, tenantID, projectID, "基准版 · 当前工作副本", "批量多策略生成前自动保留的基准版本")
	}

	batchTaskID := uuid.NewString()
	now := time.Now().UTC().Format(time.RFC3339)
	items := make([]BatchVariantProgress, len(strategies))
	for i, st := range strategies {
		items[i] = BatchVariantProgress{
			Index:  i,
			Name:   st.Name,
			Status: "pending",
		}
	}
	status := &BatchTaskStatus{
		BatchTaskID: batchTaskID,
		ProjectID:   projectID,
		Status:      "running",
		Progress:    2,
		TotalCount:  len(strategies),
		Message:     fmt.Sprintf("已排队 %d 份候选方案，正在依次生成", len(strategies)),
		Items:       items,
		StartedAt:   now,
		UpdatedAt:   now,
	}

	s.mu.Lock()
	s.batches[batchTaskID] = status
	s.activeByProject[projectID] = batchTaskID
	s.mu.Unlock()

	if s.taskRuns != nil {
		_ = s.taskRuns.Create(ctx, taskrun.CreateParams{
			TenantID:  tenantID,
			ProjectID: projectID,
			TaskID:    batchTaskID,
			Kind:      "variant-batch-generation",
			OwnerID:   ownerID,
		})
	}
	s.publishBatchEvent(tenantID, ownerID, projectID, status)

	go s.runBatchQueue(tenantID, projectID, ownerID, batchTaskID, strategies, meta, cfg, nodes, state, tenderMD, provider, modelCfg)

	copyStatus := cloneBatchStatus(status)
	return copyStatus, nil
}

func (s *Service) runBatchQueue(
	tenantID, projectID, ownerID, batchTaskID string,
	strategies []StrategySpec,
	meta store.TechnicalPlanMetum,
	cfg store.TechnicalPlanGenerationConfig,
	baseNodes []store.TechnicalPlanOutlineNode,
	baseState *service.PlanState,
	tenderMD string,
	provider agent.Provider,
	modelCfg agent.ModelConfig,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()

	tid := uuid.MustParse(tenantID)
	pid := uuid.MustParse(projectID)

	succeeded := 0
	var lastErr string

	for i, st := range strategies {
		s.updateBatchItem(tenantID, ownerID, projectID, batchTaskID, i, "running",
			fmt.Sprintf("正在生成第 %d/%d 份方案：%s", i+1, len(strategies), st.Name), "", "")

		variantRow, err := s.generateSingleVariant(ctx, tid, pid, st, meta, cfg, baseNodes, baseState, tenderMD, provider, modelCfg)
		if err != nil {
			lastErr = err.Error()
			s.log.Warn("生成候选方案失败", slog.String("strategy", st.Name), slog.String("error", lastErr))
			s.updateBatchItem(tenantID, ownerID, projectID, batchTaskID, i, "error",
				fmt.Sprintf("方案「%s」生成失败", st.Name), "", lastErr)
			continue
		}
		succeeded++
		s.updateBatchItem(tenantID, ownerID, projectID, batchTaskID, i, "success",
			fmt.Sprintf("已完成 %d/%d 份方案（%s）", succeeded, len(strategies), variantRow.Name),
			variantRow.ID.String(), "")
	}

	s.mu.Lock()
	cur := s.batches[batchTaskID]
	if cur != nil {
		cur.CompletedCount = succeeded
		cur.Progress = 100
		cur.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if succeeded == 0 {
			cur.Status = "error"
			cur.Error = lastErr
			if cur.Error == "" {
				cur.Error = "批量生成候选方案失败"
			}
			cur.Message = cur.Error
		} else {
			cur.Status = "success"
			cur.Message = fmt.Sprintf("已完成 %d/%d 份候选方案生成，可前往 AI 模拟评标横向对比", succeeded, len(strategies))
		}
	}
	finalSnapshot := cloneBatchStatus(cur)
	s.mu.Unlock()

	if s.taskRuns != nil {
		s.taskRuns.Finish(ctx, batchTaskID, succeeded > 0, lastErr)
	}
	s.publishBatchEvent(tenantID, ownerID, projectID, finalSnapshot)
}

func (s *Service) generateSingleVariant(
	ctx context.Context,
	tid, pid uuid.UUID,
	st StrategySpec,
	meta store.TechnicalPlanMetum,
	cfg store.TechnicalPlanGenerationConfig,
	baseNodes []store.TechnicalPlanOutlineNode,
	baseState *service.PlanState,
	tenderMD string,
	provider agent.Provider,
	modelCfg agent.ModelConfig,
) (store.BidPlanVariant, error) {
	snap, _ := buildSnapshotFromDB(meta, cfg, baseNodes, baseState)
	presetID := normalizePresetID(st.ModelPresetID)
	if presetID == "" {
		presetID = normalizePresetID(cfg.ServiceTier)
	}
	if s.settings != nil && presetID != "" {
		if routedP, routedMC, rErr := s.settings.ProviderForPreset(ctx, tid.String(), presetID); rErr == nil {
			provider, modelCfg = routedP, routedMC
		}
	}
	bidMode := normalizeFormat(st.BidFormatMode)
	if st.BidFormatMode == "" {
		bidMode = normalizeFormat(cfg.BidFormatMode)
	}
	targetPages := st.TargetPages
	if targetPages <= 0 {
		targetPages = cfg.TargetPages
	}
	snap.TargetPages = targetPages

	leafIndices := collectAILeafIndices(snap.Nodes)
	if len(leafIndices) == 0 {
		return store.BidPlanVariant{}, errors.New("当前目录没有可用于生成的 AI 技术章节")
	}

	perSectionWords := computeSectionWordBudget(targetPages, cfg, len(leafIndices))
	factsJSON, _ := json.Marshal(baseState.GlobalFacts)
	tenderContext := buildVariantTenderContext(baseState, tenderMD)

	concurrency := 2
	if modelCfg.ConcurrencyLimit == 1 {
		concurrency = 1
	}
	sem := make(chan struct{}, concurrency)
	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup

	for _, idx := range leafIndices {
		wg.Add(1)
		go func(nodeIdx int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			node := &snap.Nodes[nodeIdx]
			prompt := buildVariantSectionPrompt(st, bidMode, perSectionWords, node, tenderContext, string(factsJSON))
			systemPrompt := "你是资深建设工程投标编制专家，负责编写可直接导出 Word 的高精度技术标章节正文。严格使用受限 HTML 标签（<p>、<ul>、<ol>、<li>、<table>、<thead>、<tbody>、<tr>、<th>、<td>、<strong>），严禁输出 <h1>-<h6>、<div> 或 Markdown 语法。"
			if bidMode == "blind" {
				systemPrompt += "本项目为【暗标模式】，严禁出现任何投标人公司名称、品牌字号、人员真实姓名、联系方式或可识别投标人的信息。"
			}

			maxTokens := modelCfg.OutputTokenLimit
			if maxTokens <= 0 || maxTokens > 8192 {
				maxTokens = 4096
			}
			res, err := s.agentSvc.RunTextTask(ctx, agent.TextTaskSpec{
				TenantID:              tid.String(),
				ProjectID:             pid.String(),
				ModelPresetID:         presetID,
				Provider:              provider,
				Model:                 modelCfg,
				System:                systemPrompt,
				Prompt:                prompt,
				Timeout:               4 * time.Minute,
				MaxTokens:             maxTokens,
				RetryWithoutStreaming: true,
			})
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("章节「%s」生成失败: %w", node.Title, err)
				}
				mu.Unlock()
				return
			}
			normalized, normErr := normalizeVariantSectionBody(res.Text)
			if normErr != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("章节「%s」正文规范化失败: %w", node.Title, normErr)
				}
				mu.Unlock()
				return
			}
			mu.Lock()
			node.Content = normalized.Content
			mu.Unlock()
		}(idx)
	}
	wg.Wait()

	if firstErr != nil {
		return store.BidPlanVariant{}, firstErr
	}

	// 计算字数与一致性摘要
	sectionsMap := make(map[string]any, len(leafIndices))
	consistencySections := make([]consistency.Section, 0, len(leafIndices))
	totalWords := 0
	for _, n := range snap.Nodes {
		if strings.TrimSpace(n.Content) == "" {
			continue
		}
		plain := readableTextFromBody(n.Content)
		w := textutil.CountReadableWords(plain)
		totalWords += w
		sectionsMap[n.NodeID] = map[string]any{
			"id":      n.NodeID,
			"title":   n.Title,
			"status":  "success",
			"content": content.SectionPreview(n.Content, plain),
			"words":   w,
		}
		if w >= 20 {
			consistencySections = append(consistencySections, consistency.Section{
				NodeID:  n.NodeID,
				Title:   n.Title,
				Level:   int(n.Level),
				Content: plain,
			})
		}
	}
	snap.ContentSections = sectionsMap

	consSummary := s.quickConsistencyCheck(ctx, tid.String(), pid.String(), consistencySumInput{
		sections:    consistencySections,
		globalFacts: string(factsJSON),
		provider:    provider,
		modelCfg:    modelCfg,
	})

	snapRaw, err := json.Marshal(snap)
	if err != nil {
		return store.BidPlanVariant{}, err
	}
	consRaw, _ := json.Marshal(consSummary)
	strategyNote := strings.TrimSpace(st.FocusPrompt)
	if strategyNote == "" {
		strategyNote = fmt.Sprintf("模式：%s", formatDisplay(bidMode))
	}

	created, err := s.q.CreateBidPlanVariant(ctx, store.CreateBidPlanVariantParams{
		ProjectID:          pid,
		TenantID:           tid,
		Name:               st.Name,
		StrategyNote:       strategyNote,
		ServiceTier:        presetID,
		BidFormatMode:      bidMode,
		IsActive:           false,
		TotalWords:         int32(totalWords),
		EstimatedPages:     EstimatePagesFromWords(totalWords),
		OutlineSnapshot:    snapRaw,
		GlobalFacts:        factsJSON,
		ConsistencySummary: consRaw,
	})
	if err == nil {
		s.mirrorVariantToDocument(ctx, created, st.TargetPages)
	}
	return created, err
}

func (s *Service) mirrorVariantToDocument(ctx context.Context, v store.BidPlanVariant, targetPages int32) {
	if s.q == nil {
		return
	}
	step := "outline-generation"
	if v.TotalWords > 0 {
		step = "content-edit"
	}
	var snap OutlineSnapshot
	_ = json.Unmarshal(v.OutlineSnapshot, &snap)
	nodeCount := int32(len(snap.Nodes))
	aiCount := int32(len(collectAILeafIndices(snap.Nodes)))
	contentCount := int32(0)
	for _, n := range snap.Nodes {
		if strings.TrimSpace(n.Content) != "" {
			contentCount++
		}
	}
	idCopy := v.ID
	_, _ = s.q.CreateBidDocument(ctx, store.CreateBidDocumentParams{
		ID:                 &idCopy,
		ProjectID:          v.ProjectID,
		TenantID:           v.TenantID,
		Name:               v.Name,
		DocType:            "technical_plan",
		Status:             "candidate",
		IsPrimary:          false,
		StrategyNote:       v.StrategyNote,
		BidFormatMode:      normalizeFormat(v.BidFormatMode),
		ServiceTier:        v.ServiceTier,
		TargetPages:        targetPages,
		Step:               step,
		OutlineNodeCount:   nodeCount,
		AiSectionCount:     aiCount,
		ContentCount:       contentCount,
		TotalWords:         v.TotalWords,
		EstimatedPages:     v.EstimatedPages,
		ConsistencySummary: v.ConsistencySummary,
		LatestScore:        v.LatestScore,
		LatestDocxAssetID:  v.DocxAssetID,
		OutlineSnapshot:    v.OutlineSnapshot,
	})
}

type consistencySumInput struct {
	sections    []consistency.Section
	globalFacts string
	provider    agent.Provider
	modelCfg    agent.ModelConfig
}

func (s *Service) quickConsistencyCheck(ctx context.Context, tenantID, projectID string, in consistencySumInput) ConsistencySummary {
	if len(in.sections) == 0 {
		return ConsistencySummary{}
	}
	checkCtx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	runner := consistency.NewRunner(s.agentSvc, s.log)
	report, err := runner.Check(checkCtx, consistency.Options{
		TenantID:    tenantID,
		ProjectID:   projectID,
		Sections:    in.sections,
		GlobalFacts: in.globalFacts,
		Provider:    in.provider,
		Model:       in.modelCfg,
	})
	if err != nil || report == nil {
		return ConsistencySummary{}
	}
	sum := ConsistencySummary{
		Total: len(report.Issues),
		SummaryText: fmt.Sprintf(
			"共检查 %d 节，发现 %d 项高风险 / %d 项中风险 / %d 项低风险",
			report.CheckedSections, report.HighCount, report.MediumCount, report.LowCount,
		),
	}
	for _, iss := range report.Issues {
		switch strings.ToLower(strings.TrimSpace(iss.Severity)) {
		case "high":
			sum.High++
		case "low":
			sum.Low++
		default:
			sum.Medium++
		}
	}
	return sum
}

func (s *Service) resolveProject(ctx context.Context, tenantID, projectID string) (uuid.UUID, uuid.UUID, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return uuid.Nil, uuid.Nil, httpx.Unauthorized("登录态异常，请重新登录")
	}
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return uuid.Nil, uuid.Nil, httpx.BadRequest("项目标识格式非法")
	}
	if _, err := s.q.GetProject(ctx, store.GetProjectParams{ID: pid, TenantID: tid}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, uuid.Nil, httpx.NotFound("项目不存在或无权访问")
		}
		return uuid.Nil, uuid.Nil, fmt.Errorf("校验项目归属失败: %w", err)
	}
	return tid, pid, nil
}

func (s *Service) projectBatchStatus(projectID string) *BatchTaskStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id := s.activeByProject[projectID]
	if id == "" {
		return nil
	}
	return cloneBatchStatus(s.batches[id])
}

func (s *Service) updateBatchItem(tenantID, ownerID, projectID, batchTaskID string, idx int, itemStatus, message, variantID, itemErr string) {
	s.mu.Lock()
	cur := s.batches[batchTaskID]
	if cur == nil {
		s.mu.Unlock()
		return
	}
	if idx >= 0 && idx < len(cur.Items) {
		cur.Items[idx].Status = itemStatus
		cur.Items[idx].Message = message
		if variantID != "" {
			cur.Items[idx].VariantID = variantID
		}
		if itemErr != "" {
			cur.Items[idx].Error = itemErr
		}
	}
	done := 0
	succeeded := 0
	for _, it := range cur.Items {
		if it.Status == "success" || it.Status == "error" {
			done++
		}
		if it.Status == "success" {
			succeeded++
		}
	}
	cur.CompletedCount = succeeded
	cur.Message = message
	cur.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if cur.TotalCount > 0 {
		cur.Progress = min(95, max(5, done*95/cur.TotalCount))
	}
	snap := cloneBatchStatus(cur)
	s.mu.Unlock()

	if s.taskRuns != nil && snap != nil {
		s.taskRuns.UpdateProgress(context.Background(), batchTaskID, map[string]any{
			"completedCount": snap.CompletedCount,
			"totalCount":     snap.TotalCount,
			"progress":       snap.Progress,
		})
	}
	s.publishBatchEvent(tenantID, ownerID, projectID, snap)
}

func (s *Service) publishBatchEvent(tenantID, ownerID, projectID string, status *BatchTaskStatus) {
	if s.bus == nil || status == nil {
		return
	}
	s.bus.Publish("task", events.Scope{
		TenantID:  tenantID,
		UserID:    ownerID,
		ProjectID: projectID,
	}, map[string]any{
		"projectId": projectID,
		"task": map[string]any{
			"task_id":    status.BatchTaskID,
			"type":       "variant-batch-generation",
			"status":     status.Status,
			"progress":   status.Progress,
			"message":    status.Message,
			"error":      status.Error,
			"started_at": status.StartedAt,
			"updated_at": status.UpdatedAt,
		},
		"variantBatchTask": status,
	})
}

func cloneBatchStatus(src *BatchTaskStatus) *BatchTaskStatus {
	if src == nil {
		return nil
	}
	cp := *src
	cp.Items = append([]BatchVariantProgress(nil), src.Items...)
	return &cp
}

func buildSnapshotFromDB(
	meta store.TechnicalPlanMetum,
	cfg store.TechnicalPlanGenerationConfig,
	nodes []store.TechnicalPlanOutlineNode,
	state *service.PlanState,
) (OutlineSnapshot, int) {
	snapNodes := make([]SnapshotNode, 0, len(nodes))
	totalWords := 0
	for _, n := range nodes {
		var parent *string
		if n.ParentNodeID != nil {
			p := n.ParentNodeID.String()
			parent = &p
		}
		var cm, cmNote, ruleBasis *string
		if n.ContentMode.Valid {
			v := n.ContentMode.String
			cm = &v
		}
		if n.ContentModeNote.Valid {
			v := n.ContentModeNote.String
			cmNote = &v
		}
		if n.RuleBasis.Valid {
			v := n.RuleBasis.String
			ruleBasis = &v
		}
		var reqID, reqTitle string
		if n.SourceRequirementID.Valid {
			reqID = n.SourceRequirementID.String
		}
		if n.SourceRequirementTitle.Valid {
			reqTitle = n.SourceRequirementTitle.String
		}
		var knowledgeIDs []string
		if len(n.KnowledgeItemIds) > 0 && string(n.KnowledgeItemIds) != "null" {
			_ = json.Unmarshal(n.KnowledgeItemIds, &knowledgeIDs)
		}
		if n.Content != "" {
			totalWords += textutil.CountReadableWords(readableTextFromBody(n.Content))
		}
		snapNodes = append(snapNodes, SnapshotNode{
			NodeID:                 n.NodeID.String(),
			ExternalID:             n.ExternalID,
			ParentNodeID:           parent,
			SortOrder:              n.SortOrder,
			Level:                  n.Level,
			Title:                  n.Title,
			Description:            n.Description,
			ContentMode:            cm,
			ContentModeNote:        cmNote,
			RuleBasis:              ruleBasis,
			SourceRequirementID:    reqID,
			SourceRequirementTitle: reqTitle,
			KnowledgeItemIDs:       knowledgeIDs,
			Content:                n.Content,
		})
	}

	var appliedRaw json.RawMessage
	if len(meta.Extra) > 0 {
		var extra map[string]json.RawMessage
		if json.Unmarshal(meta.Extra, &extra) == nil {
			appliedRaw = extra["appliedOutline"]
		}
	}

	return OutlineSnapshot{
		OutlineProjectName:     meta.OutlineProjectName,
		OutlineProjectOverview: meta.OutlineProjectOverview,
		TargetPages:            cfg.TargetPages,
		WordControl:            state.OutlineWordControlSnapshot,
		Nodes:                  snapNodes,
		Tree:                   state.OutlineData,
		ContentSections:        state.ContentGenerationSections,
		AppliedOutline:         appliedRaw,
	}, totalWords
}

func extractConsistencySummary(state *service.PlanState) ConsistencySummary {
	if state == nil || state.ContentGenerationTask == nil {
		return ConsistencySummary{}
	}
	stats, _ := state.ContentGenerationTask["stats"].(map[string]any)
	contentStats, _ := stats["content"].(map[string]any)
	if contentStats == nil {
		return ConsistencySummary{}
	}
	var sum ConsistencySummary
	if summary, ok := contentStats["consistency_summary"].(string); ok {
		sum.SummaryText = summary
	}
	if details, ok := contentStats["consistency_issue_details"].([]any); ok && len(details) > 0 {
		sum.Total = len(details)
		for _, item := range details {
			m, _ := item.(map[string]any)
			sev, _ := m["severity"].(string)
			switch strings.ToLower(strings.TrimSpace(sev)) {
			case "high":
				sum.High++
			case "low":
				sum.Low++
			default:
				sum.Medium++
			}
		}
		return sum
	}
	if rem, ok := contentStats["consistency_remaining_issues"].([]any); ok && len(rem) > 0 {
		sum.Total = len(rem)
		sum.Medium = len(rem)
	}
	return sum
}

func toVariantSummary(row store.BidPlanVariant) VariantSummary {
	var cs ConsistencySummary
	if len(row.ConsistencySummary) > 0 {
		_ = json.Unmarshal(row.ConsistencySummary, &cs)
	}
	docxID := ""
	if row.DocxAssetID != nil {
		docxID = row.DocxAssetID.String()
	}
	return VariantSummary{
		ID:                 row.ID.String(),
		ProjectID:          row.ProjectID.String(),
		Name:               row.Name,
		StrategyNote:       row.StrategyNote,
		ModelPresetID:      normalizePresetID(row.ServiceTier),
		BidFormatMode:      normalizeFormat(row.BidFormatMode),
		IsActive:           row.IsActive,
		TotalWords:         row.TotalWords,
		EstimatedPages:     row.EstimatedPages,
		ConsistencySummary: cs,
		RiskCount:          cs.Total,
		HighRiskCount:      cs.High,
		DocxAssetID:        docxID,
		LatestScore:        row.LatestScore,
		CreatedAt:          row.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:          row.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func normalizeStrategies(req BatchGenerateRequest) []StrategySpec {
	if len(req.Strategies) > 0 {
		out := make([]StrategySpec, 0, len(req.Strategies))
		for i, st := range req.Strategies {
			name := strings.TrimSpace(st.Name)
			if name == "" {
				name = fmt.Sprintf("候选方案 V%d", i+1)
			}
			out = append(out, StrategySpec{
				Name:          name,
				ModelPresetID: normalizePresetID(st.ModelPresetID),
				BidFormatMode: st.BidFormatMode,
				FocusPrompt:   strings.TrimSpace(st.FocusPrompt),
				TargetPages:   max(0, st.TargetPages),
			})
		}
		return out
	}
	count := req.Count
	if count <= 0 {
		return nil
	}
	if count > MaxVariantsPerProject {
		count = MaxVariantsPerProject
	}
	presets := []StrategySpec{
		{Name: "方案 V1 · 综合均衡版", FocusPrompt: "全面响应招标评分细则，平衡工艺细节、工期保障与质量安全体系"},
		{Name: "方案 V2 · 重难点工艺深化版", FocusPrompt: "重点深化施工重难点工序、关键工艺参数、图纸与工程量清单衔接细节"},
		{Name: "方案 V3 · 工期与资源保障版", FocusPrompt: "突出关键线路工期控制、劳动力机械动态调配与现场交通/环保应急预案"},
		{Name: "方案 V4 · 精简提炼高分版", FocusPrompt: "精简冗余描述，用量化指标、对比表格与要点清单直击评分点", TargetPages: 45},
		{Name: "方案 V5 · 精炼初稿版", FocusPrompt: "结构完整、表达精炼，快速形成可直接评审的候选稿"},
	}
	out := make([]StrategySpec, 0, count)
	for i := 0; i < count; i++ {
		if i < len(presets) {
			out = append(out, presets[i])
		} else {
			out = append(out, StrategySpec{
				Name:        fmt.Sprintf("方案 V%d · 策略增强版", i+1),
				FocusPrompt: fmt.Sprintf("策略维度 %d：强化工程定量指标与现场特殊工况响应措施", i+1),
			})
		}
	}
	return out
}

func collectAILeafIndices(nodes []SnapshotNode) []int {
	hasChild := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if n.ParentNodeID != nil && *n.ParentNodeID != "" {
			hasChild[*n.ParentNodeID] = true
		}
	}
	var indices []int
	for i, n := range nodes {
		if hasChild[n.NodeID] {
			continue
		}
		mode := ""
		if n.ContentMode != nil {
			mode = *n.ContentMode
		}
		if mode == "" || mode == "ai-generate" || mode == "technical" {
			indices = append(indices, i)
		}
	}
	return indices
}

func hasGeneratedNodeContent(nodes []store.TechnicalPlanOutlineNode) bool {
	for _, n := range nodes {
		if strings.TrimSpace(n.Content) != "" {
			return true
		}
	}
	return false
}

func computeSectionWordBudget(targetPages int32, cfg store.TechnicalPlanGenerationConfig, leafCount int) int {
	if leafCount <= 0 {
		leafCount = 1
	}
	if targetPages > 0 {
		total := int(targetPages) * WordsPerStandardPage
		per := total / leafCount
		return max(300, min(4500, per))
	}
	if cfg.MaximumWords > 0 {
		per := int(cfg.MaximumWords) / leafCount
		return max(400, min(4000, per))
	}
	return 1500
}

func buildVariantTenderContext(state *service.PlanState, tenderMD string) string {
	var sb strings.Builder
	if state.ProjectOverview != "" {
		sb.WriteString("【项目概况】\n")
		sb.WriteString(textutil.Truncate(state.ProjectOverview, 1800))
		sb.WriteString("\n\n")
	}
	if task, ok := state.BidAnalysisTasks["techRequirements"]; ok {
		if m, ok := task.(map[string]any); ok {
			if c, ok := m["content"].(string); ok && strings.TrimSpace(c) != "" {
				sb.WriteString("【技术评分要求】\n")
				sb.WriteString(textutil.Truncate(c, 3500))
				sb.WriteString("\n\n")
			}
		}
	} else if state.TechRequirements != "" {
		sb.WriteString("【技术评分要求】\n")
		sb.WriteString(textutil.Truncate(state.TechRequirements, 3500))
		sb.WriteString("\n\n")
	}
	if strings.TrimSpace(tenderMD) != "" {
		sb.WriteString("【招标/图纸/清单关键摘录】\n")
		sb.WriteString(textutil.Truncate(tenderMD, 4500))
	}
	return sb.String()
}

func buildVariantSectionPrompt(
	st StrategySpec,
	bidMode string,
	targetWords int,
	node *SnapshotNode,
	tenderContext, factsJSON string,
) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "请为投标方案「%s」编写或优化以下章节正文：\n", st.Name)
	fmt.Fprintf(&sb, "- 章节标题：%s\n", node.Title)
	if node.Description != "" {
		fmt.Fprintf(&sb, "- 章节编制要点：%s\n", node.Description)
	}
	fmt.Fprintf(&sb, "- 本节目标篇幅：约 %d 字\n", targetWords)
	fmt.Fprintf(&sb, "- 明暗标要求：%s\n", formatDisplay(bidMode))
	if st.FocusPrompt != "" {
		fmt.Fprintf(&sb, "- 本方案差异化策略重点：%s\n", st.FocusPrompt)
	}
	if factsJSON != "" && factsJSON != "[]" && factsJSON != "null" {
		fmt.Fprintf(&sb, "\n【全局锁定工程指标（严禁矛盾）】\n%s\n", textutil.Truncate(factsJSON, 2500))
	}
	if tenderContext != "" {
		fmt.Fprintf(&sb, "\n%s\n", tenderContext)
	}
	if plain := readableTextFromBody(node.Content); utf8.RuneCountInString(plain) > 30 {
		fmt.Fprintf(&sb, "\n【当前基准正文参考（请按上述策略升级/重构，保留关键事实与工程参数）】\n%s\n", textutil.Truncate(plain, 3500))
	}
	sb.WriteString("\n输出规范：\n")
	sb.WriteString("1. 直接输出受限 HTML 片段（仅允许顶层 <p>、<ul>、<ol>、<table> 标签，表格需含 <thead>/<tbody>；可使用 <strong> 强调要点），不要包含 Markdown 代码围栏或 <h1>~<h6>/<div>。\n")
	sb.WriteString("2. 包含具体定量参数、施工工序、质量验收标准与风险防控措施，避免空话套话。\n")
	return sb.String()
}

var headingTagRe = regexp.MustCompile(`(?is)<h[1-6][^>]*>(.*?)</h[1-6]>`)

func normalizeVariantSectionBody(raw string) (content.NormalizedSectionBody, error) {
	cleaned := strings.TrimSpace(textutil.StripCodeFence(raw))
	if cleaned == "" {
		return content.NormalizedSectionBody{}, errors.New("模型返回空正文")
	}
	// 把模型偶尔输出的 <h1>~<h6> 转成受限 HTML 支持的 <p><strong>...</strong></p>
	cleaned = headingTagRe.ReplaceAllString(cleaned, "<p><strong>$1</strong></p>")
	if norm, err := content.NormalizeSectionBody(content.BodyFormatHTML, cleaned); err == nil {
		return norm, nil
	}
	// 兜底：若模型返回纯文本/Markdown，按段转为 <p>...</p> 再规范化，确保可导出的 Word 合法。
	var sb strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(cleaned, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		t = strings.TrimLeft(t, "#-*• ")
		if t == "" {
			continue
		}
		sb.WriteString("<p>")
		sb.WriteString(html.EscapeString(t))
		sb.WriteString("</p>\n")
	}
	return content.NormalizeSectionBody(content.BodyFormatHTML, sb.String())
}

func readableTextFromBody(body string) string {
	if decoded, marked, err := openxml.DecodeRestrictedBody(body); marked && err == nil {
		return decoded.Text
	}
	return body
}

func normalizePresetID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > 64 {
		return ""
	}
	return trimmed
}

func normalizeFormat(mode string) string {
	if strings.TrimSpace(strings.ToLower(mode)) == "blind" {
		return "blind"
	}
	return "open"
}

func formatDisplay(mode string) string {
	if mode == "blind" {
		return "暗标合规（严禁透露单位名称/Logo/人员姓名等标识）"
	}
	return "明标（可正常体现企业实力与图文表结构）"
}
