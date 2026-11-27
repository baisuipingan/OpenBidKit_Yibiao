package content

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/imageplan"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

const (
	SectionPlanVersion = 6
	PlanningStageID    = "content-planning"
	planningInput      = "content-planning-input.json"
	planningResult     = "content-planning-result.json"
	planningAccepted   = ".content-planning-accepted.json"
)

type PlanningOptions struct {
	Overview string
	Outline  []Section
	Existing map[string]SectionPlanState
	// Fixed per-section targets apply when no total budget was configured.
	TotalWords     int
	ReuseExisting  bool
	ImageOptions   *imageplan.Options
	RetainedImages *imageplan.Plan
	HTMLImageTypes string
}

type SectionPlanState struct {
	Version          int         `json:"plan_version"`
	Plan             SectionPlan `json:"plan"`
	TableRequirement string      `json:"table_requirement,omitempty"`
	UpdatedAt        time.Time   `json:"updated_at"`
}

type SectionPlan struct {
	WritingFocus string `json:"writing_focus"`
	TargetWords  int    `json:"target_words"`
	ImageScore   int    `json:"image_suitability_score"`
	ImageNeeded  bool   `json:"image_needed"`
	Knowledge    struct {
		IDs []string `json:"item_ids"`
	} `json:"knowledge"`
	Table struct {
		Needed  bool   `json:"needed"`
		Purpose string `json:"purpose"`
	} `json:"table"`
}

type planningInputData struct {
	Overview         string                      `json:"overview"`
	Outline          []Section                   `json:"outline"`
	Targets          []Section                   `json:"targets"`
	Existing         map[string]SectionPlanState `json:"existing_plans"`
	Reused           map[string]SectionPlanState `json:"reused_plans,omitempty"`
	Knowledge        []KnowledgeSource           `json:"knowledge"`
	TableRequirement string                      `json:"table_requirement"`
	FactRule         string                      `json:"fact_rule"`
	WordBudget       int                         `json:"word_budget"`
	ImageNodes       map[string]bool             `json:"image_nodes,omitempty"` // Before planning assigned images.
	ImageOptions     *imageplan.Options          `json:"image_options,omitempty"`
	RetainedImages   *imageplan.Plan             `json:"retained_images,omitempty"`
	HTMLImageTypes   string                      `json:"html_image_types,omitempty"`
}

type planningCheckpoint struct {
	InputHash string
	Plans     map[string]SectionPlanState
	Images    *imageplan.Plan `json:",omitempty"`
}

const planningPrompt = `先为本轮技术正文完成基础编排。读 tender.md、content-planning-input.json 和相关参考材料。目录层级、已有编排、目标小节、可选知识条目和全文要求均在输入中。只为 targets 编排，每节使用原 nodeId。reused_plans 中已有的安排由程序复用，无需重新提交。不要在本阶段撰写正文或生成图片。
写入 content-planning-result.json，结构为 {"plans":[{"id":"目标小节 ID","content_plan":{"writing_focus":"1 至 2 句写作重点","target_words":350,"knowledge":{"item_ids":[]},"table":{"needed":true,"purpose":"岗位与交付成果对照"},"image_suitability_score":7}}]}。
word_budget 大于 0 时，按各节重要程度分配正整数 target_words，程序会校正合计。word_budget 为 0 时，按目标小节的 targetWords 填写 target_words。writing_focus 要具体并避免重复或虚构事实。按照 fact_rule 处理材料里缺少的信息。知识条目 ID 只能使用输入中已选资料提供的 ID。仅在清楚表达对照、参数、责任等内容时建议表格，table.needed=false 时 purpose 为空。table_requirement=none 时所有表格标为不需要。配图评分是 0 至 10 的整数。0 表示本节不适合配图，10 表示配图很有助于理解。结合标题、说明、写作重点和招标要求判断，纯装饰图不应给高分。程序根据评分和配置分配配图名额。全部目标都需要一条结果。`

func planningInputFromStart(opts StartOptions) ([]byte, error) {
	plan := opts.Planning
	input := planningInputData{
		Overview: plan.Overview, Outline: plan.Outline, Targets: slices.Clone(opts.Sections),
		Existing: plan.Existing, WordBudget: plan.TotalWords,
		TableRequirement: opts.TableRequirement, FactRule: contentFactRule(opts.GlobalFactsMode),
		ImageOptions: plan.ImageOptions, RetainedImages: plan.RetainedImages, HTMLImageTypes: plan.HTMLImageTypes,
	}
	if len(input.Outline) == 0 {
		input.Outline = input.Targets
	}
	for i := range input.Targets {
		input.Targets[i].KnowledgeRefs = slices.Clone(input.Targets[i].KnowledgeRefs)
		for j := range input.Targets[i].KnowledgeRefs {
			input.Targets[i].KnowledgeRefs[j].Content = ""
		}
	}
	if catalog := opts.KnowledgeFiles[KnowledgeCatalogFile]; len(catalog) > 0 {
		if err := json.Unmarshal(catalog, &input.Knowledge); err != nil {
			return nil, fmt.Errorf("读取正文编排知识目录：%w", err)
		}
	}
	if plan.ReuseExisting {
		available := planningKnowledgeIDs(input)
		generated := make([]Section, 0, len(input.Targets))
		input.Reused = make(map[string]SectionPlanState)
		for _, section := range input.Targets {
			saved, ok := input.Existing[section.NodeID]
			if !ok || saved.Version != SectionPlanVersion || saved.TableRequirement != input.TableRequirement ||
				strings.TrimSpace(saved.Plan.WritingFocus) == "" || saved.Plan.TargetWords <= 0 ||
				saved.Plan.ImageScore < 0 || saved.Plan.ImageScore > 10 {
				generated = append(generated, section)
				continue
			}
			saved.Plan.Knowledge.IDs = slices.DeleteFunc(slices.Clone(saved.Plan.Knowledge.IDs), func(id string) bool { return !available[id] })
			if saved.Plan.Knowledge.IDs == nil {
				saved.Plan.Knowledge.IDs = []string{}
			}
			input.Reused[section.NodeID] = saved
		}
		input.Targets = generated
	}
	if plan.TotalWords > 0 && len(input.Targets) > 0 {
		input.WordBudget = max(len(input.Targets), int((int64(plan.TotalWords)*int64(len(input.Targets))+int64(len(input.Outline)/2))/int64(len(input.Outline))))
	} else {
		input.WordBudget = 0
	}
	return json.MarshalIndent(input, "", "  ")
}

func readPlanningInput(root *os.Root) (planningInputData, string, error) {
	var input planningInputData
	data, err := root.ReadFile(planningInput)
	if err != nil {
		return input, "", err
	}
	err = json.Unmarshal(data, &input)
	return input, storage.HashBytes(data), err
}

func loadAcceptedPlanning(root *os.Root, hash string) (*planningCheckpoint, error) {
	raw, err := root.ReadFile(planningAccepted)
	if err != nil {
		return nil, err
	}
	var saved planningCheckpoint
	if err := json.Unmarshal(raw, &saved); err != nil {
		return nil, err
	}
	if saved.InputHash != hash || len(saved.Plans) == 0 {
		return nil, fmt.Errorf("正文编排的原始输入已变更，请重新生成")
	}
	return &saved, nil
}

func saveAcceptedPlanning(root *os.Root, checkpoint planningCheckpoint) error {
	data, err := json.Marshal(checkpoint)
	if err != nil {
		return err
	}
	// Reuse the workspace's atomic replace for an accepted planning checkpoint.
	return replaceWorkspaceFile(root, planningAccepted, data)
}

func planSectionIllustrations(input planningInputData, plans map[string]SectionPlanState) (*imageplan.Plan, error) {
	if input.ImageOptions == nil {
		return nil, nil
	}
	options := *input.ImageOptions
	options.SuitabilityScores = make(map[string]int, len(plans))
	for id, state := range plans {
		options.SuitabilityScores[id] = state.Plan.ImageScore
		state.Plan.ImageNeeded = false
		plans[id] = state
	}
	images, err := imageplan.Build(options)
	if err != nil {
		return nil, err
	}
	for _, assignment := range images.Allocations {
		state := plans[assignment.NodeID]
		state.Plan.ImageNeeded = len(assignment.Groups) > 0
		plans[assignment.NodeID] = state
	}
	return images.WithRetained(input.RetainedImages), nil
}

func planningKnowledgeIDs(input planningInputData) map[string]bool {
	allowed := make(map[string]bool)
	for _, document := range input.Knowledge {
		for _, item := range document.Items {
			allowed[item.ID] = true
		}
	}
	for _, target := range input.Targets {
		for _, reference := range target.KnowledgeRefs {
			allowed[reference.ID] = true
		}
	}
	return allowed
}

func acceptPlanning(root *os.Root, input planningInputData, hash string, plans map[string]SectionPlanState) error {
	if plans == nil {
		plans = make(map[string]SectionPlanState, len(input.Reused))
	}
	maps.Copy(plans, input.Reused)
	images, err := planSectionIllustrations(input, plans)
	if err != nil {
		return err
	}
	return saveAcceptedPlanning(root, planningCheckpoint{InputHash: hash, Plans: plans, Images: images})
}

func validatePlanning(input planningInputData, raw []byte) (map[string]SectionPlanState, error) {
	type rawPlan struct {
		WritingFocus string `json:"writing_focus"`
		TargetWords  *int   `json:"target_words"`
		ImageScore   *int   `json:"image_suitability_score"`
		Knowledge    *struct {
			IDs []string `json:"item_ids"`
		} `json:"knowledge"`
		Table *struct {
			Needed  *bool   `json:"needed"`
			Purpose *string `json:"purpose"`
		} `json:"table"`
	}
	var payload struct {
		Plans []struct {
			ID   string  `json:"id"`
			Plan rawPlan `json:"content_plan"`
		} `json:"plans"`
	}
	decoder := json.NewDecoder(bytes.NewReader(cleanJSON(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("正文编排格式无效：%w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("正文编排 JSON 后存在多余内容")
	}
	if len(payload.Plans) != len(input.Targets) {
		return nil, fmt.Errorf("正文编排应覆盖 %d 个目标小节，收到 %d 项", len(input.Targets), len(payload.Plans))
	}

	allowed := planningKnowledgeIDs(input)
	targets := make(map[string]Section, len(input.Targets))
	for _, target := range input.Targets {
		targets[target.NodeID] = target
	}
	plans := make(map[string]SectionPlanState, len(targets))
	now := time.Now().UTC()
	for _, item := range payload.Plans {
		section, exists := targets[item.ID]
		if !exists || plans[item.ID].Version != 0 {
			return nil, fmt.Errorf("正文编排含未知或重复目标 %q", item.ID)
		}
		raw := item.Plan
		focus := strings.TrimSpace(raw.WritingFocus)
		if focus == "" || len([]rune(focus)) > 1200 || raw.TargetWords == nil || *raw.TargetWords < 0 || *raw.TargetWords > 10_000_000 ||
			raw.ImageScore == nil || *raw.ImageScore < 0 || *raw.ImageScore > 10 ||
			raw.Knowledge == nil || raw.Knowledge.IDs == nil ||
			raw.Table == nil || raw.Table.Needed == nil || raw.Table.Purpose == nil {
			return nil, fmt.Errorf("小节「%s」的写作重点、字数、配图评分、资料或表格编排无效", section.Title)
		}
		if input.WordBudget > 0 && *raw.TargetWords == 0 {
			return nil, fmt.Errorf("小节「%s」需要正整数目标字数", section.Title)
		}
		seen := make(map[string]bool)
		for _, id := range raw.Knowledge.IDs {
			if !allowed[id] || seen[id] {
				return nil, fmt.Errorf("小节「%s」引用了未知或重复的知识条目 %q", section.Title, id)
			}
			seen[id] = true
		}
		plan := SectionPlan{WritingFocus: focus, TargetWords: *raw.TargetWords, ImageScore: *raw.ImageScore, ImageNeeded: input.ImageNodes[item.ID]}
		plan.Knowledge.IDs = raw.Knowledge.IDs
		plan.Table.Needed = *raw.Table.Needed && input.TableRequirement != "none"
		if plan.Table.Needed {
			plan.Table.Purpose = strings.TrimSpace(*raw.Table.Purpose)
			if plan.Table.Purpose == "" || len([]rune(plan.Table.Purpose)) > 500 {
				return nil, fmt.Errorf("小节「%s」需说明表格用途", section.Title)
			}
		}
		plans[item.ID] = SectionPlanState{Version: SectionPlanVersion, Plan: plan, TableRequirement: input.TableRequirement, UpdatedAt: now}
	}
	applyPlanningTargets(input, plans)
	return plans, nil
}

func applyPlanningTargets(input planningInputData, plans map[string]SectionPlanState) {
	var weights int64
	for _, state := range plans {
		weights += int64(state.Plan.TargetWords)
	}
	type allocation struct {
		id        string
		remainder int64
	}
	var remainders []allocation
	assigned := 0
	for _, section := range input.Targets {
		state := plans[section.NodeID]
		if input.WordBudget == 0 {
			state.Plan.TargetWords = section.TargetWords
		} else {
			numerator := int64(input.WordBudget-len(plans)) * int64(state.Plan.TargetWords)
			state.Plan.TargetWords = 1 + int(numerator/weights)
			remainders = append(remainders, allocation{section.NodeID, numerator % weights})
			assigned += state.Plan.TargetWords
		}
		plans[section.NodeID] = state
	}
	sort.SliceStable(remainders, func(i, j int) bool { return remainders[i].remainder > remainders[j].remainder })
	for i := 0; i < input.WordBudget-assigned; i++ {
		id := remainders[i].id
		state := plans[id]
		state.Plan.TargetWords++
		plans[id] = state
	}

	quota := -1
	switch input.TableRequirement {
	case "none":
		quota = 0
	case "light":
		quota = len(input.Outline) / 5
	case "moderate":
		quota = len(input.Outline) * 2 / 5
	}
	if quota < 0 {
		return
	}
	for id, state := range input.Existing {
		if _, inRun := plans[id]; !inRun && state.Plan.Table.Needed {
			quota = max(0, quota-1)
		}
	}
	var candidates []string
	for _, section := range input.Targets {
		if plans[section.NodeID].Plan.Table.Needed {
			candidates = append(candidates, section.NodeID)
		}
	}
	if quota >= len(candidates) {
		return
	}
	keep := make(map[string]bool, quota)
	for i := 0; i < quota; i++ {
		keep[candidates[(2*i+1)*len(candidates)/(2*quota)]] = true
	}
	for _, id := range candidates {
		if !keep[id] {
			state := plans[id]
			state.Plan.Table.Needed = false
			state.Plan.Table.Purpose = ""
			plans[id] = state
		}
	}
}

func applySectionPlans(input planningInputData, pending []Section, plans map[string]SectionPlanState) []Section {
	result := slices.Clone(pending)
	sources := make(map[string]KnowledgeRef)
	for _, document := range input.Knowledge {
		for _, item := range document.Items {
			sources[item.ID] = KnowledgeRef{ID: item.ID, Title: item.Title, Resume: item.Summary, Source: document.Name, File: document.File}
		}
	}
	for i := range result {
		section := &result[i]
		plan := plans[section.NodeID].Plan
		section.Description = strings.TrimSpace(section.Description + "\n\n编排重点：" + plan.WritingFocus)
		section.TargetWords = plan.TargetWords
		section.TablePlan = "本节用段落或列表组织数据；配图布局及需保留的原方案材料按原规则处理。"
		if plan.Table.Needed {
			section.TablePlan = "本节的数据表格用途：" + plan.Table.Purpose
		}
		section.KnowledgeRefs = slices.Clone(section.KnowledgeRefs)
		for _, id := range plan.Knowledge.IDs {
			ref, exists := sources[id]
			if exists && ref.File != "" && !slices.ContainsFunc(section.KnowledgeRefs, func(existing KnowledgeRef) bool { return existing.ID == id }) {
				section.KnowledgeRefs = append(section.KnowledgeRefs, ref)
			}
		}
	}
	return result
}

func addContentPlanning(opts StartOptions, pending []Section, prepareContent map[string][]byte,
	stages []agent.Stage, validators map[string]agent.StageValidator, preparers map[string]agent.StagePreparer,
	generateStage string, prompt PromptOptions, planned *atomic.Bool) ([]agent.Stage, error) {
	if len(pending) == 0 {
		return stages, nil
	}
	if opts.Resume != nil {
		root, err := os.OpenRoot(opts.Resume.WorkspaceDir)
		if err != nil {
			return nil, err
		}
		_, statErr := root.Stat(planningInput)
		root.Close()
		if os.IsNotExist(statErr) {
			return stages, nil
		}
		if statErr != nil {
			return nil, statErr
		}
	} else if opts.Planning == nil {
		return stages, nil
	} else {
		raw, err := planningInputFromStart(opts)
		if err != nil {
			return nil, err
		}
		prepareContent[planningInput] = raw
	}
	planned.Store(false)
	wait := func(ctx context.Context) error {
		if opts.Ready != nil {
			select {
			case <-opts.Ready:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return ctx.Err()
	}
	preparers[PlanningStageID] = func(ctx context.Context, directory, _ string, _ *agent.StageAnswer) (agent.StagePreparation, error) {
		if err := wait(ctx); err != nil {
			return agent.StagePreparation{}, err
		}
		root, err := os.OpenRoot(directory)
		if err != nil {
			return agent.StagePreparation{}, err
		}
		defer root.Close()
		input, hash, err := readPlanningInput(root)
		if err != nil {
			return agent.StagePreparation{}, err
		}
		if _, err := loadAcceptedPlanning(root, hash); !os.IsNotExist(err) {
			return agent.StagePreparation{Skip: err == nil}, err
		}
		if len(input.Targets) == 0 {
			err := acceptPlanning(root, input, hash, nil)
			return agent.StagePreparation{Skip: err == nil}, err
		}
		if opts.OnPlanning != nil {
			err = opts.OnPlanning(ctx, filepath.Base(directory), len(input.Targets)+len(input.Reused), nil, nil, "")
		}
		return agent.StagePreparation{}, err
	}
	validators[PlanningStageID] = func(ctx context.Context, directory string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		root, err := os.OpenRoot(directory)
		if err != nil {
			return err
		}
		defer root.Close()
		input, hash, err := readPlanningInput(root)
		if err != nil {
			return err
		}
		response, err := root.ReadFile(planningResult)
		if err != nil {
			return fmt.Errorf("正文编排结果尚未写入：%w", err)
		}
		plans, err := validatePlanning(input, response)
		if err != nil {
			return err
		}
		return acceptPlanning(root, input, hash, plans)
	}
	preparers[generateStage] = func(ctx context.Context, directory, _ string, _ *agent.StageAnswer) (agent.StagePreparation, error) {
		if err := wait(ctx); err != nil {
			return agent.StagePreparation{}, err
		}
		root, err := os.OpenRoot(directory)
		if err != nil {
			return agent.StagePreparation{}, err
		}
		defer root.Close()
		input, hash, err := readPlanningInput(root)
		if err != nil {
			return agent.StagePreparation{}, err
		}
		checkpoint, err := loadAcceptedPlanning(root, hash)
		if err != nil {
			return agent.StagePreparation{}, err
		}
		for _, section := range pending {
			if _, ok := checkpoint.Plans[section.NodeID]; !ok {
				return agent.StagePreparation{}, fmt.Errorf("正文编排缺少小节「%s」", section.Title)
			}
		}
		if opts.OnPlanning != nil {
			if err := opts.OnPlanning(ctx, filepath.Base(directory), len(input.Targets)+len(input.Reused), checkpoint.Plans, checkpoint.Images, input.HTMLImageTypes); err != nil {
				return agent.StagePreparation{}, err
			}
		}
		planned.Store(true)
		nextPrompt := prompt
		nextPrompt.Sections = applySectionPlans(input, pending, checkpoint.Plans)
		if checkpoint.Images != nil {
			selected := make(map[string]bool, len(pending))
			for _, section := range pending {
				selected[section.NodeID] = true
			}
			nextPrompt.ImagePlan = checkpoint.Images.ForSections(selected).ContentPrompt(input.HTMLImageTypes)
		}
		return agent.StagePreparation{Prompt: BuildPrompt(nextPrompt)}, nil
	}
	return append(stages, agent.Stage{ID: PlanningStageID, Prompt: planningPrompt, OutputFile: planningResult,
		MaxRetries: 1, Tools: []string{"read", "write", "edit", "grep", "ls", "find"}}), nil
}
