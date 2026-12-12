package service

import (
	"context"
	"encoding/json"
	"fmt"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/store"
)

// SaveGenerationConfigPatch 合并桌面版 saveGenerationConfig 的局部字段。
//
// 前端每次只传一个字段（outlineMode / outlineWordControlOptions / …），
// 必须回传完整生成配置，否则 TechnicalPlanHome 会把 undefined 写进 state 白屏。
func (s *TechnicalPlanService) SaveGenerationConfigPatch(
	ctx context.Context,
	tenantID, projectID string,
	patch map[string]any,
) (map[string]any, error) {
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureProject(ctx, tid, pid); err != nil {
		return nil, err
	}
	meta, err := s.q.EnsureTechnicalPlanMeta(ctx, store.EnsureTechnicalPlanMetaParams{
		ProjectID: pid, TenantID: tid,
	})
	if err != nil {
		return nil, fmt.Errorf("初始化技术方案失败: %w", err)
	}
	if _, err := s.q.EnsureGenerationConfig(ctx, store.EnsureGenerationConfigParams{
		ProjectID: pid, TenantID: tid,
	}); err != nil {
		return nil, fmt.Errorf("初始化生成配置失败: %w", err)
	}

	cfg, err := s.q.GetGenerationConfig(ctx, store.GetGenerationConfigParams{
		ProjectID: pid, TenantID: tid,
	})
	if err != nil {
		return nil, fmt.Errorf("读取生成配置失败: %w", err)
	}

	if err := s.resolveLegacyDocument(ctx, tid, pid, &meta); err != nil {
		return nil, err
	}
	var extra map[string]any
	_ = json.Unmarshal(meta.Extra, &extra)
	f := readProjectFoundation(meta, cfg, extra, parseTenderFiles(meta.TenderFiles, meta))
	scope := PlanState{ProjectFoundation: f}
	scope.readDocumentScope(extra)
	if !scope.SameLot() || scope.DocumentType == "business_response" {
		if _, ok := patch["schemeReview"]; ok {
			return nil, httpx.BadRequest("请先打开对应标段的技术标方案")
		}
		f.Rules = nil
	}
	if v, ok := asString(patch["outlineMode"]); ok && v != "" {
		active, _ := extra["activeDocument"].(map[string]any)
		if active["docType"] == "technical_plan" && v == "standalone-business" && cfg.OutlineMode != v {
			return nil, httpx.BadRequest("请单独创建商务文稿")
		}
		cfg.OutlineMode = v
	}
	if v, ok := asString(patch["outlineExpansionMode"]); ok && v != "" {
		cfg.OutlineExpansionMode = v
	}
	if v, ok := asString(patch["globalFactsMode"]); ok && v != "" {
		cfg.GlobalFactsMode = v
	}
	if v, ok := asString(patch["exportTemplateId"]); ok {
		cfg.ExportTemplateID = v
	}
	if v, ok := asString(patch["exportTemplateScope"]); ok && v != "" {
		cfg.ExportTemplateScope = v
	}
	if v, ok := asString(patch["bidAnalysisMode"]); ok && v != "" {
		cfg.BidAnalysisMode = v
	}
	if v, ok := asString(patch["bidSectionMode"]); ok && v != "" {
		cfg.BidSectionMode = v
	}
	if v, ok := asString(patch["bidFormatMode"]); ok {
		if v == "open" || v == "blind" {
			cfg.BidFormatMode = v
		}
	}
	if v, ok := asString(patch["modelPresetId"]); ok {
		cfg.ServiceTier = normalizeModelPresetID(v)
	} else if v, ok := asString(patch["serviceTier"]); ok {
		cfg.ServiceTier = normalizeModelPresetID(v)
	}
	if n, ok := asInt32(patch["targetPages"]); ok {
		if n < 0 {
			n = 0
		}
		cfg.TargetPages = n
	}
	if cfg.BidFormatMode == "" {
		cfg.BidFormatMode = "open"
	}
	cfg.ServiceTier = normalizeModelPresetID(cfg.ServiceTier)
	if ow, ok := patch["outlineWordControlOptions"].(map[string]any); ok {
		if n, ok := asInt32(ow["minimumWords"]); ok {
			cfg.MinimumWords = n
		}
		if n, ok := asInt32(ow["maximumWords"]); ok {
			cfg.MaximumWords = n
		}
		if n, ok := asInt32(ow["sectionWords"]); ok {
			cfg.SectionWords = n
		}
	}
	if opts, ok := patch["contentGenerationOptions"].(map[string]any); ok {
		if n, ok := asInt32(opts["imageQuantity"]); ok {
			cfg.ImageQuantity = n
		}
		if b, ok := opts["useAiImages"].(bool); ok {
			cfg.UseAiImages = b
		}
		if b, ok := opts["useMermaidImages"].(bool); ok {
			cfg.UseMermaidImages = b
		}
		if b, ok := opts["useHtmlImages"].(bool); ok {
			cfg.UseHtmlImages = b
		}
		if b, ok := opts["layoutCheck"].(bool); ok {
			cfg.LayoutCheck = b
		}
		if b, ok := opts["htmlImageOptimization"].(bool); ok {
			cfg.HtmlImageOptimization = 0
			if b {
				cfg.HtmlImageOptimization = 1
			}
		}
		if b, ok := opts["wordCountRepair"].(bool); ok {
			cfg.WordCountRepair = 0
			if b {
				cfg.WordCountRepair = 1
			}
		}
		if b, ok := opts["useSingleImageLayout"].(bool); ok {
			cfg.UseSingleImageLayout = b
		}
		if b, ok := opts["useImageTextLayout"].(bool); ok {
			cfg.UseImageTextLayout = b
		}
		if b, ok := opts["useThreeImagesLayout"].(bool); ok {
			cfg.UseThreeImagesLayout = b
		}
		if b, ok := opts["useFourImagesLayout"].(bool); ok {
			cfg.UseFourImagesLayout = b
		}
		if v, ok := asString(opts["tableRequirement"]); ok {
			cfg.TableRequirement = v
		}
	}

	if _, manual := patch["outlineWordControlOptions"]; manual && patch["targetPages"] == nil {
		cfg.TargetPages = 0
	}
	if cfg.OutlineMode != "standalone-business" {
		if r := f.Rules; r != nil {
			if v, ok := asString(patch["bidFormatMode"]); ok && v != r.Format {
				return nil, httpx.BadRequest("明暗标已在招标要求中确认，请先修正编制依据")
			}
			if n, ok := asInt32(patch["targetPages"]); ok && r.PageLimit > 0 && n > r.PageLimit {
				return nil, httpx.BadRequest("目标页数超过本标段页数上限")
			}
		}
		cfg.BidFormatMode, cfg.TargetPages = f.ApplyFormat(cfg.BidFormatMode, cfg.TargetPages)
	}
	if cfg.TargetPages > 0 {
		cfg.MinimumWords, cfg.MaximumWords = PageBudget(cfg.TargetPages, cfg.SectionWords)
	}
	if raw, ok := patch["schemeReview"]; ok {
		data, e := json.Marshal(raw)
		var review SchemeReview
		if e != nil || len(data) > 200000 || json.Unmarshal(data, &review) != nil || len(review.Focus) > 12000 {
			return nil, httpx.BadRequest("请检查方案设置")
		}
		st := PlanState{ProjectFoundation: f}
		if err := st.CheckDuration(review.Duration); err != nil {
			return nil, err
		}
		id, _ := asString(patch["documentId"])
		normalized, _ := json.Marshal(review)
		tag, e := s.pool.Exec(ctx, `UPDATE technical_plan_meta SET extra=jsonb_set(extra,'{schemeReview}',$3::jsonb,true),updated_at=now() WHERE project_id=$1 AND tenant_id=$2 AND COALESCE(active_document_id::text,'')=$4`, pid, tid, normalized, id)
		if e != nil {
			return nil, e
		}
		if tag.RowsAffected() != 1 {
			return nil, httpx.BadRequest("当前方案已切换，请刷新")
		}
		if len(patch) == 2 {
			view := GenerationConfigView(cfg)
			view["schemeReview"] = review
			return view, nil
		}
	}
	_, err = s.pool.Exec(ctx, `
UPDATE technical_plan_generation_config SET
  bid_analysis_mode = $3,
  bid_section_mode = $4,
  outline_mode = $5,
  outline_expansion_mode = $6,
  minimum_words = $7,
  maximum_words = $8,
  section_words = $9,
  global_facts_mode = $10,
  export_template_id = $11,
  export_template_scope = $12,
  use_ai_images = $13,
  use_mermaid_images = $14,
  use_html_images = $15,
  table_requirement = $16,
  image_quantity = $17,
  layout_check = $18,
  use_single_image_layout = $19,
  use_image_text_layout = $20,
  use_three_images_layout = $21,
  use_four_images_layout = $22,
  html_image_optimization = $23,
  word_count_repair = $24,
  bid_format_mode = $25,
  service_tier = $26,
  target_pages = $27,
  updated_at = now()
 WHERE project_id = $1 AND tenant_id = $2`,
		pid, tid,
		cfg.BidAnalysisMode, cfg.BidSectionMode,
		cfg.OutlineMode, cfg.OutlineExpansionMode,
		cfg.MinimumWords, cfg.MaximumWords, cfg.SectionWords,
		cfg.GlobalFactsMode, cfg.ExportTemplateID, cfg.ExportTemplateScope,
		cfg.UseAiImages, cfg.UseMermaidImages, cfg.UseHtmlImages,
		cfg.TableRequirement, cfg.ImageQuantity, cfg.LayoutCheck,
		cfg.UseSingleImageLayout, cfg.UseImageTextLayout,
		cfg.UseThreeImagesLayout, cfg.UseFourImagesLayout,
		cfg.HtmlImageOptimization, cfg.WordCountRepair,
		cfg.BidFormatMode, cfg.ServiceTier, cfg.TargetPages,
	)
	if err != nil {
		return nil, fmt.Errorf("保存生成配置失败: %w", err)
	}

	// 参考知识文档 ID 走 meta 独立列
	if ids, ok := patch["referenceKnowledgeDocumentIds"].([]any); ok {
		out := make([]string, 0, len(ids))
		for _, item := range ids {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		if err := s.q.UpdateTechnicalPlanReferenceKnowledge(ctx, store.UpdateTechnicalPlanReferenceKnowledgeParams{
			TenantID:                      tid,
			ProjectID:                     pid,
			ReferenceKnowledgeDocumentIds: out,
		}); err != nil {
			return nil, fmt.Errorf("保存参考知识失败: %w", err)
		}
	}

	view := GenerationConfigView(cfg)
	opts := view["contentGenerationOptions"].(map[string]any)
	patchOptions, _ := patch["contentGenerationOptions"].(map[string]any)
	extraOptions := make(map[string]any, 4)
	if value, ok := patchOptions["useKnowledge"].(bool); ok {
		extraOptions["useKnowledge"] = value
	}
	if value, ok := patchOptions["htmlImageTypes"].(string); ok {
		extraOptions["htmlImageTypes"] = value
	}
	// Persist the complete option view for old projects whose last save populated extra.
	for key, value := range opts {
		if _, submitted := patchOptions[key]; submitted {
			extraOptions[key] = value
		}
	}
	var saved []byte
	if len(extraOptions) != 0 {
		payload, err := json.Marshal(extraOptions)
		if err != nil {
			return nil, err
		}
		err = s.pool.QueryRow(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{contentGenerationOptions}',
    COALESCE(extra->'contentGenerationOptions', '{}'::jsonb) || $3::jsonb, true)
WHERE project_id = $1 AND tenant_id = $2
RETURNING extra->'contentGenerationOptions'
`, pid, tid, payload).Scan(&saved)
		if err != nil {
			return nil, fmt.Errorf("保存正文选项失败: %w", err)
		}
	} else {
		err := s.pool.QueryRow(ctx, `
SELECT extra->'contentGenerationOptions'
FROM technical_plan_meta WHERE project_id = $1 AND tenant_id = $2
`, pid, tid).Scan(&saved)
		if err != nil {
			return nil, err
		}
	}
	if len(saved) > 0 {
		if err := json.Unmarshal(saved, &opts); err != nil {
			return nil, fmt.Errorf("读取正文选项失败: %w", err)
		}
	}
	if cfg.BidFormatMode == "blind" || (f.Rules != nil && f.Rules.Monochrome) {
		opts["layoutCheck"] = true
	}
	view["contentGenerationOptions"] = opts
	return view, nil
}

// GenerationConfigView 转成前端 TechnicalPlanGenerationConfig 形状。
func GenerationConfigView(cfg store.TechnicalPlanGenerationConfig) map[string]any {
	bidFormatMode := cfg.BidFormatMode
	if bidFormatMode != "blind" {
		bidFormatMode = "open"
	}
	modelPresetID := normalizeModelPresetID(cfg.ServiceTier)
	targetPages := cfg.TargetPages
	if targetPages < 0 {
		targetPages = 0
	}
	return map[string]any{
		"bidAnalysisMode":      cfg.BidAnalysisMode,
		"bidSectionMode":       cfg.BidSectionMode,
		"bidFormatMode":        bidFormatMode,
		"modelPresetId":        modelPresetID,
		"targetPages":          targetPages,
		"outlineMode":          cfg.OutlineMode,
		"outlineExpansionMode": cfg.OutlineExpansionMode,
		"outlineWordControlOptions": map[string]any{
			"minimumWords": cfg.MinimumWords,
			"maximumWords": cfg.MaximumWords,
			"sectionWords": cfg.SectionWords,
		},
		"globalFactsMode":     cfg.GlobalFactsMode,
		"exportTemplateId":    cfg.ExportTemplateID,
		"exportTemplateScope": cfg.ExportTemplateScope,
		"contentGenerationOptions": map[string]any{
			"useAiImages":           cfg.UseAiImages,
			"useMermaidImages":      cfg.UseMermaidImages,
			"useHtmlImages":         cfg.UseHtmlImages,
			"tableRequirement":      cfg.TableRequirement,
			"imageQuantity":         cfg.ImageQuantity,
			"layoutCheck":           cfg.LayoutCheck,
			"useSingleImageLayout":  cfg.UseSingleImageLayout,
			"useImageTextLayout":    cfg.UseImageTextLayout,
			"useThreeImagesLayout":  cfg.UseThreeImagesLayout,
			"useFourImagesLayout":   cfg.UseFourImagesLayout,
			"htmlImageOptimization": cfg.HtmlImageOptimization != 0,
			"wordCountRepair":       cfg.WordCountRepair != 0,
		},
	}
}

func asString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func asInt32(v any) (int32, bool) {
	switch n := v.(type) {
	case float64:
		return int32(n), true
	case int:
		return int32(n), true
	case int32:
		return n, true
	case int64:
		return int32(n), true
	default:
		return 0, false
	}
}
