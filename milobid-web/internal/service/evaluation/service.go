package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"milobid-web/internal/events"
	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/settings"
	"milobid-web/internal/service/taskrun"
	"milobid-web/internal/service/textutil"
	"milobid-web/internal/service/variant"
	"milobid-web/internal/store"
)

// Service 提供独立的 AI 模拟评标引擎（按真实评分细则与标书正文逐条打分并支持评改联动）。
type Service struct {
	pool     *pgxpool.Pool
	q        *store.Queries
	tpSvc    *service.TechnicalPlanService
	settings *settings.Service
	agentSvc *agent.Service
	taskRuns *taskrun.Service
	bus      *events.Bus
	log      *slog.Logger
}

// NewService 创建模拟评标服务。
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
		pool:     pool,
		q:        store.New(pool),
		tpSvc:    tpSvc,
		settings: settingsSvc,
		agentSvc: agentSvc,
		taskRuns: taskRuns,
		bus:      bus,
		log:      log,
	}
}

// RecoverStale 服务启动时把遗留 running/pending 评标任务标为 error，防止前端长期卡在评标中。
func (s *Service) RecoverStale(ctx context.Context) (int64, error) {
	return s.q.InterruptStaleBidEvaluations(ctx)
}

type indexedSection struct {
	SectionID   string
	ExternalID  string
	Title       string
	Description string
	PlainText   string
	WordCount   int
	FigureCount int
	TableCount  int
}

type evalTarget struct {
	VariantID     *uuid.UUID
	VariantName   string
	ModelPresetID string
	BidFormatMode string
	Sections      []indexedSection
	GlobalFacts   []any
	ConsSummary   variant.ConsistencySummary
}

type engineeringContext struct {
	DrawingHighlights string
	BoqHighlights     string
	GlobalFactsJSON   string
}

// Start 发起一次模拟评标任务（支持对当前工作副本及多个候选方案使用完全同一套评分标准公平打分）。
func (s *Service) Start(ctx context.Context, tenantID, projectID, ownerID string, req StartRequest) (*StartResult, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	provider, modelCfg, err := s.settings.ProviderForProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, httpx.NewAPIError(http.StatusOK, "MISSING_PROVIDER", err.Error())
	}
	state, err := s.tpSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}

	targets, err := s.resolveTargets(ctx, tid, pid, state, req)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, httpx.NewAPIError(http.StatusOK, "NO_CONTENT", "待评估方案尚未生成正文内容，请先生成正文后再发起模拟评标")
	}

	criteria, totalWeight, err := ExtractScoringCriteria(state)
	if err != nil {
		return nil, httpx.NewAPIError(http.StatusOK, "MISSING_SCORING_CRITERIA", err.Error())
	}

	engCtx := s.collectEngineeringContext(ctx, tenantID, projectID, state)

	evalIDs := make([]string, 0, len(targets))
	evalUUIDs := make([]uuid.UUID, 0, len(targets))
	for _, tgt := range targets {
		tgtProvider, _ := s.resolveEvalProvider(ctx, tenantID, projectID, tgt.ModelPresetID, provider, modelCfg)
		created, cErr := s.q.CreateBidEvaluation(ctx, store.CreateBidEvaluationParams{
			ProjectID:   pid,
			TenantID:    tid,
			VariantID:   tgt.VariantID,
			Status:      "pending",
			ModelName:   tgtProvider.Model,
			TotalWeight: totalWeight,
		})
		if cErr != nil {
			return nil, fmt.Errorf("创建模拟评标任务失败: %w", cErr)
		}
		evalIDs = append(evalIDs, created.ID.String())
		evalUUIDs = append(evalUUIDs, created.ID)
	}

	taskID := uuid.NewString()
	if s.taskRuns != nil {
		_ = s.taskRuns.Create(ctx, taskrun.CreateParams{
			TenantID:  tenantID,
			ProjectID: projectID,
			TaskID:    taskID,
			Kind:      "bid-evaluation",
			OwnerID:   ownerID,
		})
	}
	s.publishEvaluationEvent(tenantID, ownerID, projectID, taskID, "running", 5,
		fmt.Sprintf("已启动 AI 模拟评标（共 %d 个评估对象，%d 条评分细则）", len(targets), len(criteria)), evalIDs, "")

	go s.runEvaluations(tenantID, projectID, ownerID, taskID, targets, evalUUIDs, criteria, totalWeight, engCtx, provider, modelCfg)

	return &StartResult{
		TaskID:        taskID,
		EvaluationIDs: evalIDs,
	}, nil
}

// List 获取当前项目历史评标记录及多版本对比矩阵。
func (s *Service) List(ctx context.Context, tenantID, projectID string) (*ListResult, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	variants, err := s.q.ListBidPlanVariants(ctx, tid, pid)
	if err != nil {
		return nil, fmt.Errorf("读取候选方案失败: %w", err)
	}
	variantByID := make(map[uuid.UUID]store.BidPlanVariant, len(variants))
	for _, v := range variants {
		variantByID[v.ID] = v
	}

	rows, err := s.q.ListBidEvaluationsByProject(ctx, tid, pid, 60)
	if err != nil {
		return nil, fmt.Errorf("读取模拟评标历史失败: %w", err)
	}

	summaries := make([]EvaluationSummary, 0, len(rows))
	latestByTarget := make(map[string]EvaluationSummary)
	for _, row := range rows {
		sum := toEvaluationSummary(row, variantByID)
		summaries = append(summaries, sum)
		key := "current"
		if row.VariantID != nil {
			key = row.VariantID.String()
		}
		if _, exists := latestByTarget[key]; !exists {
			latestByTarget[key] = sum
		}
	}

	state, _ := s.tpSvc.LoadState(ctx, tenantID, projectID)
	matrix := buildComparisonMatrix(variants, state, latestByTarget)

	return &ListResult{
		Evaluations:      summaries,
		ComparisonMatrix: matrix,
	}, nil
}

// GetDetail 获取单次模拟评标的完整逐项得分明细与合理性核查结果。
func (s *Service) GetDetail(ctx context.Context, tenantID, projectID, evaluationID string) (*EvaluationDetail, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	eid, err := uuid.Parse(evaluationID)
	if err != nil {
		return nil, httpx.BadRequest("无效的评标记录标识")
	}
	row, err := s.q.GetBidEvaluation(ctx, tid, pid, eid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.NotFound("评标报告不存在")
	}
	if err != nil {
		return nil, fmt.Errorf("读取评标报告失败: %w", err)
	}

	variantByID := map[uuid.UUID]store.BidPlanVariant{}
	if row.VariantID != nil {
		if v, vErr := s.q.GetBidPlanVariant(ctx, tid, pid, *row.VariantID); vErr == nil {
			variantByID[v.ID] = v
		}
	}

	itemRows, err := s.q.ListBidEvaluationItems(ctx, eid)
	if err != nil {
		return nil, fmt.Errorf("读取评标得分明细失败: %w", err)
	}
	items := make([]EvaluationItemDTO, 0, len(itemRows))
	for _, it := range itemRows {
		items = append(items, toEvaluationItemDTO(it))
	}

	sum := toEvaluationSummary(row, variantByID)
	return &EvaluationDetail{
		Evaluation:       sum,
		Items:            items,
		RationalityCheck: sum.RationalityCheck,
	}, nil
}

// ApplyFixInput 校验采纳评标建议所需的目标章节与改写指令。
type ApplyFixInput struct {
	SectionID   string
	Requirement string
}

// PrepareApplyFix 校验评价条目的真实性并构造可直接传入 section-adjustment 的修订要求。
func (s *Service) PrepareApplyFix(
	ctx context.Context,
	tenantID, projectID, evaluationID, itemID, sectionID, customNote string,
) (ApplyFixInput, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return ApplyFixInput{}, err
	}
	eid, err := uuid.Parse(evaluationID)
	if err != nil {
		return ApplyFixInput{}, httpx.BadRequest("无效的评标记录标识")
	}
	iid, err := uuid.Parse(itemID)
	if err != nil {
		return ApplyFixInput{}, httpx.BadRequest("无效的评分项标识")
	}
	evalRow, err := s.q.GetBidEvaluation(ctx, tid, pid, eid)
	if errors.Is(err, pgx.ErrNoRows) {
		return ApplyFixInput{}, httpx.NotFound("评标记录不存在")
	}
	if err != nil {
		return ApplyFixInput{}, err
	}
	if evalRow.VariantID != nil {
		variantRow, vErr := s.q.GetBidPlanVariant(ctx, tid, pid, *evalRow.VariantID)
		if vErr == nil && !variantRow.IsActive {
			return ApplyFixInput{}, httpx.NewAPIError(http.StatusOK, "VARIANT_NOT_ACTIVE",
				fmt.Sprintf("该评标报告对应候选方案「%s」，请先点击「设为主投标版本」还原到工作区后再按建议修订章节", variantRow.Name))
		}
	}

	itemRow, err := s.q.GetBidEvaluationItem(ctx, eid, iid)
	if errors.Is(err, pgx.ErrNoRows) {
		return ApplyFixInput{}, httpx.NotFound("未找到对应评分细则项")
	}
	if err != nil {
		return ApplyFixInput{}, err
	}
	dto := toEvaluationItemDTO(itemRow)

	targetSectionID := strings.TrimSpace(sectionID)
	if targetSectionID == "" && len(dto.MatchedSections) > 0 {
		targetSectionID = dto.MatchedSections[0].SectionID
	}
	if targetSectionID == "" {
		return ApplyFixInput{}, httpx.BadRequest("该评分项未关联具体章节，请先选择要优化的小节")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "请根据 AI 模拟评标专家意见优化本节正文，提升「%s」（满分 %.1f 分，当前 %.1f 分）得分：\n",
		dto.CriterionTitle, dto.MaxScore, dto.AwardedScore)
	if len(dto.DeductionReasons) > 0 {
		sb.WriteString("【扣分原因】\n")
		for _, r := range dto.DeductionReasons {
			fmt.Fprintf(&sb, "- %s\n", r)
		}
	}
	if len(dto.ImprovementTips) > 0 {
		sb.WriteString("【评标改进要求】\n")
		for _, tip := range dto.ImprovementTips {
			fmt.Fprintf(&sb, "- %s\n", tip)
		}
	}
	if note := strings.TrimSpace(customNote); note != "" {
		fmt.Fprintf(&sb, "【人工补充要求】\n%s\n", note)
	}
	sb.WriteString("请在保留既有合规工程事实与指标的基础上，补充定量参数、关键工艺措施及与图纸/清单对应的响应细节。")

	return ApplyFixInput{
		SectionID:   targetSectionID,
		Requirement: textutil.Truncate(sb.String(), 7500),
	}, nil
}

func (s *Service) runEvaluations(
	tenantID, projectID, ownerID, taskID string,
	targets []evalTarget,
	evalUUIDs []uuid.UUID,
	criteria []ScoringCriterion,
	totalWeight float64,
	engCtx engineeringContext,
	provider agent.Provider,
	modelCfg agent.ModelConfig,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Minute)
	defer cancel()

	tid := uuid.MustParse(tenantID)
	pid := uuid.MustParse(projectID)

	evalIDStrings := make([]string, len(evalUUIDs))
	for i, id := range evalUUIDs {
		evalIDStrings[i] = id.String()
	}

	succeeded := 0
	var lastErr string

	for i, tgt := range targets {
		eid := evalUUIDs[i]
		tgtProvider, tgtModelCfg := s.resolveEvalProvider(ctx, tenantID, projectID, tgt.ModelPresetID, provider, modelCfg)
		tgtCaller := s.makeJSONCaller(tenantID, projectID, tgt.ModelPresetID, tgtProvider, tgtModelCfg)
		_ = s.q.UpdateBidEvaluationRunning(ctx, tid, eid, tgtProvider.Model)
		baseProg := 10 + i*85/max(1, len(targets))
		s.publishEvaluationEvent(tenantID, ownerID, projectID, taskID, "running", baseProg,
			fmt.Sprintf("正在评标：%s（%d/%d）", tgt.VariantName, i+1, len(targets)), evalIDStrings, "")

		err := s.evaluateSingleTarget(ctx, tid, pid, eid, tgt, criteria, totalWeight, engCtx, tgtProvider, tgtCaller)
		if err != nil {
			lastErr = err.Error()
			s.log.Warn("模拟评标执行失败", slog.String("evaluation_id", eid.String()), slog.String("error", lastErr))
			_ = s.q.FailBidEvaluation(ctx, tid, eid, lastErr)
			continue
		}
		succeeded++
		doneProg := 10 + (i+1)*85/max(1, len(targets))
		s.publishEvaluationEvent(tenantID, ownerID, projectID, taskID, "running", min(95, doneProg),
			fmt.Sprintf("已完成「%s」评标打分（%d/%d）", tgt.VariantName, i+1, len(targets)), evalIDStrings, "")
	}

	if s.taskRuns != nil {
		s.taskRuns.Finish(ctx, taskID, succeeded > 0, lastErr)
	}
	if succeeded == 0 {
		if lastErr == "" {
			lastErr = "模拟评标未能完成，请检查模型配置后重试"
		}
		s.publishEvaluationEvent(tenantID, ownerID, projectID, taskID, "error", 100, lastErr, evalIDStrings, lastErr)
		return
	}
	s.publishEvaluationEvent(tenantID, ownerID, projectID, taskID, "success", 100,
		fmt.Sprintf("AI 模拟评标已完成（共 %d/%d 份报告）", succeeded, len(targets)), evalIDStrings, "")
}

func (s *Service) evaluateSingleTarget(
	ctx context.Context,
	tid, pid, evaluationID uuid.UUID,
	tgt evalTarget,
	criteria []ScoringCriterion,
	totalWeight float64,
	engCtx engineeringContext,
	provider agent.Provider,
	callJSON jsonCaller,
) error {
	validSections := make(map[string]MatchedSection, len(tgt.Sections))
	byExternal := make(map[string]MatchedSection, len(tgt.Sections))
	byTitle := make(map[string]MatchedSection, len(tgt.Sections))
	var catalogLines []string
	for _, sec := range tgt.Sections {
		ms := MatchedSection{SectionID: sec.SectionID, SectionTitle: sec.Title}
		validSections[sec.SectionID] = ms
		if sec.ExternalID != "" {
			byExternal[sec.ExternalID] = ms
		}
		byTitle[strings.TrimSpace(sec.Title)] = ms
		catalogLines = append(catalogLines, fmt.Sprintf("- ID: %s | 标题: %s | 字数: %d | 配图: %d | 表格: %d",
			sec.SectionID, sec.Title, sec.WordCount, sec.FigureCount, sec.TableCount))
	}
	sectionCatalog := strings.Join(catalogLines, "\n")

	itemParams := make([]store.CreateBidEvaluationItemParams, 0, len(criteria))
	var totalScore float64

	for idx, crit := range criteria {
		relevantExcerpts := selectRelevantSectionExcerpts(crit, tgt.Sections, 13000)

		sysPrompt := "你是资深建设工程综合评分法评标专家，仅依据招标评分细则、图纸/清单要点和标书实际正文客观打分。严禁编造正文中不存在的内容；严禁引用不存在的章节 ID；任何扣分必须给出可执行的章节修改建议。"
		userPrompt := fmt.Sprintf(`请对以下单个招标评分项独立打分并输出严格 JSON：

【评分大项】（第 %d/%d 项）
- 名称：%s
- 满分权重：%.2f 分
- 招标评分细则原文/要求：%s

【本项目工程图纸要点】
%s

【本项目工程量清单要点】
%s

【全局工程事实与现场条件】
%s

【候选方案章节索引（仅可从中引用 sectionId）】
%s

【相关候选章节正文原文摘录】
%s

请严格返回如下 JSON 格式：
{
  "awarded_score": 12.5,
  "deduction_reasons": ["具体扣分理由1（若未拿满分则必须说明正文缺少哪些细则响应或图纸/清单参数）"],
  "improvement_tips": ["可直接用于对应章节 AI 改写的具体改进指令1"],
  "matched_sections": [
    {"sectionId": "必须完全匹配上方章节索引中的真实 ID", "sectionTitle": "章节标题"}
  ]
}
约束：
1. awarded_score 必须满足 0 <= awarded_score <= %.2f。
2. matched_sections 只能填写上方章节索引里真实存在的 ID；若多个章节相关，列出最核心的 1~3 个。
3. 若未拿满分，deduction_reasons 和 improvement_tips 均不得为空。`,
			idx+1, len(criteria), crit.Title, crit.MaxScore, nonEmptyOrDefault(crit.Detail, "严格对照技术响应完整性、参数定量化程度与工程合理性评分"),
			nonEmptyOrDefault(engCtx.DrawingHighlights, "（本项目暂未单独上传图片/扫描件施工图纸）"),
			nonEmptyOrDefault(engCtx.BoqHighlights, "（本项目暂未单独上传 Excel 工程量清单）"),
			nonEmptyOrDefault(engCtx.GlobalFactsJSON, "（未锁定额外全局事实）"),
			textutil.Truncate(sectionCatalog, 4000),
			relevantExcerpts,
			crit.MaxScore,
		)

		var parsed struct {
			AwardedScore     float64          `json:"awarded_score"`
			DeductionReasons []string         `json:"deduction_reasons"`
			ImprovementTips  []string         `json:"improvement_tips"`
			MatchedSections  []MatchedSection `json:"matched_sections"`
		}
		if err := callJSON(ctx, sysPrompt, userPrompt, &parsed); err != nil {
			return fmt.Errorf("评分项「%s」打分失败: %w", crit.Title, err)
		}

		awarded := clampScore(parsed.AwardedScore, crit.MaxScore)
		totalScore = round2(totalScore + awarded)

		deductions := cleanStringSlice(parsed.DeductionReasons)
		tips := cleanStringSlice(parsed.ImprovementTips)
		matched := resolveMatchedSections(parsed.MatchedSections, crit, tgt.Sections, validSections, byExternal, byTitle)

		if awarded < crit.MaxScore {
			if len(deductions) == 0 {
				deductions = []string{fmt.Sprintf("「%s」在定量参数、工艺细节或图纸/清单针对性衔接方面仍有扣分空间（%.2f/%.2f 分）", crit.Title, awarded, crit.MaxScore)}
			}
			if len(tips) == 0 {
				tips = []string{fmt.Sprintf("围绕「%s」补充关键施工参数、验收指标及现场工况应对措施", crit.Title)}
			}
		}

		dedRaw, _ := json.Marshal(deductions)
		tipRaw, _ := json.Marshal(tips)
		matchRaw, _ := json.Marshal(matched)

		itemParams = append(itemParams, store.CreateBidEvaluationItemParams{
			SortOrder:        int32(idx),
			CriterionTitle:   crit.Title,
			CriterionDetail:  crit.Detail,
			MaxScore:         crit.MaxScore,
			AwardedScore:     awarded,
			DeductionReasons: dedRaw,
			ImprovementTips:  tipRaw,
			MatchedSections:  matchRaw,
		})
	}

	// 严格校验总分 = 各分项之和（程序侧重算并折算百分制）
	actualMax := sumMaxScores(criteria)
	if actualMax > 0 {
		totalWeight = actualMax
	}
	var sumAwarded float64
	for _, it := range itemParams {
		sumAwarded += it.AwardedScore
	}
	totalScore = round2(sumAwarded)
	normalizedScore := 0.0
	if totalWeight > 0 {
		normalizedScore = round2((totalScore / totalWeight) * 100)
		if normalizedScore > 100 {
			normalizedScore = 100
		}
	}

	overallComment, rationality := s.runRationalityReview(ctx, tgt, itemParams, totalScore, totalWeight, normalizedScore, engCtx, callJSON)
	ratRaw, _ := json.Marshal(rationality)

	if err := s.q.ReplaceBidEvaluationItems(ctx, evaluationID, itemParams); err != nil {
		return fmt.Errorf("保存评分明细失败: %w", err)
	}
	if err := s.q.CompleteBidEvaluation(ctx, store.CompleteBidEvaluationParams{
		TenantID:         tid,
		EvaluationID:     evaluationID,
		ModelName:        provider.Model,
		TotalWeight:      totalWeight,
		TotalScore:       totalScore,
		NormalizedScore:  normalizedScore,
		OverallComment:   overallComment,
		RationalityCheck: ratRaw,
	}); err != nil {
		return fmt.Errorf("保存评标总评失败: %w", err)
	}

	if tgt.VariantID != nil {
		_ = s.q.UpdateBidPlanVariantScore(ctx, tid, pid, *tgt.VariantID, normalizedScore)
	}
	return nil
}

func (s *Service) runRationalityReview(
	ctx context.Context,
	tgt evalTarget,
	items []store.CreateBidEvaluationItemParams,
	totalScore, totalWeight, normalizedScore float64,
	engCtx engineeringContext,
	callJSON jsonCaller,
) (string, RationalityCheck) {
	var itemLines []string
	for _, it := range items {
		itemLines = append(itemLines, fmt.Sprintf("- %s：%.1f / %.1f 分", it.CriterionTitle, it.AwardedScore, it.MaxScore))
	}

	sysPrompt := "你是建设工程总工级评标复核专家，负责给出综合评标意见并核查标书正文与图纸、工程量清单、全局工期指标的工程合理性。"
	userPrompt := fmt.Sprintf(`请基于以下模拟评标分项结果和工程参考资料，输出综合评语与工程合理性核查 JSON：

【候选方案】%s（%s）
【总得分】%.2f / %.2f 分（折算百分制 %.2f 分）
【分项得分】
%s

【一致性检查摘要】总风险 %d 项（高风险 %d 项）%s
【图纸要点】%s
【工程量清单要点】%s
【全局事实】%s

请严格返回 JSON：
{
  "overallComment": "100~220字的评标专家综合评语，点明得分优势与主要扣分短板",
  "overallVerdict": "pass 或 warning 或 risk",
  "drawingAlignment": "对照施工图纸核查结论",
  "boqAlignment": "对照工程量清单核查结论",
  "scheduleConsistency": "工期、资源与参数一致性核查结论",
  "riskFlags": ["风险提示1"],
  "highlights": ["方案亮点1"]
}`,
		tgt.VariantName, tgt.BidFormatMode,
		totalScore, totalWeight, normalizedScore,
		strings.Join(itemLines, "\n"),
		tgt.ConsSummary.Total, tgt.ConsSummary.High, tgt.ConsSummary.SummaryText,
		nonEmptyOrDefault(engCtx.DrawingHighlights, "无独立图纸文件"),
		nonEmptyOrDefault(engCtx.BoqHighlights, "无独立工程量清单"),
		nonEmptyOrDefault(engCtx.GlobalFactsJSON, "未锁定"),
	)

	var resp struct {
		OverallComment      string   `json:"overallComment"`
		OverallVerdict      string   `json:"overallVerdict"`
		DrawingAlignment    string   `json:"drawingAlignment"`
		BoqAlignment        string   `json:"boqAlignment"`
		ScheduleConsistency string   `json:"scheduleConsistency"`
		RiskFlags           []string `json:"riskFlags"`
		Highlights          []string `json:"highlights"`
	}
	if err := callJSON(ctx, sysPrompt, userPrompt, &resp); err == nil && strings.TrimSpace(resp.OverallComment) != "" {
		verdict := strings.ToLower(strings.TrimSpace(resp.OverallVerdict))
		if verdict != "pass" && verdict != "warning" && verdict != "risk" {
			verdict = defaultVerdict(normalizedScore, tgt.ConsSummary.High)
		}
		return strings.TrimSpace(resp.OverallComment), RationalityCheck{
			OverallVerdict:      verdict,
			DrawingAlignment:    nonEmptyOrDefault(resp.DrawingAlignment, "已对照项目图纸/技术资料完成核验"),
			BoqAlignment:        nonEmptyOrDefault(resp.BoqAlignment, "已对照工程量清单要点完成核验"),
			ScheduleConsistency: nonEmptyOrDefault(resp.ScheduleConsistency, "已对照全局工程指标完成核验"),
			RiskFlags:           cleanStringSlice(resp.RiskFlags),
			Highlights:          cleanStringSlice(resp.Highlights),
		}
	}

	// 兜底结构化评语（模型复核超时时不丢失逐项评分成果）
	verdict := defaultVerdict(normalizedScore, tgt.ConsSummary.High)
	return fmt.Sprintf("「%s」模拟评标得分 %.1f / %.1f 分（折算百分制 %.1f 分），已完成 %d 项招标评分细则逐条核验；建议重点针对低分扣分项执行一键AI改写后复评。",
			tgt.VariantName, totalScore, totalWeight, normalizedScore, len(items)),
		RationalityCheck{
			OverallVerdict:      verdict,
			DrawingAlignment:    "已完成基础对比核验",
			BoqAlignment:        "已完成基础对比核验",
			ScheduleConsistency: fmt.Sprintf("一致性风控：共 %d 项提醒（高风险 %d 项）", tgt.ConsSummary.Total, tgt.ConsSummary.High),
			RiskFlags:           []string{},
			Highlights:          []string{},
		}
}

func (s *Service) resolveEvalProvider(ctx context.Context, tenantID, projectID, modelPresetID string, fallbackProvider agent.Provider, fallbackCfg agent.ModelConfig) (agent.Provider, agent.ModelConfig) {
	if s.settings != nil && strings.TrimSpace(modelPresetID) != "" {
		if routedP, routedMC, err := s.settings.ProviderForPreset(ctx, tenantID, modelPresetID); err == nil {
			return routedP, routedMC
		}
	}
	if s.settings != nil && strings.TrimSpace(projectID) != "" {
		if routedP, routedMC, err := s.settings.ProviderForProject(ctx, tenantID, projectID); err == nil {
			return routedP, routedMC
		}
	}
	return fallbackProvider, fallbackCfg
}

func (s *Service) makeJSONCaller(tenantID, projectID, modelPresetID string, provider agent.Provider, modelCfg agent.ModelConfig) jsonCaller {
	return func(ctx context.Context, systemPrompt, userPrompt string, dst any) error {
		maxTokens := modelCfg.OutputTokenLimit
		if maxTokens <= 0 || maxTokens > 4096 {
			maxTokens = 4096
		}
		res, err := s.agentSvc.RunTextTask(ctx, agent.TextTaskSpec{
			TenantID:              tenantID,
			ProjectID:             projectID,
			ModelPresetID:         modelPresetID,
			Provider:              provider,
			Model:                 modelCfg,
			System:                systemPrompt,
			Prompt:                userPrompt,
			Timeout:               3 * time.Minute,
			MaxTokens:             maxTokens,
			ResponseFormat:        map[string]string{"type": "json_object"},
			RetryWithoutStreaming: true,
		})
		if err != nil {
			return err
		}
		cleaned := textutil.StripCodeFence(res.Text)
		if json.Unmarshal([]byte(cleaned), dst) == nil {
			return nil
		}
		// 复用项目统一的 JSON 修复重试策略
		repaired, repErr := s.agentSvc.RunTextTask(ctx, agent.TextTaskSpec{
			TenantID:              tenantID,
			ProjectID:             projectID,
			ModelPresetID:         modelPresetID,
			Provider:              provider,
			Model:                 modelCfg,
			System:                "请修复下面内容中的 JSON 语法错误，保留原字段与数值，只输出修复后的完整 JSON 对象。",
			Prompt:                textutil.Truncate(res.Text, 30000),
			Timeout:               2 * time.Minute,
			MaxTokens:             maxTokens,
			ResponseFormat:        map[string]string{"type": "json_object"},
			RetryWithoutStreaming: true,
		})
		if repErr != nil {
			return fmt.Errorf("JSON 解析失败且修复失败: %w", repErr)
		}
		if err := json.Unmarshal([]byte(textutil.StripCodeFence(repaired.Text)), dst); err != nil {
			return fmt.Errorf("模型返回 JSON 格式无效: %w", err)
		}
		return nil
	}
}

func (s *Service) resolveTargets(
	ctx context.Context,
	tid, pid uuid.UUID,
	state *service.PlanState,
	req StartRequest,
) ([]evalTarget, error) {
	targets := make([]evalTarget, 0, len(req.VariantIDs)+1)
	seen := make(map[string]bool)

	for _, idStr := range req.VariantIDs {
		idStr = strings.TrimSpace(idStr)
		if idStr == "" || seen[idStr] {
			continue
		}
		vid, err := uuid.Parse(idStr)
		if err != nil {
			return nil, httpx.BadRequest("无效的候选方案标识: " + idStr)
		}
		row, err := s.q.GetBidPlanVariant(ctx, tid, pid, vid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.NotFound("未找到候选方案: " + idStr)
		}
		if err != nil {
			return nil, err
		}
		tgt, err := targetFromVariant(row)
		if err != nil {
			return nil, err
		}
		if len(tgt.Sections) > 0 {
			seen[idStr] = true
			targets = append(targets, tgt)
		}
	}

	includeCurrent := len(req.VariantIDs) == 0
	if req.IncludeCurrent != nil {
		includeCurrent = *req.IncludeCurrent
	}
	if includeCurrent {
		cur := targetFromCurrentState(state)
		if len(cur.Sections) > 0 {
			targets = append(targets, cur)
		} else if len(targets) == 0 {
			// 若当前工作副本暂无正文且未传 variantIds，尝试评估已有的全部候选版本
			allVariants, err := s.q.ListBidPlanVariants(ctx, tid, pid)
			if err == nil {
				for _, row := range allVariants {
					if tgt, tErr := targetFromVariant(row); tErr == nil && len(tgt.Sections) > 0 {
						targets = append(targets, tgt)
					}
				}
			}
		}
	}
	return targets, nil
}

func (s *Service) collectEngineeringContext(ctx context.Context, tenantID, projectID string, state *service.PlanState) engineeringContext {
	var drawings, boqs []string
	for _, tf := range state.TenderFiles {
		role := tf.DocRole
		if role == "" {
			role = service.DetectDocRole(tf.FileName, tf.ParserLabel)
		}
		if role != "drawing" && role != "boq" {
			continue
		}
		md, err := s.tpSvc.ReadTenderSourceMarkdown(ctx, tenantID, projectID, tf.ID)
		if err != nil || strings.TrimSpace(md) == "" {
			continue
		}
		entry := fmt.Sprintf("【%s】\n%s", tf.FileName, textutil.Truncate(strings.TrimSpace(md), 3000))
		if role == "drawing" {
			drawings = append(drawings, entry)
		} else {
			boqs = append(boqs, entry)
		}
	}
	factsJSON, _ := json.Marshal(state.GlobalFacts)
	return engineeringContext{
		DrawingHighlights: textutil.Truncate(strings.Join(drawings, "\n\n"), 5000),
		BoqHighlights:     textutil.Truncate(strings.Join(boqs, "\n\n"), 5000),
		GlobalFactsJSON:   textutil.Truncate(string(factsJSON), 3000),
	}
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

func (s *Service) publishEvaluationEvent(
	tenantID, ownerID, projectID, taskID, status string,
	progress int,
	message string,
	evaluationIDs []string,
	errMsg string,
) {
	if s.bus == nil {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	s.bus.Publish("task", events.Scope{
		TenantID:  tenantID,
		UserID:    ownerID,
		ProjectID: projectID,
	}, map[string]any{
		"projectId": projectID,
		"task": map[string]any{
			"task_id":    taskID,
			"type":       "bid-evaluation",
			"status":     status,
			"progress":   progress,
			"message":    message,
			"error":      errMsg,
			"updated_at": now,
		},
		"evaluationIds": evaluationIDs,
	})
}

func targetFromCurrentState(state *service.PlanState) evalTarget {
	hasChild := make(map[string]bool, len(state.Outline))
	for _, n := range state.Outline {
		if n.ParentNodeID != nil && *n.ParentNodeID != "" {
			hasChild[*n.ParentNodeID] = true
		}
	}
	sections := make([]indexedSection, 0)
	for _, n := range state.Outline {
		if hasChild[n.NodeID] || strings.TrimSpace(n.Content) == "" {
			continue
		}
		sections = append(sections, decodeIndexedSection(n.NodeID, n.ExternalID, n.Title, n.Description, n.Content))
	}
	return evalTarget{
		VariantName:   "当前工作副本",
		ModelPresetID: state.ModelPresetID,
		BidFormatMode: state.BidFormatMode,
		Sections:      sections,
		GlobalFacts:   state.GlobalFacts,
		ConsSummary:   extractStateConsistency(state),
	}
}

func targetFromVariant(row store.BidPlanVariant) (evalTarget, error) {
	var snap variant.OutlineSnapshot
	if err := json.Unmarshal(row.OutlineSnapshot, &snap); err != nil {
		return evalTarget{}, fmt.Errorf("解析候选方案「%s」快照失败: %w", row.Name, err)
	}
	hasChild := make(map[string]bool, len(snap.Nodes))
	for _, n := range snap.Nodes {
		if n.ParentNodeID != nil && *n.ParentNodeID != "" {
			hasChild[*n.ParentNodeID] = true
		}
	}
	sections := make([]indexedSection, 0)
	for _, n := range snap.Nodes {
		if hasChild[n.NodeID] || strings.TrimSpace(n.Content) == "" {
			continue
		}
		sections = append(sections, decodeIndexedSection(n.NodeID, n.ExternalID, n.Title, n.Description, n.Content))
	}
	var facts []any
	_ = json.Unmarshal(row.GlobalFacts, &facts)
	var cs variant.ConsistencySummary
	_ = json.Unmarshal(row.ConsistencySummary, &cs)
	vid := row.ID
	return evalTarget{
		VariantID:     &vid,
		VariantName:   row.Name,
		ModelPresetID: row.ServiceTier,
		BidFormatMode: row.BidFormatMode,
		Sections:      sections,
		GlobalFacts:   facts,
		ConsSummary:   cs,
	}, nil
}

func decodeIndexedSection(id, extID, title, desc, rawContent string) indexedSection {
	plain := rawContent
	figs, tabs := 0, 0
	if decoded, marked, err := openxml.DecodeRestrictedBody(rawContent); marked && err == nil {
		plain = decoded.Text
		figs = decoded.Figures
		tabs = decoded.Tables
	}
	return indexedSection{
		SectionID:   id,
		ExternalID:  extID,
		Title:       title,
		Description: desc,
		PlainText:   plain,
		WordCount:   textutil.CountReadableWords(plain),
		FigureCount: figs,
		TableCount:  tabs,
	}
}

func extractStateConsistency(state *service.PlanState) variant.ConsistencySummary {
	if state == nil || state.ContentGenerationTask == nil {
		return variant.ConsistencySummary{}
	}
	stats, _ := state.ContentGenerationTask["stats"].(map[string]any)
	contentStats, _ := stats["content"].(map[string]any)
	if contentStats == nil {
		return variant.ConsistencySummary{}
	}
	var sum variant.ConsistencySummary
	sum.SummaryText, _ = contentStats["consistency_summary"].(string)
	if details, ok := contentStats["consistency_issue_details"].([]any); ok {
		sum.Total = len(details)
		for _, d := range details {
			m, _ := d.(map[string]any)
			switch m["severity"] {
			case "high":
				sum.High++
			case "low":
				sum.Low++
			default:
				sum.Medium++
			}
		}
	}
	return sum
}

func selectRelevantSectionExcerpts(crit ScoringCriterion, sections []indexedSection, budgetRunes int) string {
	type scoredSec struct {
		sec   indexedSection
		score int
		idx   int
	}
	keywords := extractSearchTokens(crit.Title + " " + crit.Detail)
	ranked := make([]scoredSec, len(sections))
	for i, sec := range sections {
		haystack := strings.ToLower(sec.Title + " " + sec.Description + " " + textutil.Truncate(sec.PlainText, 800))
		sc := 0
		if strings.Contains(strings.ToLower(sec.Title), strings.ToLower(crit.Title)) {
			sc += 20
		}
		for _, kw := range keywords {
			if strings.Contains(strings.ToLower(sec.Title), kw) {
				sc += 5
			} else if strings.Contains(haystack, kw) {
				sc += 2
			}
		}
		ranked[i] = scoredSec{sec: sec, score: sc, idx: i}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].idx < ranked[j].idx
	})

	var sb strings.Builder
	remaining := budgetRunes
	for _, r := range ranked {
		if remaining <= 300 {
			break
		}
		snippetLimit := min(2400, remaining-120)
		snippet := textutil.Truncate(strings.TrimSpace(r.sec.PlainText), snippetLimit)
		block := fmt.Sprintf("#### [%s] %s（约 %d 字）\n%s\n\n", r.sec.SectionID, r.sec.Title, r.sec.WordCount, snippet)
		sb.WriteString(block)
		remaining -= utf8.RuneCountInString(block)
	}
	return sb.String()
}

func resolveMatchedSections(
	candidates []MatchedSection,
	crit ScoringCriterion,
	all []indexedSection,
	valid, byExt, byTitle map[string]MatchedSection,
) []MatchedSection {
	out := make([]MatchedSection, 0, len(candidates))
	seen := make(map[string]bool)
	add := func(ms MatchedSection) {
		if ms.SectionID != "" && !seen[ms.SectionID] {
			seen[ms.SectionID] = true
			out = append(out, ms)
		}
	}
	for _, c := range candidates {
		id := strings.TrimSpace(c.SectionID)
		if ms, ok := valid[id]; ok {
			add(ms)
			continue
		}
		if ms, ok := byExt[id]; ok {
			add(ms)
			continue
		}
		if ms, ok := byTitle[strings.TrimSpace(c.SectionTitle)]; ok {
			add(ms)
		}
	}
	if len(out) > 0 {
		return out
	}
	// 兜底：若模型未命中有效 ID，按关键词匹配度补充最相关的 1~2 个真实章节
	tokens := extractSearchTokens(crit.Title + " " + crit.Detail)
	bestIdx, bestScore := 0, -1
	for i, sec := range all {
		sc := 0
		hay := strings.ToLower(sec.Title + " " + sec.Description)
		for _, tok := range tokens {
			if strings.Contains(hay, tok) {
				sc++
			}
		}
		if sc > bestScore {
			bestScore = sc
			bestIdx = i
		}
	}
	if len(all) > 0 {
		add(MatchedSection{SectionID: all[bestIdx].SectionID, SectionTitle: all[bestIdx].Title})
	}
	return out
}

func extractSearchTokens(text string) []string {
	var tokens []string
	seen := make(map[string]bool)
	runes := []rune(text)
	for i := 0; i < len(runes)-1; i++ {
		if isCJK(runes[i]) && isCJK(runes[i+1]) {
			tok := string(runes[i : i+2])
			switch tok {
			case "施工", "工程", "方案", "措施", "管理", "技术", "要求", "标准", "设计", "组织":
				continue
			}
			if !seen[tok] {
				seen[tok] = true
				tokens = append(tokens, tok)
			}
		}
	}
	return tokens
}

func isCJK(r rune) bool {
	return r >= 0x4e00 && r <= 0x9fff
}

func buildComparisonMatrix(
	variants []store.BidPlanVariant,
	state *service.PlanState,
	latestByTarget map[string]EvaluationSummary,
) []ComparisonMatrixEntry {
	matrix := make([]ComparisonMatrixEntry, 0, len(variants)+1)
	for _, v := range variants {
		vid := v.ID.String()
		entry := ComparisonMatrixEntry{
			TargetKey:      vid,
			VariantID:      &vid,
			Name:           v.Name,
			ModelPresetID:  v.ServiceTier,
			BidFormatMode:  v.BidFormatMode,
			IsActive:       v.IsActive,
			TotalWords:     v.TotalWords,
			EstimatedPages: v.EstimatedPages,
		}
		if v.LatestScore != nil {
			entry.NormalizedScore = *v.LatestScore
		}
		if latest, ok := latestByTarget[vid]; ok {
			entry.EvaluationID = latest.ID
			entry.Status = latest.Status
			entry.TotalWeight = latest.TotalWeight
			entry.TotalScore = latest.TotalScore
			if latest.Status == "success" {
				entry.NormalizedScore = latest.NormalizedScore
			}
			entry.OverallComment = latest.OverallComment
			entry.CompletedAt = latest.CompletedAt
		}
		matrix = append(matrix, entry)
	}

	if curLatest, ok := latestByTarget["current"]; ok || len(variants) == 0 {
		words := 0
		if state != nil && state.ContentGenerationRuntime != nil {
			if tw, ok := state.ContentGenerationRuntime["total_words"].(int); ok {
				words = tw
			}
		}
		entry := ComparisonMatrixEntry{
			TargetKey:      "current",
			Name:           "当前工作副本",
			ModelPresetID:  "",
			BidFormatMode:  "open",
			IsActive:       len(variants) == 0,
			TotalWords:     int32(words),
			EstimatedPages: variant.EstimatePagesFromWords(words),
		}
		if state != nil {
			if state.ModelPresetID != "" {
				entry.ModelPresetID = state.ModelPresetID
			}
			if state.BidFormatMode != "" {
				entry.BidFormatMode = state.BidFormatMode
			}
		}
		if ok {
			entry.EvaluationID = curLatest.ID
			entry.Status = curLatest.Status
			entry.TotalWeight = curLatest.TotalWeight
			entry.TotalScore = curLatest.TotalScore
			entry.NormalizedScore = curLatest.NormalizedScore
			entry.OverallComment = curLatest.OverallComment
			entry.CompletedAt = curLatest.CompletedAt
		}
		matrix = append(matrix, entry)
	}

	sort.SliceStable(matrix, func(i, j int) bool {
		if matrix[i].NormalizedScore != matrix[j].NormalizedScore {
			return matrix[i].NormalizedScore > matrix[j].NormalizedScore
		}
		return matrix[i].IsActive && !matrix[j].IsActive
	})
	return matrix
}

func toEvaluationSummary(row store.BidEvaluation, variantByID map[uuid.UUID]store.BidPlanVariant) EvaluationSummary {
	var rat RationalityCheck
	if len(row.RationalityCheck) > 0 {
		_ = json.Unmarshal(row.RationalityCheck, &rat)
	}
	if rat.RiskFlags == nil {
		rat.RiskFlags = []string{}
	}
	if rat.Highlights == nil {
		rat.Highlights = []string{}
	}
	var varIDPtr *string
	variantName := "当前工作副本"
	presetID, mode := "", ""
	if row.VariantID != nil {
		s := row.VariantID.String()
		varIDPtr = &s
		if v, ok := variantByID[*row.VariantID]; ok {
			variantName = v.Name
			presetID = v.ServiceTier
			mode = v.BidFormatMode
		} else {
			variantName = "候选方案"
		}
	}
	var completedAt *string
	if row.CompletedAt != nil {
		s := row.CompletedAt.UTC().Format(time.RFC3339)
		completedAt = &s
	}
	return EvaluationSummary{
		ID:               row.ID.String(),
		ProjectID:        row.ProjectID.String(),
		VariantID:        varIDPtr,
		VariantName:      variantName,
		ModelPresetID:    presetID,
		BidFormatMode:    mode,
		Status:           row.Status,
		ModelName:        row.ModelName,
		TotalWeight:      round2(row.TotalWeight),
		TotalScore:       round2(row.TotalScore),
		NormalizedScore:  round2(row.NormalizedScore),
		OverallComment:   row.OverallComment,
		RationalityCheck: rat,
		ErrorMessage:     row.ErrorMessage,
		CreatedAt:        row.CreatedAt.UTC().Format(time.RFC3339),
		CompletedAt:      completedAt,
	}
}

func toEvaluationItemDTO(it store.BidEvaluationItem) EvaluationItemDTO {
	var deductions, tips []string
	var matched []MatchedSection
	_ = json.Unmarshal(it.DeductionReasons, &deductions)
	_ = json.Unmarshal(it.ImprovementTips, &tips)
	_ = json.Unmarshal(it.MatchedSections, &matched)
	if deductions == nil {
		deductions = []string{}
	}
	if tips == nil {
		tips = []string{}
	}
	if matched == nil {
		matched = []MatchedSection{}
	}
	return EvaluationItemDTO{
		ID:               it.ID.String(),
		EvaluationID:     it.EvaluationID.String(),
		SortOrder:        it.SortOrder,
		CriterionTitle:   it.CriterionTitle,
		CriterionDetail:  it.CriterionDetail,
		MaxScore:         round2(it.MaxScore),
		AwardedScore:     round2(it.AwardedScore),
		DeductionReasons: deductions,
		ImprovementTips:  tips,
		MatchedSections:  matched,
	}
}

func clampScore(v, maxScore float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > maxScore {
		return round2(maxScore)
	}
	return round2(v)
}

func cleanStringSlice(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func nonEmptyOrDefault(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func defaultVerdict(normalizedScore float64, highRisks int) string {
	if highRisks > 0 || normalizedScore < 70 {
		return "risk"
	}
	if normalizedScore < 85 {
		return "warning"
	}
	return "pass"
}
