package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/agent/outline"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/businesstemplate"
	"milobid-web/internal/service/textutil"
	"milobid-web/internal/store"
)

// 本文件实现「分析产物 → meta 状态」的回写。
//
// 背景：
//
//	bidanalysis runner 把产物提交进 artifact 资产库
//	（items/*.md、items/*.json、summary.json），
//	但 technical_plan_meta 里的 bid_analysis_tasks 一直是空的，
//	前端读不到任何分析结果，页面上永远显示"未分析"。
//
// 职责：
//
//	任务完成后把资产库里的产物读出来，映射成前端认识的
//	bidAnalysisTasks 结构，写进 meta.extra。这样刷新页面也能看到。

// analysisItemLabel 是各分析项的显示名。
//
// 前端按 id 取值，label 只用于展示。
// 键名必须与 agent 实际产出的文件名一致（已核对）。
var analysisItemLabel = map[string]string{
	"projectInfo":                    "项目信息",
	"partAInfo":                      "甲方信息",
	"agentInfo":                      "代理机构信息",
	"keyInfo":                        "关键信息",
	"marginInfo":                     "保证金信息",
	"projectBackground":              "项目背景",
	"scopeOfWork":                    "工作范围",
	"technicalRequirements":          "技术需求",
	"qualificationRequirements":      "资质要求",
	"qualificationReview":            "资格性审查",
	"complianceCheck":                "符合性检查",
	"contractTerms":                  "合同条款",
	"scoringCriteria":                "评分标准",
	"invalidBidAndRejectionItems":    "无效投标与废标项",
	"responseFileRequirements":       "响应文件编制要求",
	"deliveryAndServiceRequirements": "交付与服务要求",
	"procurementList":                "采购清单",
	"openBid":                        "开标要求",
	"evaluationBid":                  "评标要求",
	"signingProcess":                 "合同授予与签订",
	"terminationCondition":           "合同解除和终止",
}

// 前端期望的 ID 与 agent 实际产出的文件名不是一一对应，
// 这里有别名关系的做显式映射（左=前端 ID，右=agent 产出名）。
//
// 不映射的话，前端 BidAnalysisPage 会认为这些项「待解析」，
// 明明数据已经在库里了，界面却显示没解析。
var analysisAlias = map[string]string{
	"projectOverview":  "projectBackground",           // 项目概述 ← 项目背景
	"techRequirements": "technicalRequirements",       // 技术评分要求 ← 技术需求
	"businessScoring":  "scoringCriteria",             // 商务评分要求 ← 评分标准
	"discardedBids":    "invalidBidAndRejectionItems", // 废标项 ← 无效投标与废标项
}

// 顶层冗余字段：把某几项单独提一份到 meta 顶层，
// 方便不遍历 bidAnalysisTasks 的地方直接读。
// key = meta 顶层字段名，value = agent 产出文件名
var topLevelFieldSource = map[string]string{
	"projectOverview":  "projectBackground",
	"techRequirements": "technicalRequirements",
	"projectInfo":      "projectInfo",
}

// AnalysisItemResult 是一个分析项的结果。
type AnalysisItemResult struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Status  string `json:"status"`
	Content string `json:"content"`
	Error   string `json:"error,omitempty"`
}

// SyncBidAnalysisFromArtifacts 把任务产物回写进 meta。
//
// 调用时机：分析任务完成（成功或失败）后。
// 失败任务也回写 —— 部分产物仍有价值，而且前端能看到哪个环节出错。
func (s *TechnicalPlanService) SyncBidAnalysisFromArtifacts(
	ctx context.Context,
	tenantID, projectID, taskID string,
	artifacts *artifact.Service,
	log *slog.Logger,
) (int, error) {
	return s.syncBidAnalysisFromArtifacts(ctx, tenantID, projectID, taskID, artifacts, log, time.Now(), false)
}

func (s *TechnicalPlanService) syncBidAnalysisFromArtifacts(
	ctx context.Context,
	tenantID, projectID, taskID string,
	artifacts *artifact.Service,
	log *slog.Logger,
	completedAt time.Time,
	onlyCurrent bool,
) (int, error) {
	if artifacts == nil {
		return 0, fmt.Errorf("缺少资产服务")
	}

	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return 0, err
	}

	assets, err := artifacts.ListByTask(ctx, tenantID, taskID)
	if err != nil {
		return 0, fmt.Errorf("读取任务产物失败: %w", err)
	}

	// 只处理本次任务的产物
	items := make(map[string]*AnalysisItemResult, len(assets))
	var summaryContent string

	for _, a := range assets {
		name := a.Name
		if !strings.HasPrefix(name, "items/") && name != "summary.json" {
			continue
		}

		content, readErr := readAssetContent(ctx, artifacts, tenantID, a.ID)
		if readErr != nil {
			log.Warn("读取产物失败", slog.String("name", name), slog.String("error", readErr.Error()))
			continue
		}

		if name == "summary.json" {
			summaryContent = content
			continue
		}

		// items/xxx.md 或 items/xxx.json → id = xxx
		base := strings.TrimPrefix(name, "items/")
		id := strings.TrimSuffix(base, path.Ext(base))
		if id == "" {
			continue
		}

		label := analysisItemLabel[id]
		if label == "" {
			label = id
		}

		items[id] = &AnalysisItemResult{
			ID:      id,
			Label:   label,
			Status:  "success",
			Content: content,
		}
	}

	if len(items) == 0 {
		return 0, nil
	}

	// 写进 meta.extra
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	queries := s.q.WithTx(tx)
	meta, err := queries.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{
		ProjectID: pid, TenantID: tid,
	})
	if err != nil {
		return 0, fmt.Errorf("读取技术方案状态失败: %w", err)
	}

	extra := map[string]any{}
	if len(meta.Extra) > 0 {
		_ = json.Unmarshal(meta.Extra, &extra)
	}
	if extra == nil {
		extra = map[string]any{}
	}
	prev, _ := extra["bidAnalysisTask"].(map[string]any)
	if onlyCurrent && (prev["task_id"] != taskID || (prev["status"] != "running" && prev["error"] != bidAnalysisInterruptedMessage)) {
		return 0, nil
	}

	// 保留已有条目，只用新结果覆盖同 id 的（支持增量重跑）
	existing, _ := extra["bidAnalysisTasks"].(map[string]any)
	if existing == nil {
		existing = map[string]any{}
	}
	for id, item := range items {
		existing[id] = item
	}

	// 按前端期望的 ID 补一份别名，避免界面显示「待解析」
	for frontID, agentID := range analysisAlias {
		if src, ok := items[agentID]; ok {
			existing[frontID] = &AnalysisItemResult{
				ID:      frontID,
				Label:   analysisItemLabel[agentID],
				Status:  src.Status,
				Content: src.Content,
			}
		}
	}
	// 本次任务已结束，把未产出结果的 running/pending 项回落为 idle，避免界面残留「解析中」。
	for id, rawItem := range existing {
		m, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		st, _ := m["status"].(string)
		if st == "running" || st == "pending" {
			m["status"] = "idle"
			existing[id] = m
		}
	}
	extra["bidAnalysisTasks"] = existing
	extra["bidAnalysisProgress"] = 100
	task := map[string]any{
		"task_id":      taskID,
		"type":         "bid-analysis",
		"status":       "success",
		"progress":     100,
		"message":      "招标文件解析完成",
		"completed_at": completedAt.UTC().Format(time.RFC3339),
	}
	if prev["task_id"] == taskID && prev["started_at"] != nil {
		task["started_at"] = prev["started_at"]
	}
	extra["bidAnalysisTask"] = task

	// 顶层冗余字段：value 是 agent 产出的文件名，直接在 items 里找
	for dst, src := range topLevelFieldSource {
		if m, ok := items[src]; ok && m.Content != "" {
			extra[dst] = m.Content
		}
	}

	if summaryContent != "" {
		extra["bidAnalysisSummary"] = summaryContent
	}

	raw, _ := json.Marshal(extra)
	if err := queries.UpdateTechnicalPlanExtra(ctx, store.UpdateTechnicalPlanExtraParams{
		TenantID: tid, ProjectID: pid, Extra: raw,
	}); err != nil {
		return 0, fmt.Errorf("保存分析结果失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}

	log.Info("分析结果已回写",
		slog.String("task_id", taskID),
		slog.Int("items", len(items)),
	)

	return len(items), nil
}

// readAssetContent 读取资产内容为字符串。
func readAssetContent(ctx context.Context, artifacts *artifact.Service, tenantID, assetID string) (string, error) {
	rc, _, err := artifacts.GetByID(ctx, tenantID, assetID)
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()

	data, err := io.ReadAll(io.LimitReader(rc, 4<<20))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// SyncOutlineFromArtifacts 把目录产物（outline.json）写进节点表。
//
// 和 bid-analysis 同样的坑：runner 只把产物提交进资产库，
// technical_plan_outline_nodes 一直是空的，前端目录页拿不到东西。
func (s *TechnicalPlanService) SyncOutlineFromArtifacts(
	ctx context.Context,
	tenantID, projectID, taskID string,
	artifacts *artifact.Service,
	log *slog.Logger,
) (int, error) {
	if artifacts == nil {
		return 0, fmt.Errorf("缺少资产服务")
	}

	assets, err := artifacts.ListByTask(ctx, tenantID, taskID)
	if err != nil {
		return 0, fmt.Errorf("读取目录产物失败: %w", err)
	}

	var outlineJSON string
	for _, a := range assets {
		if a.Scope.ProjectID == projectID && a.Name == "outline.json" {
			content, readErr := readAssetContent(ctx, artifacts, tenantID, a.ID)
			if readErr != nil {
				return 0, fmt.Errorf("读取目录内容失败: %w", readErr)
			}
			outlineJSON = content
			break
		}
	}

	if outlineJSON == "" {
		return 0, fmt.Errorf("未找到 outline.json")
	}

	// 结构：{"outline": [{title, description, content_mode, children}]}
	var payload struct {
		Outline []map[string]any `json:"outline"`
	}
	if err := json.Unmarshal([]byte(outlineJSON), &payload); err != nil {
		return 0, fmt.Errorf("目录格式异常: %w", err)
	}
	if len(payload.Outline) == 0 {
		return 0, fmt.Errorf("目录为空")
	}

	// 转成 outline.Node 树
	items := make([]any, 0, len(payload.Outline))
	for _, m := range payload.Outline {
		items = append(items, m)
	}
	nodes := buildOutlineNodesFromMap(items)
	if len(nodes) == 0 {
		return 0, fmt.Errorf("目录节点解析失败")
	}

	var name struct {
		ProjectName string `json:"project_name"`
	}
	_ = json.Unmarshal([]byte(outlineJSON), &name)
	projectName := strings.TrimSpace(name.ProjectName)

	applied := appliedOutline{TaskID: taskID}
	selected, err := s.LoadConfirmedOutlineSelection(ctx, tenantID, projectID, taskID)
	if err != nil && !errors.Is(err, ErrOutlineSelectionChanged) {
		return 0, err
	}
	if selected.Basis == outline.FormatBasisTemplate {
		applied.WordSources = make(map[string]*businesstemplate.SourceRange)
		applied.MarkdownNodes = make(map[string]bool)
		if err := attachConfirmedSources(selected.SelectedItems(), nodes, &applied); err != nil {
			return 0, err
		}
	}

	total, err := s.saveOutline(ctx, tenantID, projectID, nodes, projectName, "", applied)
	if err != nil {
		return 0, err
	}
	if log != nil {
		log.Info("目录已写进节点表", slog.String("task_id", taskID), slog.Int("nodes", total))
	}

	return total, nil
}

func attachConfirmedSources(confirmed []*outline.SelectionItem, nodes []*outline.Node, applied *appliedOutline) error {
	if len(confirmed) != len(nodes) {
		return errors.New("最终目录与确认的章节数量不符")
	}
	for i, node := range nodes {
		selected := confirmed[i]
		if selected == nil || strings.TrimSpace(node.Title) != strings.TrimSpace(selected.Title) {
			return errors.New("最终目录与确认的章节标题或顺序不符")
		}
		if len(selected.Children) > 0 {
			if err := attachConfirmedSources(selected.Children, node.Children, applied); err != nil {
				return err
			}
			continue
		}
		if selected.ContentMode == "ai-generate" && len(node.Children) > 0 {
			continue
		}
		if len(node.Children) > 0 || selected.ContentMode != node.ContentMode ||
			(selected.ContentMode == "rule-page" && selected.RuleBasis != node.RuleBasis) {
			return fmt.Errorf("最终目录与确认的章节「%s」处理方式或应答依据不符", node.Title)
		}
		anchor := selected.Source
		if anchor == nil || !supportsBusinessWordAnchor(node.ContentMode) {
			continue
		}
		if anchor.Source == "" || anchor.Start < 0 || anchor.End <= anchor.Start {
			return fmt.Errorf("已确认的章节「%s」缺少有效 Word 原文位置", node.Title)
		}
		if anchor.ContentHash == "" {
			applied.MarkdownNodes[node.ID] = true
			continue
		}
		applied.WordSources[node.ID] = &businesstemplate.SourceRange{
			SourceID: anchor.Source, ContentHash: anchor.ContentHash, StartBlock: anchor.Start, EndBlock: anchor.End,
		}
	}
	return nil
}

// buildOutlineNodesFromMap 把 map 形式的目录树转成 outline.Node。
func buildOutlineNodesFromMap(items []any) []*outline.Node {
	out := make([]*outline.Node, 0, len(items))

	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		title, _ := m["title"].(string)
		if title == "" {
			continue
		}
		desc, _ := m["description"].(string)
		mode, _ := m["content_mode"].(string)
		if mode == "" {
			mode, _ = m["contentMode"].(string)
		}

		rule, _ := m["rule_basis"].(string)
		node := &outline.Node{
			ID:          uuid.NewString(),
			RuleBasis:   rule,
			Title:       title,
			Description: desc,
			ContentMode: mode,
		}

		if children, ok := m["children"].([]any); ok && len(children) > 0 {
			node.Children = buildOutlineNodesFromMap(children)
		}
		out = append(out, node)
	}

	return out
}

// countOutlineNodes 递归数节点。
func countOutlineNodes(nodes []*outline.Node) int {
	n := 0
	for _, node := range nodes {
		n++
		n += countOutlineNodes(node.Children)
	}
	return n
}

// SyncContentFromArtifacts 把正文产物写进节点表。
//
// 产物包括各章节文件和 content-manifest.json。
// manifest 里记录了 nodeId 与文件名、状态的对应关系。
func (s *TechnicalPlanService) SyncContentFromArtifacts(ctx context.Context, tenantID, projectID, taskID string, artifacts *artifact.Service, log *slog.Logger) (int, error) {
	return s.syncContentFromArtifacts(ctx, tenantID, projectID, taskID, artifacts, log, true)
}

func (s *TechnicalPlanService) SyncPartialContentFromArtifacts(ctx context.Context, tenantID, projectID, taskID string, artifacts *artifact.Service, log *slog.Logger) (int, error) {
	return s.syncContentFromArtifacts(ctx, tenantID, projectID, taskID, artifacts, log, false)
}

func (s *TechnicalPlanService) syncContentFromArtifacts(ctx context.Context, tenantID, projectID, taskID string, artifacts *artifact.Service, log *slog.Logger, complete bool) (int, error) {
	if artifacts == nil {
		return 0, fmt.Errorf("缺少资产服务")
	}

	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return 0, err
	}

	assets, err := artifacts.ListByTask(ctx, tenantID, taskID)
	if err != nil {
		return 0, fmt.Errorf("读取正文产物失败: %w", err)
	}

	// 按文件名索引内容
	byName := map[string]string{}
	var manifestRaw string
	for _, a := range assets {
		if a.Scope.ProjectID != pid.String() || strings.HasPrefix(a.Name, content.RestoredOriginalDirectory+"/") {
			continue
		}
		_, alreadyRead := byName[a.Name]
		isManifest := a.Name == content.ManifestFile || a.Name == "manifest.json"
		if alreadyRead || (isManifest && manifestRaw != "") {
			continue
		}
		content, readErr := readAssetContent(ctx, artifacts, tenantID, a.ID)
		if readErr != nil {
			continue
		}
		if isManifest {
			manifestRaw = content
			continue
		}
		byName[a.Name] = content
	}

	if manifestRaw == "" {
		return 0, fmt.Errorf("未找到 content-manifest.json")
	}

	var manifest struct {
		content.Manifest
		Sections []content.SectionState `json:"sections"` // 兼容旧格式
	}
	if err := json.Unmarshal([]byte(textutil.StripCodeFence(manifestRaw)), &manifest); err != nil {
		return 0, fmt.Errorf("manifest 格式异常: %w", err)
	}

	if len(manifest.Generated) == 0 {
		manifest.Generated = manifest.Sections
	}

	format := manifest.SectionBodyFormat()
	var target TargetedContentGeneration
	var invalid []error
	written := 0
	targetTitles := map[string]string{}
	targetResults := map[string]any{}
	results := map[string]any{}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		currentTarget, lockErr := lockContentGenerationTask(ctx, tx, tid, pid, taskID)
		if lockErr != nil {
			return lockErr
		}
		target = currentTarget
		queries := s.q.WithTx(tx)
		nodes, err := queries.ListOutlineNodes(ctx, store.ListOutlineNodesParams{ProjectID: pid, TenantID: tid})
		if err != nil {
			return err
		}
		for _, node := range nodes {
			nodeID := node.NodeID.String()
			if slices.Contains(target.NodeIDs, nodeID) {
				targetTitles[nodeID] = node.Title
			}
		}
		for _, sec := range manifest.Generated {
			if len(target.NodeIDs) > 0 {
				sec.NodeID = targetedContentNodeID(sec, targetTitles)
				if sec.NodeID == "" || (!complete && target.RetainsExistingBody(sec.NodeID)) {
					continue
				}
			}
			switch strings.ToLower(strings.TrimSpace(sec.Status)) {
			case "running", "in_progress":
				continue
			case "pending":
				if sec.Path == "" && sec.File == "" {
					continue
				}
			case "error", "failed":
				if node, found := findManifestSection(nodes, sec); found && strings.TrimSpace(node.Content) == "" {
					nodeID := node.NodeID.String()
					failed := map[string]any{
						"id": nodeID, "title": node.Title, "status": "error", "error": sec.Error,
					}
					if len(target.NodeIDs) == 0 {
						if current, _ := results[nodeID].(map[string]any); current["status"] != "success" {
							results[nodeID] = failed
						}
					} else {
						targetResults[nodeID] = failed
					}
				}
				continue
			}
			source, found := byName[sec.Path]
			if !found {
				source, found = byName[path.Join(content.SectionsDir, sec.File)]
			}
			if !found {
				source, found = byName[sec.File]
			}
			if !found {
				// 兼容文件名携带旧前缀的产物。
				base := path.Base(sec.File)
				for name, value := range byName {
					if path.Base(name) == base {
						source, found = value, true
						break
					}
				}
			}
			if !found && format == content.BodyFormatHTML {
				source, found = byName[path.Join(content.SectionsDir, sec.NodeID+".html")]
			}
			if !found || (format != content.BodyFormatHTML && source == "") {
				continue
			}
			body, parseErr := content.NormalizeSectionBody(format, source)
			if parseErr != nil {
				invalid = append(invalid, fmt.Errorf("章节 %q：%w", sec.Title, parseErr))
				continue
			}

			node, found := findManifestSection(nodes, sec)
			if !found {
				continue
			}
			if err := queries.UpdateOutlineNodeContent(ctx, store.UpdateOutlineNodeContentParams{ProjectID: pid, NodeID: node.NodeID, Content: body.Content}); err != nil {
				return err
			}
			written++
			result := map[string]any{
				"id": node.NodeID.String(), "title": node.Title, "status": "success",
				"content": content.SectionPreview(body.Content, body.Text), "words": body.Words,
			}
			if len(target.NodeIDs) > 0 {
				targetResults[sec.NodeID] = result
			} else {
				results[node.NodeID.String()] = result
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}

	if log != nil {
		log.Info("正文已写进节点表", slog.String("task_id", taskID), slog.Int("written", written))
	}
	if len(target.NodeIDs) > 0 {
		for _, id := range target.NodeIDs {
			if section, _ := targetResults[id].(map[string]any); section["status"] != "success" {
				invalid = append(invalid, fmt.Errorf("章节 %q 没有可用正文", targetTitles[id]))
			}
		}
		if !complete || len(invalid) > 0 {
			err := s.mergeGeneratedSectionResults(ctx, tid, pid, taskID, targetResults)
			if !complete {
				return written, err
			}
			return written, errors.Join(errors.Join(invalid...), err)
		}
		return written, s.PersistContentGenerationSuccess(ctx, tenantID, projectID, taskID, targetResults, len(target.NodeIDs))
	}
	if err := s.mergeGeneratedSectionResults(ctx, tid, pid, taskID, results); err != nil {
		return written, err
	}
	if len(invalid) > 0 {
		return written, errors.Join(invalid...)
	}

	if !complete {
		return written, nil
	}
	// 同步更新 contentGenerationTask / sections，否则 load-state 会一直卡在 running + 空正文。
	sections, n, buildErr := s.BuildContentSectionsFromNodes(ctx, tenantID, projectID)
	if buildErr != nil {
		return written, fmt.Errorf("构造正文小节状态失败：%w", buildErr)
	}
	for id, result := range results {
		if section, _ := sections[id].(map[string]any); section["status"] == "pending" && result.(map[string]any)["status"] == "error" {
			sections[id] = result
		}
	}
	if written > 0 {
		return written, s.PersistContentGenerationSuccess(ctx, tenantID, projectID, taskID, sections, written)
	} else if n == 0 {
		return written, s.PersistContentGenerationFailed(ctx, tenantID, projectID, taskID, "正文生成失败：未得到有效章节")
	}

	return written, nil
}

func findManifestSection(nodes []store.TechnicalPlanOutlineNode, section content.SectionState) (store.TechnicalPlanOutlineNode, bool) {
	if section.NodeID != "" {
		for _, node := range nodes {
			if node.NodeID.String() == section.NodeID || (node.ExternalID != "" && node.ExternalID == section.NodeID) {
				return node, true
			}
		}
	}
	if section.Title != "" {
		for _, node := range nodes {
			if node.Title == section.Title {
				return node, true
			}
		}
		plain := stripLeadingNumber(section.Title)
		for _, node := range nodes {
			if plain != "" && stripLeadingNumber(node.Title) == plain {
				return node, true
			}
		}
	}
	return store.TechnicalPlanOutlineNode{}, false
}

func lockContentGenerationTask(ctx context.Context, tx pgx.Tx, tid, pid uuid.UUID, taskID string) (TargetedContentGeneration, error) {
	var currentID string
	var raw []byte
	err := tx.QueryRow(ctx, `
SELECT COALESCE(extra #>> '{contentGenerationTask,task_id}', extra #>> '{contentGenerationTask,taskId}', ''),
       extra #> '{contentGenerationTask,target}' FROM technical_plan_meta
WHERE tenant_id = $1 AND project_id = $2 FOR UPDATE`, tid, pid).Scan(&currentID, &raw)
	var target TargetedContentGeneration
	if errors.Is(err, pgx.ErrNoRows) {
		return target, nil
	}
	if err != nil {
		return target, err
	}
	if currentID != "" && currentID != taskID {
		return target, fmt.Errorf("正文生成任务已变更")
	}
	if len(raw) == 0 {
		return target, nil
	}
	err = json.Unmarshal(raw, &target)
	return target, err
}

func targetedContentNodeID(section content.SectionState, titles map[string]string) string {
	if section.NodeID != "" {
		if _, ok := titles[section.NodeID]; ok {
			return section.NodeID
		}
		return ""
	}
	if section.Title == "" {
		return ""
	}
	// Some older model outputs omit the node ID. Accept only an exact, unambiguous match within this run.
	var id string
	for nodeID, title := range titles {
		if title == section.Title {
			if id != "" {
				return ""
			}
			id = nodeID
		}
	}
	return id
}

func (s *TechnicalPlanService) mergeGeneratedSectionResults(ctx context.Context, tid, pid uuid.UUID, taskID string, sections map[string]any) error {
	if len(sections) == 0 {
		return nil
	}
	raw, err := json.Marshal(sections)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
UPDATE technical_plan_meta SET extra = jsonb_set(extra, '{contentGenerationSections}',
  COALESCE(extra->'contentGenerationSections','{}'::jsonb) || $4::jsonb), updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND extra #>> '{contentGenerationTask,task_id}' = $3`, tid, pid, taskID, raw)
	return err
}

// stripLeadingNumber 去掉「1.1 」「第一章 」这类前缀。
//
// 用 rune 遍历而非字节：中文是多字节，按字节比较会溢出。
func stripLeadingNumber(s string) string {
	s = strings.TrimSpace(s)

	// 去掉「第一章 」「第 1 节 」这类中文前缀
	for _, p := range []string{"第", "章", "节"} {
		if strings.HasPrefix(s, p) {
			s = strings.TrimPrefix(s, p)
		}
	}

	runes := []rune(s)
	i := 0
	for i < len(runes) {
		r := runes[i]
		isNum := r >= '0' && r <= '9'
		isPunct := r == '.' || r == '、' || r == ' ' || r == '　'
		if !isNum && !isPunct {
			break
		}
		i++
	}
	return strings.TrimSpace(string(runes[i:]))
}

// UpdateSectionContent 更新某节点正文（内部用，支持字符串 ID）。
// UpdateSectionContentByProject 用字符串租户/项目 ID 写入单节正文（增量进度用）。
func (s *TechnicalPlanService) UpdateSectionContentByProject(
	ctx context.Context,
	tenantID, projectID, nodeID, content string,
) error {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	return s.UpdateSectionContent(ctx, tid, pid, nodeID, content)
}

func (s *TechnicalPlanService) UpdateSectionContent(ctx context.Context, tid, pid uuid.UUID, nodeID, content string) error {
	if parsed, err := uuid.Parse(nodeID); err == nil {
		return s.q.UpdateOutlineNodeContent(ctx, store.UpdateOutlineNodeContentParams{
			NodeID: parsed, ProjectID: pid, Content: content,
		})
	}

	found, err := s.q.FindOutlineNodeByExternalID(ctx, store.FindOutlineNodeByExternalIDParams{
		TenantID: tid, ProjectID: pid, ExternalID: nodeID,
	})
	if err != nil {
		return fmt.Errorf("未找到章节 %s", nodeID)
	}
	return s.q.UpdateOutlineNodeContent(ctx, store.UpdateOutlineNodeContentParams{
		NodeID: found, ProjectID: pid, Content: content,
	})
}
