package outline

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/textutil"
)

const (
	originalOutlineStage = "extract-original-outline"
	originalOutlineFile  = "original-outline-headings.json"
	originalPlanInput    = "original-plan.md"
)

func originalOnlyStage(mode string) agent.Stage {
	product := "完整投标文件"
	contentModes := "叶子 content_mode 选择 ai-generate、template-fill、rule-page、directory-generate、manual-fill 或 other。rule-page 的 rule_basis 选择 technical、business 或 both。父节点不填 content_mode。"
	switch mode {
	case "standalone-technical":
		product = "技术标独立成册"
		contentModes = "技术正文叶子的 content_mode 为 ai-generate。本模式不会提取商务模版，请勿提交 template-fill。目录、规则表、人工填写及其他特殊章节保留各自的处理方式。rule-page 的 rule_basis 选择 technical、business 或 both。父节点不填 content_mode。"
	case "standalone-business":
		product = "商务标独立成册"
	}
	return agent.Stage{
		ID: originalOutlineStage, OutputFile: originalOutlineFile, MaxRetries: 2,
		Prompt: fmt.Sprintf(`从 original-plan.md 提取已有正文的完整目录，并回查原文补齐漏项。先用 nl -ba 查看原文行号。
本次生成类型为 %s，只用于确定已有叶子的处理方式。目录来源仅限原方案，保留所有真实章节的原标题、次序和父子层级。即使章下只有一个小节也要保留。不得补充外部要求、合并同名章、拆分节点或为了字数增删章节。
文档封面、独立目录页、页眉页脚和正文中的项目列表不作为章节。含有 Markdown 标题标记的非正文行，逐行列入 excluded_lines。每个带 Markdown 标题标记的正文标题必须单独提交。结合正文判断没用标题样式的标题和它们在同一层级体系中的位置。
每条 line 是原文标题的行号，从 1 开始。title 抄录原标题文字，去除原编号和格式标记。level 为原文层级。Markdown 和 Word 样式已明确的层级由程序从源材料确定，无标题样式的段落根据原文上下文推断，范围 1 到 6。精确保留实际顺序和标题，即使标题文字重复。description 只概括原章节已有内容。
%s
将完整结果写入 original-outline-headings.json。示例为 {"headings":[{"line":7,"level":1,"title":"施工部署","description":"原文已有内容"}],"excluded_lines":[1,3]}。仅提交合法 JSON。`, product, contentModes),
	}
}

type originalHeading struct {
	Line        int    `json:"line"`
	Level       int    `json:"level"`
	Title       string `json:"title"`
	Description string `json:"description"`
	ContentMode string `json:"content_mode"`
	RuleBasis   string `json:"rule_basis"`
}

type originalHeadingSelection struct {
	Headings      []originalHeading `json:"headings"`
	ExcludedLines []int             `json:"excluded_lines"`
}

var (
	atxHeading     = regexp.MustCompile(`^ {0,3}(#{1,6})[ \t]+\S`)
	closingHeading = regexp.MustCompile(`[ \t]+#+[ \t]*$`)
	fencedBlock    = regexp.MustCompile(`^ {0,3}(\x60{3,}|~{3,})(.*)$`)
	setextHeading  = regexp.MustCompile(`^ {0,3}(=+|-+)[ \t]*$`)
	htmlBlock      = regexp.MustCompile(`(?i)^\s*<(table|pre|script|style)(?:[ \t>/]|$)`)
	inlineEmphasis = regexp.MustCompile(`(?:\*\*|__|\x60)`)
	numberPrefix   = regexp.MustCompile(`^(?:第[一二三四五六七八九十百千万0-9]+[章节篇部分]|[一二三四五六七八九十百千万]+[、.．]|[（(][一二三四五六七八九十百千万0-9]+[）)]|[0-9]+(?:[.．][0-9]+)*[、.．）) \t]+)[、.．：: \t]*`)
)

type originalSourceLine struct {
	Text  string
	Level int
}

func originalSourceLines(lines []string) []originalSourceLine {
	source := make([]originalSourceLine, len(lines)+1)
	var fence, rawHTMLEnd string
	var inComment bool
	for index, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		lineNo := index + 1
		if fence != "" {
			if match := fencedBlock.FindStringSubmatch(line); len(match) != 0 &&
				strings.HasPrefix(match[1], fence) && strings.TrimSpace(match[2]) == "" {
				fence = ""
			}
			continue
		}
		lower := strings.ToLower(line)
		if rawHTMLEnd != "" {
			if strings.Contains(lower, rawHTMLEnd) {
				rawHTMLEnd = ""
			}
			continue
		}
		if inComment {
			if strings.Contains(line, "-->") {
				inComment = false
			}
			continue
		}
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "<!--") {
			inComment = !strings.Contains(trimmed, "-->")
			continue
		}
		if match := fencedBlock.FindStringSubmatch(line); len(match) != 0 {
			fence = match[1]
			continue
		}
		if match := htmlBlock.FindStringSubmatch(lower); len(match) != 0 {
			end := "</" + match[1] + ">"
			if !strings.Contains(lower, end) {
				rawHTMLEnd = end
			}
			continue
		}
		if match := atxHeading.FindStringSubmatchIndex(line); len(match) != 0 {
			source[lineNo] = originalSourceLine{
				Text:  closingHeading.ReplaceAllString(strings.TrimSpace(line[match[3]:]), ""),
				Level: match[3] - match[2],
			}
			continue
		}
		text := strings.TrimSpace(line)
		if match := setextHeading.FindStringSubmatch(line); len(match) != 0 {
			previous := &source[lineNo-1]
			if previous.Text != "" && previous.Level == 0 {
				previous.Level = 2
				if match[1][0] == '=' {
					previous.Level = 1
				}
			}
			continue
		}
		source[lineNo].Text = text
	}
	return source
}

func originalTitleText(line string) string {
	line = strings.TrimSpace(inlineEmphasis.ReplaceAllString(textutil.NormalizeReadableText(line), ""))
	return numberPrefix.ReplaceAllString(line, "")
}

func buildOriginalOutline(source []byte, output []byte, maxLevels int) ([]*Node, error) {
	var selection originalHeadingSelection
	if err := json.Unmarshal(cleanJSON(output), &selection); err != nil {
		return nil, fmt.Errorf("读取原方案目录定位失败：%w", err)
	}
	if len(selection.Headings) == 0 {
		return nil, fmt.Errorf("尚未定位到原方案正文标题")
	}

	lines := originalSourceLines(strings.Split(strings.TrimPrefix(string(source), "\uFEFF"), "\n"))
	visited := make(map[int]bool, len(selection.Headings)+len(selection.ExcludedLines))
	for _, line := range selection.ExcludedLines {
		if line < 1 || line >= len(lines) || lines[line].Level == 0 || visited[line] {
			return nil, fmt.Errorf("原方案排除行 %d 不是唯一的显式标题", line)
		}
		visited[line] = true
	}

	slices.SortFunc(selection.Headings, func(a, b originalHeading) int { return cmp.Compare(a.Line, b.Line) })

	type frame struct {
		node  *Node
		level int
		line  int
	}
	var roots []*Node
	var stack, formattedStack []frame
	for _, heading := range selection.Headings {
		if heading.Line < 1 || heading.Line >= len(lines) || visited[heading.Line] {
			return nil, fmt.Errorf("原方案标题行 %d 超出范围或重复", heading.Line)
		}
		visited[heading.Line] = true
		title := strings.TrimSpace(heading.Title)
		titleText := originalTitleText(title)
		sourceLine := lines[heading.Line]
		sourceTitle := originalTitleText(sourceLine.Text)
		if titleText == "" || titleText != sourceTitle {
			return nil, fmt.Errorf("原方案第 %d 行未找到完整标题 %q", heading.Line, title)
		}

		level := heading.Level
		if sourceLine.Level > 0 {
			level = sourceLine.Level
		}
		if level < 1 || level > 6 {
			return nil, fmt.Errorf("原方案第 %d 行的标题层级无效", heading.Line)
		}
		for len(stack) > 0 && stack[len(stack)-1].level >= level {
			stack = stack[:len(stack)-1]
		}
		if len(stack) >= maxLevels {
			return nil, fmt.Errorf("原方案第 %d 行的标题超过 %d 级", heading.Line, maxLevels)
		}
		if sourceLine.Level > 0 {
			for len(formattedStack) > 0 && formattedStack[len(formattedStack)-1].level >= level {
				formattedStack = formattedStack[:len(formattedStack)-1]
			}
			if len(formattedStack) > 0 {
				parentLine := formattedStack[len(formattedStack)-1].line
				anchorsParent := slices.ContainsFunc(stack, func(parent frame) bool { return parent.line == parentLine })
				if !anchorsParent {
					return nil, fmt.Errorf("原方案第 %d 行的 Markdown 标题应保留在第 %d 行标题的下级，请检查间隔标题层级", heading.Line, parentLine)
				}
			}
		}

		contentMode := normalizeContentMode(heading.ContentMode)
		if contentMode == "" {
			contentMode = "ai-generate"
		}
		node := &Node{Title: sourceTitle, Description: strings.TrimSpace(heading.Description), ContentMode: contentMode}
		if contentMode == "rule-page" {
			node.RuleBasis = normalizeRuleBasis(heading.RuleBasis)
		}
		if len(stack) == 0 {
			roots = append(roots, node)
		} else {
			parent := stack[len(stack)-1].node
			parent.ContentMode, parent.RuleBasis = "", ""
			parent.Children = append(parent.Children, node)
		}
		current := frame{node: node, level: level, line: heading.Line}
		stack = append(stack, current)
		if sourceLine.Level > 0 {
			formattedStack = append(formattedStack, current)
		}
	}
	for line, sourceLine := range lines {
		if sourceLine.Level != 0 && !visited[line] {
			return nil, fmt.Errorf("原方案第 %d 行的 Markdown 标题未经处理，请提取该标题或注明属于封面或目录页", line)
		}
	}
	return roots, nil
}

func originalOutlineValidator(source []byte, mode, projectName string, maxLevels int) agent.StageValidator {
	return func(_ context.Context, workspace string) error {
		output, err := readWorkspaceFile(workspace, originalOutlineFile)
		if err != nil {
			return err
		}
		nodes, err := buildOriginalOutline(source, output, maxLevels)
		if err != nil {
			return err
		}
		if mode == "standalone-technical" {
			for _, item := range FlattenNodes(nodes) {
				if item.Node.ContentMode == "template-fill" {
					item.Node.ContentMode = "ai-generate"
				}
			}
		}
		data, err := json.Marshal(struct {
			ProjectName string  `json:"project_name"`
			Outline     []*Node `json:"outline"`
		}{ProjectName: projectName, Outline: nodes})
		if err != nil {
			return err
		}
		root, err := os.OpenRoot(workspace)
		if err != nil {
			return err
		}
		defer root.Close()
		return root.WriteFile(OutlineFile, data, 0600)
	}
}
