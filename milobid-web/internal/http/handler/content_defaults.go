package handler

import (
	"encoding/json"
	"fmt"
	"strings"

	"milobid-web/internal/service"
	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/imageplan"
)

// applyContentPlanDefaults 在请求未带字数/事实时，从已保存的技术方案状态补齐。
func applyContentPlanDefaults(req *generateRequest, state *service.PlanState) string {
	if req == nil || state == nil {
		return ""
	}

	if req.TotalWords <= 0 {
		req.TotalWords = firstPositiveInt(
			mapInt(state.OutlineWordControlSnapshot, "minimumWords"),
			mapInt(state.OutlineWordControlSnapshot, "maximumWords"),
			mapInt(state.OutlineWordControlOptions, "minimumWords"),
			mapInt(state.OutlineWordControlOptions, "maximumWords"),
		)
	}
	// 有全文总量时由 collectSections 按叶子均分，不要用 sectionWords 覆盖成「每节 500×叶子数」。
	if req.TotalWords <= 0 && req.TargetWordsPerSection <= 0 {
		req.TargetWordsPerSection = firstPositiveInt(
			mapInt(state.OutlineWordControlSnapshot, "sectionWords"),
			mapInt(state.OutlineWordControlOptions, "sectionWords"),
		)
	}
	if req.KnowledgeDocumentIDs == nil {
		req.KnowledgeDocumentIDs = append([]string(nil), state.ReferenceKnowledgeIDs...)
	}
	if req.TableRequirement == "" {
		req.TableRequirement, _ = state.ContentGenerationOptions["tableRequirement"].(string)
	}
	if enabled, ok := state.ContentGenerationOptions["useKnowledge"].(bool); ok && !enabled {
		req.DisableKnowledge = true
	}
	if !req.DisableImages && req.TotalImages <= 0 && req.ImageQuantityPercent == nil {
		percent := mapInt(state.ContentGenerationOptions, "imageQuantity")
		req.ImageQuantityPercent = &percent
		kinds := []struct{ key, kind string }{
			{"useAiImages", imageplan.KindAI}, {"useMermaidImages", imageplan.KindMermaid}, {"useHtmlImages", imageplan.KindHTML},
		}
		if req.EnabledImageKinds == nil {
			for _, entry := range kinds {
				if enabled, _ := state.ContentGenerationOptions[entry.key].(bool); enabled {
					req.EnabledImageKinds = append(req.EnabledImageKinds, entry.kind)
				}
			}
		}
		req.DisableImages = len(req.EnabledImageKinds) == 0
	}

	return contentFactsMarkdown(state)
}

func contentFactsMarkdown(state *service.PlanState) string {
	scheme := formatGlobalFactsMarkdown(state.GlobalFacts)
	if !state.ProjectFoundation.Ready() {
		return scheme + state.CompilationInstructions()
	}
	facts := "## 已确认的项目工程事实（约束方案承诺）\n" + state.ProjectFoundation.Facts
	if scheme != "" {
		facts += "\n\n## 当前方案的编写口径\n" + scheme
	}
	return facts + state.CompilationInstructions()
}

func imageCountForSections(req generateRequest, sections int) int {
	if req.ImageQuantityPercent == nil {
		return req.TotalImages
	}
	percent := max(0, min(100, *req.ImageQuantityPercent))
	return sections * percent / 100
}

func contentSectionSet(sections []content.Section) map[string]bool {
	selected := make(map[string]bool, len(sections))
	for _, section := range sections {
		selected[section.NodeID] = true
	}
	return selected
}

func startContentImagePlan(req generateRequest, state *service.PlanState, sections []content.Section) (*service.ContentImagePlan, error) {
	if req.UseSavedImageLayouts && !req.DisableImages && len(req.NodeIDs) > 0 {
		previous, err := service.SavedContentImagePlan(state.ContentGenerationTask)
		if err != nil {
			return nil, err
		}
		if previous != nil {
			return previous, nil
		}
	}
	snapshot := &service.ContentImagePlan{HTMLTypes: contentHTMLImageTypes(state)}
	count := imageCountForSections(req, len(sections))
	if req.DisableImages || count <= 0 {
		return snapshot, nil
	}
	plan, err := planSectionImages(req, state, sections, count)
	if err != nil {
		return nil, err
	}
	snapshot.Plan = *plan
	return snapshot, nil
}

// 与生成设置页中未保存过图片类型的项目使用同一默认值。
const defaultHTMLImageTypes = "甘特图、进度网络图、组织架构图、泳道图、RACI 职责矩阵、风险矩阵、系统架构与拓扑图、WBS 工作分解结构图、鱼骨图、柱状图、折线图、饼图"

func sectionImageOptions(req generateRequest, state *service.PlanState, sections []content.Section, count int) imageplan.Options {
	planSections := make([]imageplan.Section, 0, len(sections))
	for _, section := range sections {
		planSections = append(planSections, imageplan.Section{
			NodeID: section.NodeID, Title: section.Title, Level: section.Level,
			Description: section.Description, TargetWords: section.TargetWords,
		})
	}
	options := imageplan.Options{
		Sections: planSections, TotalImages: count, EnabledKinds: req.EnabledImageKinds,
		AIPercent: req.AIPercent, MaxPerSection: req.MaxImagesPerSection,
	}
	if req.UseSavedImageLayouts {
		quantity := mapInt(state.ContentGenerationOptions, "imageQuantity")
		if req.ImageQuantityPercent != nil {
			quantity = *req.ImageQuantityPercent
		}
		enabled := make(map[string]bool, 4)
		for layout, option := range map[string]string{
			imageplan.LayoutSingle: "useSingleImageLayout", imageplan.LayoutImageText: "useImageTextLayout",
			imageplan.LayoutThreeImages: "useThreeImagesLayout", imageplan.LayoutFourImages: "useFourImagesLayout",
		} {
			if value, ok := state.ContentGenerationOptions[option].(bool); ok {
				enabled[layout] = value
			}
		}
		options.LayoutShares = imageplan.ResolveLayoutShares(quantity, enabled)
	}
	return options
}

func planSectionImages(req generateRequest, state *service.PlanState, sections []content.Section, count int) (*imageplan.Plan, error) {
	return imageplan.Build(sectionImageOptions(req, state, sections, count))
}

func contentHTMLImageTypes(state *service.PlanState) string {
	types, ok := state.ContentGenerationOptions["htmlImageTypes"].(string)
	if !ok {
		types = defaultHTMLImageTypes
	}
	return strings.TrimSpace(types)
}

func contentImagePlanPrompt(plan *imageplan.Plan, types string) string {
	return plan.ContentPrompt(types)
}

func formatGlobalFactsMarkdown(facts []any) string {
	if len(facts) == 0 {
		return ""
	}
	var b strings.Builder
	for _, item := range facts {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		title, _ := m["title"].(string)
		content, _ := m["content"].(string)
		title = strings.TrimSpace(title)
		content = strings.TrimSpace(content)
		if title == "" && content == "" {
			continue
		}
		if title != "" {
			b.WriteString("## ")
			b.WriteString(title)
			b.WriteString("\n\n")
		}
		if content != "" {
			b.WriteString(content)
			b.WriteString("\n\n")
		}
	}
	return strings.TrimSpace(b.String())
}

func mapInt(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case int:
		return v
	case int32:
		return int(v)
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		i, _ := v.Int64()
		return int(i)
	case string:
		var n int
		_, _ = fmt.Sscanf(strings.TrimSpace(v), "%d", &n)
		return n
	default:
		return 0
	}
}

func firstPositiveInt(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}
