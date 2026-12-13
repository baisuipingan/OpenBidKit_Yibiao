package document

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/textutil"
	"milobid-web/internal/store"
)

// Service 管理单项目下的多方案与多文本生命周期（创建、克隆、自动快照切换、主版本与删除）。
type Service struct {
	pool  *pgxpool.Pool
	q     *store.Queries
	tpSvc *service.TechnicalPlanService
	log   *slog.Logger
}

// NewService 创建项目内文档服务。
func NewService(pool *pgxpool.Pool, tpSvc *service.TechnicalPlanService, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		pool:  pool,
		q:     store.New(pool),
		tpSvc: tpSvc,
		log:   log,
	}
}

// List 列出项目内所有方案/文本。
func (s *Service) List(ctx context.Context, tenantID, projectID, docType, status string) (*ListResult, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}

	allRows, err := s.q.ListBidDocumentSummaries(ctx, tid, pid, "", "")
	if err != nil {
		return nil, err
	}

	if len(allRows) == 0 {
		return &ListResult{Items: []DocumentSummary{}, CountsByType: map[string]int{}}, nil
	}
	activeID := s.resolveActiveDocID(ctx, tid, pid, allRows)
	countsByType := make(map[string]int)
	for _, r := range allRows {
		countsByType[r.DocType]++
	}

	// 读取项目实时运行状态，用于精准叠加到当前活跃文档上
	liveStats := s.readLiveTechnicalPlanStats(ctx, tid, pid)
	feasStats := s.readFeasibilityLiveStats(ctx, tid, pid)

	items := make([]DocumentSummary, 0, len(allRows))
	for _, row := range allRows {
		if docType != "" && row.DocType != docType {
			continue
		}
		if status != "" && row.Status != status {
			continue
		}
		summary := toDocumentSummary(row, activeID)
		if row.DocType == DocTypeTechnicalPlan && row.Status == StatusFinal && row.ID == activeID {
			if check, e := s.tpSvc.ReviewDelivery(ctx, tenantID, projectID, row.ID.String(), service.DeliveryConfirmation{}); e != nil || check.Stale {
				summary.Status = StatusCandidate
			}
		}
		if row.DocType == DocTypeFeasibilityReport && feasStats != nil {
			summary.Step = feasStats.step
			summary.OutlineNodeCount = feasStats.nodeCount
			summary.AiSectionCount = feasStats.leafCount
			summary.ContentCount = feasStats.contentCount
			summary.TotalWords = feasStats.totalWords
			summary.EstimatedPages = int(EstimatePagesFromWords(feasStats.totalWords))
			if feasStats.contentCount > 0 && summary.Status == StatusDraft {
				summary.Status = StatusCandidate
			}
		} else if row.ID == activeID && liveStats != nil {
			summary.Step = liveStats.step
			summary.OutlineNodeCount = liveStats.outlineNodeCount
			summary.AiSectionCount = liveStats.aiSectionCount
			summary.ContentCount = liveStats.contentCount
			summary.TotalWords = liveStats.totalWords
			summary.EstimatedPages = int(EstimatePagesFromWords(liveStats.totalWords))
			summary.HasExportedWord = summary.HasExportedWord || liveStats.hasExportedWord
			summary.ConsistencyIssueCount = liveStats.consistencyIssueCount
			summary.ConsistencyHighRiskCount = liveStats.consistencyHighRiskCount
			summary.RunningTasks = liveStats.runningTasks
			if liveStats.bidFormatMode != "" {
				summary.BidFormatMode = liveStats.bidFormatMode
			}
			if liveStats.serviceTier != "" {
				summary.ServiceTier = liveStats.serviceTier
			}
			summary.TargetPages = liveStats.targetPages
			if liveStats.runningTasks > 0 {
				summary.Status = StatusGenerating
			}
		}
		items = append(items, summary)
	}

	var activeDocumentID string
	if activeID != uuid.Nil {
		activeDocumentID = activeID.String()
	}
	return &ListResult{
		Items:            items,
		ActiveDocumentID: activeDocumentID,
		CountsByType:     countsByType,
	}, nil
}

// Create 在当前项目内新建或克隆一份方案/文本（不设硬数量上限）。
func (s *Service) Create(ctx context.Context, tenantID, projectID, userID string, req CreateRequest) (*ActivateResult, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	existing, err := s.q.ListBidDocuments(ctx, tid, pid, "", "")
	if err != nil {
		return nil, err
	}

	docType := NormalizeDocType(req.DocType)
	mode := strings.TrimSpace(strings.ToLower(req.Mode))
	if mode != "clone" {
		mode = "blank"
	}
	activate := true
	if req.Activate != nil {
		activate = *req.Activate
	}
	copyContent := true
	if req.CopyContent != nil {
		copyContent = *req.CopyContent
	}

	var createdBy *uuid.UUID
	if uid, parseErr := uuid.Parse(strings.TrimSpace(userID)); parseErr == nil {
		createdBy = &uid
	}

	// 读取当前活跃文档，并在克隆/切换前先自动落盘，防止丢稿
	activeID := s.resolveActiveDocID(ctx, tid, pid, existing)
	if activeID != uuid.Nil {
		if saveErr := s.AutoSaveActiveDocument(ctx, tenantID, projectID, activeID); saveErr != nil {
			return nil, fmt.Errorf("新建方案前保存当前工作副本失败: %w", saveErr)
		}
	}

	var parentDocID *uuid.UUID
	var snapRaw json.RawMessage = json.RawMessage(`{}`)
	var extraRaw json.RawMessage = json.RawMessage(`{}`)
	var outlineProjectName, outlineProjectOverview string
	var outlineNodeCount, aiSectionCount, contentCount, totalWords, estimatedPages int32
	var step string

	bidFormatMode := NormalizeFormatMode(req.BidFormatMode)
	serviceTier := strings.TrimSpace(req.ServiceTier)

	targetPages := max(int32(0), req.TargetPages)

	if mode == "clone" {
		sourceIDStr := strings.TrimSpace(req.SourceDocID)
		if sourceIDStr == "" {
			sourceIDStr = activeID.String()
		}
		srcUUID, parseErr := uuid.Parse(sourceIDStr)
		if parseErr != nil {
			return nil, httpx.BadRequest("无效的源方案标识")
		}
		srcDoc, getErr := s.q.GetBidDocument(ctx, tid, pid, srcUUID)
		if errors.Is(getErr, pgx.ErrNoRows) {
			return nil, httpx.NotFound("源方案不存在或已被删除")
		}
		if getErr != nil {
			return nil, fmt.Errorf("读取源方案失败: %w", getErr)
		}

		parentDocID = &srcDoc.ID
		req.BidSectionID, req.BidSectionTitle = documentLot(srcDoc)
		if strings.TrimSpace(req.DocType) == "" {
			docType = srcDoc.DocType
		}
		if strings.TrimSpace(req.BidFormatMode) == "" {
			bidFormatMode = srcDoc.BidFormatMode
		}
		if strings.TrimSpace(req.ServiceTier) == "" && srcDoc.ServiceTier != "" {
			serviceTier = srcDoc.ServiceTier
		}
		if req.TargetPages <= 0 && srcDoc.TargetPages > 0 {
			targetPages = srcDoc.TargetPages
		}
		outlineProjectName = srcDoc.OutlineProjectName
		outlineProjectOverview = srcDoc.OutlineProjectOverview

		var srcSnap OutlineSnapshot
		if len(srcDoc.OutlineSnapshot) > 0 {
			_ = json.Unmarshal(srcDoc.OutlineSnapshot, &srcSnap)
		}
		srcSnap.Reviewed = nil
		if !copyContent {
			srcSnap.Audit = nil
			// 仅复制目录骨架，清空正文以便按新策略重新生成
			for i := range srcSnap.Nodes {
				srcSnap.Nodes[i].Content = ""
			}
			srcSnap.ContentSections = map[string]any{}
			if srcSnap.Tree != nil {
				clearOutlineTreeContent(srcSnap.Tree.Outline)
			}
		}
		srcSnap.TargetPages = targetPages
		if req.FocusPrompt != "" {
			srcSnap.Review.Focus = req.FocusPrompt
		}
		if encoded, mErr := json.Marshal(srcSnap); mErr == nil {
			snapRaw = encoded
		}

		outlineNodeCount, aiSectionCount, contentCount, totalWords = computeSnapshotCounts(srcSnap.Nodes)
		estimatedPages = EstimatePagesFromWords(int(totalWords))
		if contentCount > 0 {
			step = "content-edit"
		} else if outlineNodeCount > 0 {
			step = "outline-generation"
		} else {
			step = s.smartBlankStep(ctx, tid, pid, docType)
		}
	} else {
		step = s.smartBlankStep(ctx, tid, pid, docType)
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		typeLabel := ValidDocTypes[docType]
		if typeLabel == "" {
			typeLabel = "投标方案"
		}
		name = fmt.Sprintf("%s V%d", typeLabel, len(existing)+1)
	}
	if len([]rune(name)) > 100 {
		name = string([]rune(name)[:100])
	}

	strategyNote := strings.TrimSpace(req.StrategyNote)
	focusPrompt := strings.TrimSpace(req.FocusPrompt)
	if strategyNote == "" && focusPrompt != "" {
		strategyNote = textutil.Truncate(focusPrompt, 120)
	}

	docStatus := StatusDraft
	if contentCount > 0 {
		docStatus = StatusCandidate
	}

	if docType == DocTypeTechnicalPlan {
		current, e := s.tpSvc.LoadState(ctx, tenantID, projectID)
		if e != nil {
			return nil, e
		}
		f := current.ProjectFoundation
		if mode != "clone" && f.ScopeReady {
			req.BidSectionID, req.BidSectionTitle = f.SectionID, f.SectionTitle
		}
		if f.SectionID == req.BidSectionID && f.SectionTitle == req.BidSectionTitle {
			bidFormatMode, targetPages = f.ApplyFormat(bidFormatMode, targetPages)
		}
	}
	params := store.CreateBidDocumentParams{
		ProjectID:              pid,
		TenantID:               tid,
		Name:                   name,
		DocType:                docType,
		Status:                 docStatus,
		IsPrimary:              len(existing) == 0,
		ParentDocID:            parentDocID,
		BidSectionID:           strings.TrimSpace(req.BidSectionID),
		BidSectionTitle:        strings.TrimSpace(req.BidSectionTitle),
		StrategyNote:           strategyNote,
		FocusPrompt:            focusPrompt,
		BidFormatMode:          bidFormatMode,
		ServiceTier:            serviceTier,
		TargetPages:            targetPages,
		Step:                   step,
		OutlineNodeCount:       outlineNodeCount,
		AiSectionCount:         aiSectionCount,
		ContentCount:           contentCount,
		TotalWords:             totalWords,
		EstimatedPages:         estimatedPages,
		OutlineProjectName:     outlineProjectName,
		OutlineProjectOverview: outlineProjectOverview,
		Extra:                  extraRaw,
		OutlineSnapshot:        snapRaw,
		CreatedBy:              createdBy,
	}
	var created store.BidDocument
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		row, e := s.q.WithTx(tx).CreateBidDocument(ctx, params)
		if e != nil {
			return e
		}
		created = row
		if parentDocID == nil || !copyContent || docType != DocTypeTechnicalPlan {
			return nil
		}
		// Clone the editable chart data. Rendered assets are immutable and can be reused.
		_, e = tx.Exec(ctx, `INSERT INTO project_engineering_charts
          (tenant_id,project_id,document_id,chart_type,title,section_id,grayscale,spec_json,rendered_asset,created_at)
          SELECT tenant_id,project_id,$3,chart_type,title,section_id,grayscale,spec_json,rendered_asset,created_at
          FROM project_engineering_charts WHERE tenant_id=$1 AND project_id=$2 AND
          (document_id=$4 OR (document_id IS NULL AND $4=(SELECT active_document_id FROM technical_plan_meta WHERE tenant_id=$1 AND project_id=$2)))`, tid, pid, created.ID, *parentDocID)
		return e
	})
	if err != nil {
		return nil, fmt.Errorf("创建项目方案失败: %w", err)
	}

	// 可行性研究报告走独立的 feasibility_* 工作台，不覆盖技术标工作副本
	if docType == DocTypeFeasibilityReport {
		return &ActivateResult{
			Document:      toDocumentSummary(created, activeID),
			TargetSection: "feasibility-report",
		}, nil
	}

	if activate {
		return s.Activate(ctx, tenantID, projectID, created.ID.String())
	}

	return &ActivateResult{
		Document:      toDocumentSummary(created, activeID),
		TargetSection: "technical-plan",
	}, nil
}

// Activate 切换项目内当前编辑的方案/文本（自动保存原活跃方案快照，确保零丢稿）。
func (s *Service) Activate(ctx context.Context, tenantID, projectID, docID string) (*ActivateResult, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	did, err := uuid.Parse(strings.TrimSpace(docID))
	if err != nil {
		return nil, httpx.BadRequest("无效的方案标识")
	}

	targetDoc, err := s.q.GetBidDocument(ctx, tid, pid, did)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.NotFound("方案或文本不存在")
	}
	if err != nil {
		return nil, fmt.Errorf("读取方案失败: %w", err)
	}

	// 可行性研究报告直接跳转到专属工作台，不修改技术标工作副本
	if targetDoc.DocType == DocTypeFeasibilityReport {
		return &ActivateResult{
			Document:      toDocumentSummary(targetDoc, targetDoc.ID),
			TargetSection: "feasibility-report",
		}, nil
	}

	// 检查是否有运行中的后台正文/目录任务，避免切换时冲突
	if running, countErr := s.q.CountRunningTasksByProject(ctx, store.CountRunningTasksByProjectParams{
		ProjectID: pid,
		TenantID:  tid,
	}); countErr == nil && running > 0 {
		currentActive, _ := s.q.GetActiveDocumentID(ctx, tid, pid)
		if currentActive != nil && *currentActive != did {
			return nil, httpx.Conflict("TASK_RUNNING", "当前方案有后台生成任务正在运行，请先等待完成或暂停后再切换方案")
		}
	}

	// 1. 若切换到不同方案，先自动把上一个活跃方案的最新工作副本回写存档
	prevActive, _ := s.q.GetActiveDocumentID(ctx, tid, pid)
	if prevActive != nil && *prevActive != uuid.Nil && *prevActive != did {
		if saveErr := s.AutoSaveActiveDocument(ctx, tenantID, projectID, *prevActive); saveErr != nil {
			return nil, fmt.Errorf("切换方案前保存当前工作副本失败: %w", saveErr)
		}
	}

	// 若目标就是当前已加载的活跃文档，直接返回当前实时状态即可，避免重复覆写
	if prevActive != nil && *prevActive == did {
		state, loadErr := s.tpSvc.LoadState(ctx, tenantID, projectID)
		if loadErr != nil {
			return nil, loadErr
		}
		return &ActivateResult{
			Document:      toDocumentSummary(targetDoc, did),
			TargetSection: "technical-plan",
			State:         state,
		}, nil
	}

	// 2. 在事务中将目标方案还原到工作副本（保留项目级招标资料、评分办法和工程事实）
	var snap OutlineSnapshot
	if len(targetDoc.OutlineSnapshot) > 0 {
		_ = json.Unmarshal(targetDoc.OutlineSnapshot, &snap)
	}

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

		if _, err := tx.Exec(ctx, `UPDATE project_engineering_charts SET document_id=COALESCE((SELECT active_document_id FROM technical_plan_meta WHERE project_id=$1 AND tenant_id=$2),$3) WHERE project_id=$1 AND tenant_id=$2 AND document_id IS NULL`, pid, tid, did); err != nil {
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
			var contentMode, contentModeNote, ruleBasis, reqIDPg, reqTitlePg pgtype.Text
			if n.ContentMode != nil && *n.ContentMode != "" {
				contentMode = pgtype.Text{String: *n.ContentMode, Valid: true}
			}
			if n.ContentModeNote != nil && *n.ContentModeNote != "" {
				contentModeNote = pgtype.Text{String: *n.ContentModeNote, Valid: true}
			}
			if n.RuleBasis != nil && *n.RuleBasis != "" {
				ruleBasis = pgtype.Text{String: *n.RuleBasis, Valid: true}
			}
			if n.SourceRequirementID != "" {
				reqIDPg = pgtype.Text{String: n.SourceRequirementID, Valid: true}
			}
			if n.SourceRequirementTitle != "" {
				reqTitlePg = pgtype.Text{String: n.SourceRequirementTitle, Valid: true}
			}
			knowledgeRaw := []byte("[]")
			if len(n.KnowledgeItemIDs) > 0 {
				if encoded, mErr := json.Marshal(n.KnowledgeItemIDs); mErr == nil {
					knowledgeRaw = encoded
				}
			}
			externalID := n.ExternalID
			if externalID == "" {
				externalID = nodeUUID.String()
			}

			if _, err := tx.Exec(ctx, `
INSERT INTO technical_plan_outline_nodes (
    node_id, project_id, tenant_id, document_id, parent_node_id, sort_order, level,
    title, description, content_mode, content_mode_note, rule_basis,
    source_requirement_id, source_requirement_title, knowledge_item_ids, content, external_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`,
				nodeUUID, pid, tid, did, parentUUID, n.SortOrder, n.Level,
				n.Title, n.Description, contentMode, contentModeNote, ruleBasis,
				reqIDPg, reqTitlePg, knowledgeRaw, n.Content, externalID,
			); err != nil {
				return fmt.Errorf("还原目录节点 %q 失败: %w", n.Title, err)
			}

			if strings.TrimSpace(n.Content) != "" {
				hasContent = true
				if _, err := tx.Exec(ctx, `
INSERT INTO technical_plan_content_sections (node_id, project_id, tenant_id, document_id, status, error, updated_at)
VALUES ($1, $2, $3, $4, 'success', '', now())
ON CONFLICT (node_id) DO UPDATE SET document_id = EXCLUDED.document_id, status = 'success', error = '', updated_at = now()`,
					nodeUUID, pid, tid, did,
				); err != nil {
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

		// 项目共享数据留在 meta，方案口径随文稿快照恢复。
		extra := map[string]any{}
		if len(meta.Extra) > 0 {
			_ = json.Unmarshal(meta.Extra, &extra)
		}
		if extra == nil {
			extra = map[string]any{}
		}
		delete(extra, "globalFacts")
		delete(extra, "globalFactsTask")
		delete(extra, "globalFactsAdjustmentTask")
		delete(extra, "documentFoundation")
		delete(extra, "deliveryCheck")
		delete(extra, "contentGenerationOptions")
		if snap.Options != nil {
			extra["contentGenerationOptions"] = snap.Options
		}
		if snap.Config == nil && snap.Review.Focus == "" {
			snap.Review.Focus = targetDoc.FocusPrompt
		}
		extra["schemeReview"] = snap.Review
		if snap.SchemeFacts == nil && snap.SchemeFactsMode == "" && len(targetDoc.GlobalFactsOverride) > 0 {
			_ = json.Unmarshal(targetDoc.GlobalFactsOverride, &snap.SchemeFacts)
		}
		if len(snap.SchemeFacts) > 0 {
			extra["globalFacts"] = snap.SchemeFacts
		}
		if snap.FoundationReference != nil {
			extra["documentFoundation"] = snap.FoundationReference
		}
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
		} else {
			delete(extra, "appliedOutline")
		}
		delete(extra, "documentAdjustmentEnabled")
		delete(extra, "bidDocumentAdjustmentTask")
		delete(extra, "sectionAdjustmentTask")
		delete(extra, "resolvedConsistencyIssues")
		if hasContent {
			extra["contentGenerationTask"] = map[string]any{
				"task_id":      uuid.NewString(),
				"type":         "content-generation",
				"status":       "success",
				"progress":     100,
				"message":      fmt.Sprintf("已切换至方案：%s", targetDoc.Name),
				"completed_at": time.Now().UTC().Format(time.RFC3339),
			}
		} else {
			delete(extra, "contentGenerationTask")
		}
		if hasContent && len(snap.Audit) > 0 {
			extra["contentGenerationTask"].(map[string]any)["stats"] = map[string]any{"content": snap.Audit}
		}
		if hasContent && snap.Reviewed != nil {
			extra["resolvedConsistencyIssues"] = snap.Reviewed
		}
		// 写入当前激活文档元信息，供前端与 Agent 感知当前方案策略
		targetDoc.BidSectionID, targetDoc.BidSectionTitle = documentLot(targetDoc)
		extra["activeDocument"] = map[string]any{
			"id":      targetDoc.ID.String(),
			"name":    targetDoc.Name,
			"docType": targetDoc.DocType, "sectionId": targetDoc.BidSectionID, "sectionTitle": targetDoc.BidSectionTitle,
			"focusPrompt":  targetDoc.FocusPrompt,
			"strategyNote": targetDoc.StrategyNote,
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

		step := targetDoc.Step
		if step == "" {
			if hasContent {
				step = "content-edit"
			} else if len(sortedNodes) > 0 {
				step = "outline-generation"
			} else {
				step = s.smartBlankStep(ctx, tid, pid, targetDoc.DocType)
			}
		}

		if _, err := tx.Exec(ctx, `
UPDATE technical_plan_meta
SET active_document_id = $3,
    step = $4,
    outline_project_name = $5,
    outline_project_overview = $6,
    outline_word_control_snapshot = CASE WHEN $7::text = 'null' OR $7::text = '{}' THEN '{}'::jsonb ELSE $7::jsonb END,
    content_generation_runtime = $8::jsonb,
    extra = $9::jsonb,
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2`,
			tid, pid, did, step,
			firstNonEmpty(snap.OutlineProjectName, targetDoc.OutlineProjectName),
			firstNonEmpty(snap.OutlineProjectOverview, targetDoc.OutlineProjectOverview),
			string(wordControlRaw), runtimeRaw, extraRaw,
		); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
UPDATE technical_plan_generation_config
SET document_id = $3,
    service_tier = $4,
    bid_format_mode = CASE WHEN $5 <> '' THEN $5 ELSE bid_format_mode END,
    target_pages = $6,
    global_facts_mode = COALESCE(NULLIF($7, ''), 'omit'),
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2`,
			tid, pid, did, targetDoc.ServiceTier, NormalizeFormatMode(targetDoc.BidFormatMode), targetDoc.TargetPages, snap.SchemeFactsMode,
		); err != nil {
			return err
		}
		if err := restoreScheme(ctx, tx, targetDoc, snap); err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("切换项目方案失败: %w", err)
	}

	state, err := s.tpSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	return &ActivateResult{
		Document:      toDocumentSummary(targetDoc, did),
		TargetSection: "technical-plan",
		State:         state,
	}, nil
}

// Update 更新方案/文本元信息。
func (s *Service) Update(ctx context.Context, tenantID, projectID, docID string, req UpdateRequest) (*DocumentSummary, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	did, err := uuid.Parse(strings.TrimSpace(docID))
	if err != nil {
		return nil, httpx.BadRequest("无效的方案标识")
	}

	cur, err := s.q.GetBidDocument(ctx, tid, pid, did)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.NotFound("方案或文本不存在")
	}
	if err != nil {
		return nil, err
	}

	params := store.UpdateBidDocumentMetaParams{
		TenantID:        tid,
		ProjectID:       pid,
		DocumentID:      did,
		Name:            cur.Name,
		DocType:         cur.DocType,
		Status:          cur.Status,
		BidSectionID:    cur.BidSectionID,
		BidSectionTitle: cur.BidSectionTitle,
		StrategyNote:    cur.StrategyNote,
		FocusPrompt:     cur.FocusPrompt,
		BidFormatMode:   cur.BidFormatMode,
		ServiceTier:     cur.ServiceTier,
		TargetPages:     cur.TargetPages,
	}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return nil, httpx.BadRequest("方案名称不能为空")
		}
		if len([]rune(name)) > 100 {
			name = string([]rune(name)[:100])
		}
		params.Name = name
	}
	if req.DocType != nil {
		params.DocType = NormalizeDocType(*req.DocType)
	}
	if req.Status != nil {
		params.Status = NormalizeStatus(*req.Status)
	}
	if req.BidSectionID != nil {
		params.BidSectionID = strings.TrimSpace(*req.BidSectionID)
	}
	if req.BidSectionTitle != nil {
		params.BidSectionTitle = strings.TrimSpace(*req.BidSectionTitle)
	}
	if req.StrategyNote != nil {
		params.StrategyNote = strings.TrimSpace(*req.StrategyNote)
	}
	if req.FocusPrompt != nil {
		params.FocusPrompt = strings.TrimSpace(*req.FocusPrompt)
	}
	if req.BidFormatMode != nil {
		params.BidFormatMode = NormalizeFormatMode(*req.BidFormatMode)
	}
	if req.ServiceTier != nil {
		params.ServiceTier = strings.TrimSpace(*req.ServiceTier)
	}
	if req.TargetPages != nil {
		params.TargetPages = max(int32(0), *req.TargetPages)
	}

	if cur.DocType == DocTypeTechnicalPlan && params.Status == StatusFinal && cur.Status != StatusFinal {
		return nil, httpx.BadRequest("请在技术标的检查与交付页复核成品后定稿")
	}
	if cur.DocType == DocTypeTechnicalPlan && params.Status == StatusFinal && (params.BidFormatMode != cur.BidFormatMode || params.TargetPages != cur.TargetPages || params.StrategyNote != cur.StrategyNote) {
		params.Status = StatusCandidate
	}
	updated, err := s.q.UpdateBidDocumentMeta(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("更新方案失败: %w", err)
	}

	// 若修改的是当前活跃方案，同步版式与页数配置到当前工作副本
	activeID, _ := s.q.GetActiveDocumentID(ctx, tid, pid)
	if activeID != nil && *activeID == did && updated.DocType != DocTypeFeasibilityReport && (req.BidFormatMode != nil || req.TargetPages != nil || req.ServiceTier != nil) {
		_, _ = s.pool.Exec(ctx, `
UPDATE technical_plan_generation_config
SET bid_format_mode = COALESCE($3,bid_format_mode),
    service_tier = COALESCE($4,service_tier),
    target_pages = COALESCE($5,target_pages),
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2`,
			tid, pid, req.BidFormatMode, req.ServiceTier, req.TargetPages,
		)
	}

	var activeUUID uuid.UUID
	if activeID != nil {
		activeUUID = *activeID
	}
	sum := toDocumentSummary(updated, activeUUID)
	return &sum, nil
}

// SetPrimary 将指定方案设为主投标版本。
func (s *Service) SetPrimary(ctx context.Context, tenantID, projectID, docID string) (*DocumentSummary, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	did, err := uuid.Parse(strings.TrimSpace(docID))
	if err != nil {
		return nil, httpx.BadRequest("无效的方案标识")
	}
	if err := s.q.SetPrimaryBidDocument(ctx, tid, pid, did); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.NotFound("方案不存在")
		}
		return nil, err
	}
	doc, err := s.q.GetBidDocument(ctx, tid, pid, did)
	if err != nil {
		return nil, err
	}
	activeID, _ := s.q.GetActiveDocumentID(ctx, tid, pid)
	var activeUUID uuid.UUID
	if activeID != nil {
		activeUUID = *activeID
	}
	sum := toDocumentSummary(doc, activeUUID)
	return &sum, nil
}

// Delete 软删除指定方案/文本（至少保留 1 份，避免项目无主）。
func (s *Service) Delete(ctx context.Context, tenantID, projectID, docID string) error {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return err
	}
	did, err := uuid.Parse(strings.TrimSpace(docID))
	if err != nil {
		return httpx.BadRequest("无效的方案标识")
	}

	allRows, err := s.q.ListBidDocumentSummaries(ctx, tid, pid, "", "")
	if err != nil {
		return err
	}
	if len(allRows) <= 1 {
		return httpx.BadRequest("项目内至少需要保留 1 份方案或文本；如需删除整个工程请前往「全部工程项目」删除")
	}

	var target *store.BidDocument
	var fallback *store.BidDocument
	for i := range allRows {
		if allRows[i].ID == did {
			target = &allRows[i]
		} else if fallback == nil {
			fallback = &allRows[i]
		}
	}
	if target == nil {
		return httpx.NotFound("方案或文本不存在")
	}

	// 若删除的是当前活跃文档，先切换到另一份非可研文档（若有）
	activeID, _ := s.q.GetActiveDocumentID(ctx, tid, pid)
	if activeID != nil && *activeID == did {
		var nextTech *store.BidDocument
		for i := range allRows {
			if allRows[i].ID != did && allRows[i].DocType != DocTypeFeasibilityReport {
				nextTech = &allRows[i]
				break
			}
		}
		if nextTech != nil {
			if _, actErr := s.Activate(ctx, tenantID, projectID, nextTech.ID.String()); actErr != nil {
				s.log.Warn("删除活跃方案前切换备选方案失败", slog.String("error", actErr.Error()))
			}
		} else {
			_ = s.q.SetActiveDocumentID(ctx, tid, pid, nil)
		}
	}

	deleted, err := s.q.SoftDeleteBidDocument(ctx, tid, pid, did)
	if err != nil {
		return fmt.Errorf("删除方案失败: %w", err)
	}
	if !deleted {
		return httpx.NotFound("方案或文本不存在")
	}

	// 若删的是主方案，自动把下一份提升为主方案
	if target.IsPrimary && fallback != nil {
		_ = s.q.SetPrimaryBidDocument(ctx, tid, pid, fallback.ID)
	}

	// 同步清理旧 bid_plan_variants 中同 ID 的记录（若存在）
	_, _ = s.q.DeleteBidPlanVariant(ctx, tid, pid, did)
	return nil
}

// AutoSaveActiveDocument 将当前工作副本的最新目录、正文、配置与统计写回 bid_documents。
func (s *Service) AutoSaveActiveDocument(ctx context.Context, tenantID, projectID string, docID uuid.UUID) error {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return err
	}
	doc, err := s.q.GetBidDocument(ctx, tid, pid, docID)
	if err != nil {
		return err
	}
	if doc.DocType == DocTypeFeasibilityReport {
		return nil
	}

	meta, err := s.q.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{ProjectID: pid, TenantID: tid})
	if err != nil {
		return err
	}
	cfg, err := s.q.EnsureGenerationConfig(ctx, store.EnsureGenerationConfigParams{ProjectID: pid, TenantID: tid})
	if err != nil {
		return err
	}
	nodes, err := s.q.ListOutlineNodes(ctx, store.ListOutlineNodesParams{ProjectID: pid, TenantID: tid})
	if err != nil {
		return err
	}
	state, err := s.tpSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return err
	}

	snap, totalWords := buildSnapshotFromLive(meta, cfg, nodes, state)
	outlineNodeCount, aiSectionCount, contentCount, _ := computeSnapshotCounts(snap.Nodes)
	estimatedPages := EstimatePagesFromWords(totalWords)
	consSum := extractConsistencySummary(state)

	snapRaw, _ := json.Marshal(snap)
	consRaw, _ := json.Marshal(consSum)

	nextStatus := doc.Status
	if nextStatus == StatusFinal && doc.DocType == DocTypeTechnicalPlan {
		if check, e := s.tpSvc.ReviewDelivery(ctx, tenantID, projectID, docID.String(), service.DeliveryConfirmation{}); e == nil && check.Stale {
			nextStatus = StatusCandidate
		}
	}
	if contentCount > 0 && nextStatus == StatusDraft {
		nextStatus = StatusCandidate
	}

	return s.q.UpdateBidDocumentSnapshot(ctx, store.UpdateBidDocumentSnapshotParams{
		TenantID:                   tid,
		ProjectID:                  pid,
		DocumentID:                 docID,
		Step:                       firstNonEmpty(meta.Step, doc.Step),
		Status:                     nextStatus,
		BidFormatMode:              NormalizeFormatMode(state.BidFormatMode),
		ServiceTier:                cfg.ServiceTier,
		TargetPages:                state.TargetPages,
		OutlineNodeCount:           outlineNodeCount,
		AiSectionCount:             aiSectionCount,
		ContentCount:               contentCount,
		TotalWords:                 int32(totalWords),
		EstimatedPages:             estimatedPages,
		ConsistencySummary:         consRaw,
		OutlineProjectName:         meta.OutlineProjectName,
		OutlineProjectOverview:     meta.OutlineProjectOverview,
		OutlineWordControlSnapshot: meta.OutlineWordControlSnapshot,
		ContentGenerationRuntime:   meta.ContentGenerationRuntime,
		OutlineSnapshot:            snapRaw,
	})
}

// --- 内部辅助函数 ---

func (s *Service) resolveProject(ctx context.Context, tenantID, projectID string) (uuid.UUID, uuid.UUID, error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return uuid.Nil, uuid.Nil, httpx.Unauthorized("租户标识非法")
	}
	pid, err := uuid.Parse(strings.TrimSpace(projectID))
	if err != nil {
		return uuid.Nil, uuid.Nil, httpx.BadRequest("项目标识非法")
	}
	if _, err := s.q.GetProject(ctx, store.GetProjectParams{ID: pid, TenantID: tid}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, uuid.Nil, httpx.NotFound("项目不存在")
		}
		return uuid.Nil, uuid.Nil, err
	}
	return tid, pid, nil
}

func (s *Service) resolveActiveDocID(ctx context.Context, tid, pid uuid.UUID, rows []store.BidDocument) uuid.UUID {
	if activeID, err := s.q.GetActiveDocumentID(ctx, tid, pid); err == nil && activeID != nil && *activeID != uuid.Nil {
		for _, r := range rows {
			if r.ID == *activeID {
				return *activeID
			}
		}
	}
	for _, r := range rows {
		if r.IsPrimary && r.DocType != DocTypeFeasibilityReport {
			_ = s.q.SetActiveDocumentID(ctx, tid, pid, &r.ID)
			return r.ID
		}
	}
	for _, r := range rows {
		if r.DocType != DocTypeFeasibilityReport {
			_ = s.q.SetActiveDocumentID(ctx, tid, pid, &r.ID)
			return r.ID
		}
	}
	return uuid.Nil
}

func (s *Service) smartBlankStep(_ context.Context, _, _ uuid.UUID, docType string) string {
	if docType == DocTypeFeasibilityReport {
		return "materials"
	}
	return "outline-generation"
}

type liveTPStats struct {
	step                     string
	outlineNodeCount         int
	aiSectionCount           int
	contentCount             int
	totalWords               int
	hasExportedWord          bool
	consistencyIssueCount    int
	consistencyHighRiskCount int
	runningTasks             int
	bidFormatMode            string
	serviceTier              string
	targetPages              int32
}

func (s *Service) readLiveTechnicalPlanStats(ctx context.Context, tid, pid uuid.UUID) *liveTPStats {
	meta, err := s.q.GetTechnicalPlanMeta(ctx, store.GetTechnicalPlanMetaParams{ProjectID: pid, TenantID: tid})
	if err != nil {
		return nil
	}
	st := &liveTPStats{
		step: firstNonEmpty(meta.Step, "document-analysis"),
	}
	if cfg, cfgErr := s.q.GetGenerationConfig(ctx, store.GetGenerationConfigParams{ProjectID: pid, TenantID: tid}); cfgErr == nil {
		st.bidFormatMode = NormalizeFormatMode(cfg.BidFormatMode)
		st.serviceTier = cfg.ServiceTier
		st.targetPages = cfg.TargetPages
	}

	var extraMap map[string]any
	if len(meta.Extra) > 0 {
		_ = json.Unmarshal(meta.Extra, &extraMap)
	}
	var runtimeSectionWords map[string]float64
	if len(meta.ContentGenerationRuntime) > 0 {
		var rt struct {
			SectionWords map[string]float64 `json:"section_words"`
		}
		if json.Unmarshal(meta.ContentGenerationRuntime, &rt) == nil && len(rt.SectionWords) > 0 {
			runtimeSectionWords = rt.SectionWords
		}
	}

	if nodes, nErr := s.q.ListOutlineNodeProgressStats(ctx, tid, pid, len(runtimeSectionWords) == 0); nErr == nil {
		st.outlineNodeCount = len(nodes)
		hasChildren := make(map[uuid.UUID]bool, len(nodes))
		for _, n := range nodes {
			if n.ParentNodeID != nil {
				hasChildren[*n.ParentNodeID] = true
			}
		}
		sectionStatus := make(map[uuid.UUID]string)
		if secs, secErr := s.q.ListContentSections(ctx, store.ListContentSectionsParams{ProjectID: pid, TenantID: tid}); secErr == nil {
			for _, sec := range secs {
				sectionStatus[sec.NodeID] = sec.Status
			}
		}
		extraSections, _ := extraMap["contentGenerationSections"].(map[string]any)

		nodeWords := 0
		for _, n := range nodes {
			if hasChildren[n.NodeID] {
				continue
			}
			mode := strings.TrimSpace(n.ContentMode)
			if mode != "" && mode != "ai-generate" && mode != "technical" {
				continue
			}
			st.aiSectionCount++
			completed := n.HasContent || sectionStatus[n.NodeID] == "success"
			if !completed && extraSections != nil {
				for _, cand := range []string{n.ExternalID, n.NodeID.String()} {
					if cand == "" {
						continue
					}
					if rawSec, ok := extraSections[cand].(map[string]any); ok {
						if statusStr, _ := rawSec["status"].(string); statusStr == "success" {
							completed = true
							break
						}
						if contentStr, _ := rawSec["content"].(string); strings.TrimSpace(contentStr) != "" {
							completed = true
							break
						}
					}
				}
			}
			if completed {
				st.contentCount++
			}
			if len(runtimeSectionWords) == 0 && n.Content != "" {
				nodeWords += textutil.CountReadableWords(readableTextFromBody(n.Content))
			}
		}
		if len(runtimeSectionWords) > 0 {
			sum := 0
			for _, w := range runtimeSectionWords {
				if w > 0 {
					sum += int(w)
				}
			}
			st.totalWords = sum
		} else {
			st.totalWords = nodeWords
		}
	}

	if extraMap != nil {
		resolvedMap, _ := extraMap["resolvedConsistencyIssues"].(map[string]any)
		if contentTask, ok := extraMap["contentGenerationTask"].(map[string]any); ok {
			if stats, ok := contentTask["stats"].(map[string]any); ok {
				if cStats, ok := stats["content"].(map[string]any); ok {
					if st.totalWords == 0 {
						if cw, ok := cStats["current_words"].(float64); ok && cw > 0 {
							st.totalWords = int(cw)
						}
					}
					if details, ok := cStats["consistency_issue_details"].([]any); ok {
						for idx, raw := range details {
							im, ok := raw.(map[string]any)
							if !ok {
								continue
							}
							sev, _ := im["severity"].(string)
							subj, _ := im["subject"].(string)
							key := fmt.Sprintf("%s-%s-%d", sev, subj, idx)
							if resolvedMap != nil {
								if service.ClosedConsistencyRecord(resolvedMap[key]) {
									continue
								}
							}
							st.consistencyIssueCount++
							if sev == "high" {
								st.consistencyHighRiskCount++
							}
						}
					}
				}
			}
		}
	}

	pidCopy := pid
	if assets, aErr := s.q.ListAssetsByProject(ctx, store.ListAssetsByProjectParams{
		TenantID:  tid,
		ProjectID: &pidCopy,
		Kind:      "export",
		OffsetVal: 0,
		LimitVal:  1,
	}); aErr == nil && len(assets) > 0 {
		st.hasExportedWord = true
	}

	if running, rErr := s.q.CountRunningTasksByProject(ctx, store.CountRunningTasksByProjectParams{
		ProjectID: pid,
		TenantID:  tid,
	}); rErr == nil {
		st.runningTasks = int(running)
	}
	return st
}

type feasLiveStats struct {
	step         string
	nodeCount    int
	leafCount    int
	contentCount int
	totalWords   int
}

func (s *Service) readFeasibilityLiveStats(ctx context.Context, tid, pid uuid.UUID) *feasLiveStats {
	var step string
	var outlineRaw []byte
	err := s.pool.QueryRow(ctx, `
SELECT step, outline_data FROM feasibility_reports
WHERE tenant_id = $1 AND project_id = $2`, tid, pid).Scan(&step, &outlineRaw)
	if err != nil {
		return nil
	}
	out := &feasLiveStats{step: firstNonEmpty(step, "materials")}
	if len(outlineRaw) > 0 {
		var wrapper struct {
			Outline []map[string]any `json:"outline"`
		}
		if json.Unmarshal(outlineRaw, &wrapper) == nil {
			var walk func(items []map[string]any)
			walk = func(items []map[string]any) {
				for _, item := range items {
					out.nodeCount++
					childrenRaw, _ := item["children"].([]any)
					if len(childrenRaw) > 0 {
						children := make([]map[string]any, 0, len(childrenRaw))
						for _, c := range childrenRaw {
							if cm, ok := c.(map[string]any); ok {
								children = append(children, cm)
							}
						}
						walk(children)
					} else {
						out.leafCount++
						if c, _ := item["content"].(string); strings.TrimSpace(c) != "" {
							out.contentCount++
							out.totalWords += textutil.CountReadableWords(c)
						}
					}
				}
			}
			walk(wrapper.Outline)
		}
	}
	return out
}

func documentLot(doc store.BidDocument) (string, string) {
	if doc.BidSectionID == "" && doc.DocType == DocTypeTechnicalPlan {
		var legacy struct {
			Reference *service.FoundationReference `json:"foundationReference"`
		}
		if json.Unmarshal(doc.OutlineSnapshot, &legacy) == nil && legacy.Reference != nil {
			return legacy.Reference.SectionID, legacy.Reference.SectionTitle
		}
	}
	return doc.BidSectionID, doc.BidSectionTitle
}

func toDocumentSummary(row store.BidDocument, activeID uuid.UUID) DocumentSummary {
	row.BidSectionID, row.BidSectionTitle = documentLot(row)
	var cons ConsistencySummary
	if len(row.ConsistencySummary) > 0 {
		_ = json.Unmarshal(row.ConsistencySummary, &cons)
	}
	parentID := ""
	if row.ParentDocID != nil {
		parentID = row.ParentDocID.String()
	}
	assetID := ""
	if row.LatestDocxAssetID != nil {
		assetID = row.LatestDocxAssetID.String()
	}
	typeLabel := ValidDocTypes[row.DocType]
	if typeLabel == "" {
		typeLabel = "技术标"
	}
	return DocumentSummary{
		ID:                       row.ID.String(),
		ProjectID:                row.ProjectID.String(),
		Name:                     row.Name,
		DocType:                  row.DocType,
		DocTypeLabel:             typeLabel,
		Status:                   row.Status,
		IsPrimary:                row.IsPrimary,
		IsActive:                 row.ID == activeID,
		ParentDocID:              parentID,
		BidSectionID:             row.BidSectionID,
		BidSectionTitle:          row.BidSectionTitle,
		StrategyNote:             row.StrategyNote,
		FocusPrompt:              row.FocusPrompt,
		BidFormatMode:            NormalizeFormatMode(row.BidFormatMode),
		ServiceTier:              row.ServiceTier,
		TargetPages:              row.TargetPages,
		Step:                     row.Step,
		OutlineNodeCount:         int(row.OutlineNodeCount),
		AiSectionCount:           int(row.AiSectionCount),
		ContentCount:             int(row.ContentCount),
		TotalWords:               int(row.TotalWords),
		EstimatedPages:           int(row.EstimatedPages),
		HasExportedWord:          assetID != "",
		LatestDocxAssetID:        assetID,
		ConsistencySummary:       cons,
		ConsistencyIssueCount:    cons.Total,
		ConsistencyHighRiskCount: cons.High,
		LatestScore:              row.LatestScore,
		CreatedAt:                row.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:                row.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func buildSnapshotFromLive(
	meta store.TechnicalPlanMetum,
	cfg store.TechnicalPlanGenerationConfig,
	nodes []store.TechnicalPlanOutlineNode,
	state *service.PlanState,
) (OutlineSnapshot, int) {
	snapNodes := make([]SnapshotNode, 0, len(nodes))
	totalWords := 0
	for _, n := range nodes {
		var parentID *string
		if n.ParentNodeID != nil {
			s := n.ParentNodeID.String()
			parentID = &s
		}
		var cm, cmNote, rb *string
		if n.ContentMode.Valid && n.ContentMode.String != "" {
			v := n.ContentMode.String
			cm = &v
		}
		if n.ContentModeNote.Valid && n.ContentModeNote.String != "" {
			v := n.ContentModeNote.String
			cmNote = &v
		}
		if n.RuleBasis.Valid && n.RuleBasis.String != "" {
			v := n.RuleBasis.String
			rb = &v
		}
		var kIDs []string
		if len(n.KnowledgeItemIds) > 0 && string(n.KnowledgeItemIds) != "null" {
			_ = json.Unmarshal(n.KnowledgeItemIds, &kIDs)
		}
		if strings.TrimSpace(n.Content) != "" {
			totalWords += textutil.CountReadableWords(readableTextFromBody(n.Content))
		}
		snapNodes = append(snapNodes, SnapshotNode{
			NodeID:                 n.NodeID.String(),
			ExternalID:             n.ExternalID,
			ParentNodeID:           parentID,
			SortOrder:              n.SortOrder,
			Level:                  n.Level,
			Title:                  n.Title,
			Description:            n.Description,
			ContentMode:            cm,
			ContentModeNote:        cmNote,
			RuleBasis:              rb,
			SourceRequirementID:    n.SourceRequirementID.String,
			SourceRequirementTitle: n.SourceRequirementTitle.String,
			KnowledgeItemIDs:       kIDs,
			Content:                n.Content,
		})
	}

	var appliedOutline json.RawMessage
	if len(meta.Extra) > 0 {
		var extra map[string]json.RawMessage
		if json.Unmarshal(meta.Extra, &extra) == nil {
			appliedOutline = extra["appliedOutline"]
		}
	}
	var audit, reviewed map[string]any
	var sections map[string]any
	var wordControl map[string]any
	var tree *service.OutlineData
	var schemeFacts []any
	var schemeFactsMode string
	var reference *service.FoundationReference
	var review service.SchemeReview
	var options map[string]any
	if state != nil {
		schemeFacts = state.GlobalFacts
		schemeFactsMode = state.GlobalFactsMode
		if state.DocumentFoundation.Revision != "" {
			reference = &state.DocumentFoundation
		}
		sections = state.ContentGenerationSections
		reviewed = state.ResolvedConsistencyIssues
		stats, _ := state.ContentGenerationTask["stats"].(map[string]any)
		details, _ := stats["content"].(map[string]any)
		audit = map[string]any{}
		for key, value := range details {
			if strings.HasPrefix(key, "consistency_") {
				audit[key] = value
			}
		}
		review = state.SchemeReview
		options = state.ContentGenerationOptions
		wordControl = state.OutlineWordControlSnapshot
		tree = state.OutlineData
	}

	return OutlineSnapshot{
		Config: &cfg, Options: options, Knowledge: meta.ReferenceKnowledgeDocumentIds, Review: review,
		OutlineProjectName:     meta.OutlineProjectName,
		OutlineProjectOverview: meta.OutlineProjectOverview,
		TargetPages:            cfg.TargetPages,
		WordControl:            wordControl,
		Nodes:                  snapNodes,
		Tree:                   tree,
		ContentSections:        sections, Audit: audit, Reviewed: reviewed,
		AppliedOutline:      appliedOutline,
		SchemeFacts:         schemeFacts,
		SchemeFactsMode:     schemeFactsMode,
		FoundationReference: reference,
	}, totalWords
}

func computeSnapshotCounts(nodes []SnapshotNode) (totalNodes, aiSections, completedSections, totalWords int32) {
	totalNodes = int32(len(nodes))
	hasChild := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if n.ParentNodeID != nil && *n.ParentNodeID != "" {
			hasChild[*n.ParentNodeID] = true
		}
	}
	for _, n := range nodes {
		if hasChild[n.NodeID] {
			continue
		}
		mode := ""
		if n.ContentMode != nil {
			mode = strings.TrimSpace(*n.ContentMode)
		}
		if mode != "" && mode != "ai-generate" && mode != "technical" {
			continue
		}
		aiSections++
		if strings.TrimSpace(n.Content) != "" {
			completedSections++
			totalWords += int32(textutil.CountReadableWords(readableTextFromBody(n.Content)))
		}
	}
	return
}

func clearOutlineTreeContent(items []service.OutlineItem) {
	for i := range items {
		items[i].Content = ""
		if len(items[i].Children) > 0 {
			clearOutlineTreeContent(items[i].Children)
		}
	}
}

func extractConsistencySummary(state *service.PlanState) ConsistencySummary {
	var out ConsistencySummary
	if state == nil || state.ContentGenerationTask == nil {
		return out
	}
	stats, _ := state.ContentGenerationTask["stats"].(map[string]any)
	cStats, _ := stats["content"].(map[string]any)
	details, _ := cStats["consistency_issue_details"].([]any)
	for idx, raw := range details {
		im, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if service.ClosedConsistencyRecord(state.ResolvedConsistencyIssues[fmt.Sprintf("%s-%s-%d", im["severity"], im["subject"], idx)]) {
			continue
		}
		out.Total++
		switch strings.ToLower(fmt.Sprint(im["severity"])) {
		case "high":
			out.High++
		case "medium":
			out.Medium++
		default:
			out.Low++
		}
	}
	return out
}

func readableTextFromBody(body string) string {
	if decoded, marked, err := openxml.DecodeRestrictedBody(body); marked && err == nil {
		return decoded.Text
	}
	return body
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
