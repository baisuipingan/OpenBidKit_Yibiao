package outline

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"milobid-web/internal/service/agent"
)

const (
	initialFile          = "outline-initial.json"
	confirmedInitialFile = "outline-confirmed.json"
	allocationFile       = "outline-allocation.md"
	expandedFile         = "outline-expanded.json"
	wordAdjustmentID     = "word-adjustment"
	wordAdjustedFile     = "outline-word-adjusted.json"
	defaultSectionWords  = 3000
)

func generationStages(opts StartOptions) []agent.Stage {
	mode := "完整投标文件。按招标文件规定保留格式章节，区分技术正文、商务模版、目录、规则和页码、人工填写。"
	switch opts.Mode {
	case "standalone-technical":
		mode = "独立技术标。采用技术标的招标要求和评分项安排目录，商务材料只作为编制上下文。"
	case "standalone-business":
		mode = "独立商务标。覆盖资格、资信、承诺、报价等招标文件明示的商务要求，保留原有格式章节及填写方式。"
	}
	context := fmt.Sprintf("生成范围：%s\n招标原文：tender.md。\n目录最大层级：%d。\n", mode, opts.MaxLevels)
	if opts.ProjectName != "" {
		context += "项目名称：" + opts.ProjectName + "。\n"
	}
	if opts.MinimumWords > 0 || opts.MaximumWords > 0 || opts.SectionWords > 0 {
		context += fmt.Sprintf("正文设置：最少 %d 字，最多 %d 字，每个 AI 小节计划 %d 字，0 表示对应值未设置。\n",
			opts.MinimumWords, opts.MaximumWords, opts.SectionWords)
	}
	if opts.OriginalMarkdownPath != "" {
		context += "原方案在 original-plan.md，允许生成必要的补充章节覆盖招标要求。\n"
	}

	var stages []agent.Stage
	add := func(id, file, task string) {
		stages = append(stages, agent.Stage{
			ID: id, OutputFile: file, MaxRetries: 2,
			Prompt: context + task + knowledgeStageNote(opts, id) + "\n完成后使用工具写入 " + file + "，然后结束本阶段。",
		})
	}
	scoreNote := "本任务按招标文件要求组织目录，不建立评分分组。"
	if !opts.NoTechnicalScoreMode && opts.Mode != "standalone-business" {
		scoreTask := "读取招标原文，逐条记录技术评分事项、分值、定位及强制标题，按内容关系分组。缺少评分表时如实记录。输出 Markdown。"
		if strings.TrimSpace(opts.BidRequirements) != "" {
			scoreTask = "工作区已提供经人工核对的「评分办法与投标要求.md」。先直接读取该文件，以其技术评分事项、分值及强制要求为主干整理分组；仅当其中缺少强制章节标题或原文定位时，再用 grep 在 tender.md 中按需检索补充，无需通读整份 tender.md。缺少评分表时如实记录。输出 Markdown。"
		}
		add("score-analysis", AnalysisFile, scoreTask)
		scoreNote = "结合 score-analysis.md 中的评分分组、事项与原文引用。"
	}
	const schema = `目录 JSON 形状为 {"project_name":"招标项目名称","outline":[{"title":"章节名称","description":"本章应答要点","content_mode":"ai-generate","children":[]}] }。
章节标题不预写编号。叶子 content_mode 可选 ai-generate、template-fill、rule-page、directory-generate、manual-fill、other。父章节不填 content_mode。
rule-page 叶子附加 rule_basis，为 technical、business 或 both。商务模版章标题保留招标原件中的文字，便于匹配原版式。
每个 AI 小节 description 说明明确的应答要求。不要输出正文。仅写入合法 JSON。`
	initialInput := initialFile
	fixed := ""
	proposalFields := ""
	formatRules := ""
	if opts.Mode == "response-file" || opts.Mode == "standalone-business" {
		formatRules = `
在初始格式提取阶段，按招标原件条目的名称、顺序和层级编制目录。保留模板实际标题。将表单填写说明、签署位置、表格列名及页码要求留在条目 description 内，只提取原件明确列出的子目录。
商务或技术点对点应答表、偏离表和评分索引表逐行对应招标要求，使用 rule-page，并按实际覆盖范围填写 rule_basis。仅填写投标人资料、承诺内容等固定表单使用 template-fill。只有列出当前投标文件章节和页码的目录使用 directory-generate。`
	}
	if len(opts.WordSources) != 0 {
		formatRules += `
另读 tender-word-blocks.txt，使用其中的来源 ID 和 Word 块号定位原件。`
	}
	if len(opts.MarkdownSources) != 0 {
		formatRules += `
另读 tender-markdown-lines.txt。PDF 等没有 Word 原件的来源以 L 标记原文行号，取 L 后的整数作为位置。`
	}
	if len(opts.WordSources) != 0 || len(opts.MarkdownSources) != 0 {
		formatRules += `
发现原件给出的投标格式时，输出 basis: "format-template" 和 format_scope 数组，每个范围用 {"source":"来源 ID","start":起始位置,"end":结束后第一个位置}。每个目录条目都给出同样结构的 source，start 指到标题。父子范围包含，同级范围互不重叠。只有原件中没有投标格式时，输出 basis: "response-requirements"、format_scope: null 和平铺的一级目录，省略 source 和 post_award。`
	}
	if opts.ReviewSelection != nil {
		initialInput = confirmedInitialFile
		proposalFields = "一级节点给出 attr，取通用、商务/资信、技术、其他、目录、报价、业绩之一。只在确定是中标后使用时设置 post_award:true。"
		fixed = " \n" + confirmedInitialFile + " 仅含用户确认的章节。保留其标题、顺序及商务叶子的处理方式，不加入被排除的一级章节。仅在已选的 AI 写作章节下增加必要小节。"
	}
	technicalExpansion := ""
	if opts.ReviewSelection != nil && opts.Mode != "standalone-business" && opts.MaxLevels > 1 {
		technicalExpansion = "\n初始阶段的格式提取规则只约束从招标原件取得的目录。招标文件列出一级目录或以整章计分时，仍可在已确认的 AI 写作技术章节下新增子目录。招标文件明确限制章内分节或层级时遵守该限制。将有独立应答内容的小节写成实际的 children 节点。"
		if opts.OriginalMarkdownPath != "" {
			technicalExpansion += "读取 original-plan.md，把适合当前招标要求的原方案技术章节放入相应 AI 写作技术分支，保留这些章节的原标题及相对次序，并为原方案未覆盖的应答要点补充小节。"
		}
		if target := targetAILeafCount(opts); target > 0 {
			technicalExpansion += fmt.Sprintf("整份目录中 AI 生成叶子节点的字数编排目标约为 %d 个，含已确认且无需扩展的 AI 叶子。优先保障招标要求和小节质量。", target)
		}
	}
	add("initial-outline", initialFile,
		"编制初始目录，确定一级章节次序及直接承接的模版或目录页。以招标文件明确要求为准。"+scoreNote+"\n"+schema+proposalFields+formatRules)
	add("leaf-allocation", allocationFile,
		"读取 "+initialInput+"。为各需撰写正文的章节拟定叶子分布，结合已配置字数、内容分量和评分覆盖，不改变商务模版结构。输出 Markdown。"+scoreNote+fixed+technicalExpansion)
	add("children-generation", expandedFile,
		"读取 "+initialInput+" 和 outline-allocation.md，按分配生成实际子目录。保持各类投标文件的既定版式要求。"+scoreNote+"\n"+schema+fixed+technicalExpansion)
	if opts.hasWordAdjustment() {
		stages = append(stages, agent.Stage{ID: wordAdjustmentID, OutputFile: wordAdjustedFile, MaxRetries: 0, FallbackOnError: true})
	}
	add("outline-review", OutlineFile,
		"读取 outline-expanded.json，对照招标原文复核章节、覆盖、正文方式和层级。修正重复或遗漏，写出完整最终目录。"+scoreNote+"\n"+schema+fixed+technicalExpansion)
	return stages
}

func targetAILeafCount(opts StartOptions) int {
	sectionWords := float64(opts.SectionWords)
	if sectionWords <= 0 {
		sectionWords = defaultSectionWords
	}
	minimum, maximum := float64(opts.MinimumWords), float64(opts.MaximumWords)
	switch {
	case minimum > 0 && maximum > 0:
		return int(math.Ceil((minimum + maximum) / 2 / sectionWords))
	case maximum > 0:
		return max(1, int(math.Floor(maximum/sectionWords))-2)
	case minimum > 0:
		return int(math.Ceil(minimum/sectionWords)) + 2
	default:
		return 0
	}
}

func StageTitle(id string) string {
	switch id {
	case originalOutlineStage:
		return "提取原方案目录"
	case "score-analysis":
		return "分析技术评分要求"
	case "initial-outline":
		return "编制一级目录"
	case "leaf-allocation":
		return "分配正文小节"
	case "children-generation":
		return "编制子目录"
	case wordAdjustmentID:
		return "核对 AI 小节数量"
	case "outline-review":
		return "复核完整目录"
	default:
		return ""
	}
}

func NormalizeLevels(levels int) int {
	if levels <= 0 {
		return 6
	}
	return min(levels, 6)
}

func validateFinalOutline(workspace string, maxLevels int) error {
	_, err := readStageOutline(workspace, OutlineFile, maxLevels)
	return err
}

func readStageOutline(workspace, name string, maxLevels int) ([]rawNode, error) {
	raw, err := readWorkspaceFile(workspace, name)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Outline []rawNode `json:"outline"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("目录 JSON 无法读取: %w", err)
	}
	var validate func([]rawNode, int) error
	validate = func(nodes []rawNode, level int) error {
		for _, node := range nodes {
			if strings.TrimSpace(node.Title) == "" {
				return fmt.Errorf("目录包含空标题")
			}
			if level > maxLevels {
				return fmt.Errorf("目录层级超过 %d 级", maxLevels)
			}
			if err := validate(node.Children, level+1); err != nil {
				return err
			}
		}
		return nil
	}
	if len(payload.Outline) == 0 {
		return nil, fmt.Errorf("目录为空")
	}
	return payload.Outline, validate(payload.Outline, 1)
}
