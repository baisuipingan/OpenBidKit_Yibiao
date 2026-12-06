package content

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/textutil"
)

const (
	originalRestorationStage  = "restore-original-plan"
	originalNumberedFile      = "original-plan-numbered.md"
	originalRestorationIndex  = "original-plan-index.md"
	originalTargetsFile       = "original-plan-targets.json"
	originalRestorationResult = "original-restore-result.json"
	RestoredOriginalDirectory = "restored-original"
	restoredOriginalIndex     = RestoredOriginalDirectory + "/index.json"
)

const originalRestorationPrompt = `将用户上传的原方案还原到本次技术目录，供后续扩写。

读 original-plan-targets.json 里的小节 ID、路径和要求。先读 original-plan-index.md，再按顺序读取索引中的行号分片。需要复核时，可查完整行号视图 original-plan-numbered.md 或原始 Markdown original-plan.md。以本次招标文件和已确认的项目事实为准，排除旧项目专属信息、目录页和重复内容。结合语义选择小节，即使原方案和本次章节标题不同。

目标清单列出可接收原文的小节。仅为找到对应原文的小节建立 assignment；没有对应原文时省略这条记录，后续正常撰写小节。每条 assignment 的 source_ranges 至少含一个范围。可以分次更新结果文件，每次保持 JSON 完整。续跑时先读已有结果，保留有效分配后继续核对。长行的多个 [分片/总数] 共享同一个真实行号，结果只填写真实行号。

只把以下结构写到 original-restore-result.json：
{"assignments":[{"node_id":"目标小节ID","source_ranges":[{"start_line":1,"end_line":10}],"heading_lines":[1]}],"unassigned":[{"start_line":11,"end_line":12,"reason":"此处是旧项目封面"}]}

行号从 1 开始，包含两端。每个非空行必须有唯一去向。不要拆分表格，不要改写或重复输出原文。每个小节只有一组分配，其原文行范围按升序排列。heading_lines 是与本次小节标题相同、可去除的原 Markdown 标题行；没有则写 []。不符合当前项目或没有适合小节的内容要记录未分配原因。原图引用 original-images/ 属于原方案正文，必须和对应段落或表格一起分配到目标小节，不能列在 unassigned。没有匹配项或未分配项时，对应字段写 []。不要改动其他文件。`

// OriginalRestorationStats describes material saved before content expansion.
type OriginalRestorationStats struct {
	SourceHash     string   `json:"source_hash"`
	TotalWords     int      `json:"total_words"`
	RestoredWords  int      `json:"restored_words"`
	TotalImages    *int     `json:"total_images,omitempty"`
	RestoredImages *int     `json:"restored_images,omitempty"`
	Rate           *float64 `json:"rate"`
}

type originalLineRange struct {
	StartLine int `json:"start_line"`
	EndLine   int `json:"end_line"`
}

type originalAssignment struct {
	NodeID       string              `json:"node_id"`
	SourceRanges []originalLineRange `json:"source_ranges"`
	HeadingLines []int               `json:"heading_lines"`
}

type unassignedOriginalRange struct {
	originalLineRange
	Reason string `json:"reason"`
}

type originalRestorationResponse struct {
	Assignments []originalAssignment      `json:"assignments"`
	Unassigned  []unassignedOriginalRange `json:"unassigned"`
}

type restoredOriginalSection struct {
	NodeID         string              `json:"node_id"`
	File           string              `json:"file"`
	SourceRanges   []originalLineRange `json:"source_ranges"`
	HeadingLines   []int               `json:"heading_lines"`
	OriginalImages []string            `json:"original_images,omitempty"`
	Body           string              `json:"-"`
}

type validatedOriginalRestoration struct {
	OutlineHash string                    `json:"outline_hash,omitempty"`
	Sections    []restoredOriginalSection `json:"sections"`
	Unassigned  []unassignedOriginalRange `json:"unassigned"`
	Stats       OriginalRestorationStats  `json:"stats"`
}

func numberedOriginalPlan(source []byte) []byte {
	var numbered strings.Builder
	for i, line := range originalPlanLines(source) {
		fmt.Fprintf(&numbered, "L%06d %s\n", i+1, line)
	}
	return []byte(numbered.String())
}

func prepareOriginalRestorationViews(files map[string][]byte, source []byte) {
	const partLimit = 40 * 1024
	const lineLimit = 6 * 1024
	lines := originalPlanLines(source)
	var part, index strings.Builder
	index.WriteString("## 原文行号视图\n\n分片文件按原文顺序排列。相同 L 编号属于同一真实行。\n")
	first, last, count := 0, 0, 0
	flush := func() {
		count++
		name := fmt.Sprintf("original-plan-numbered-part-%03d.md", count)
		files[name] = []byte(part.String())
		fmt.Fprintf(&index, "- %s：L%06d–L%06d\n", name, first, last)
		part.Reset()
	}
	for i, line := range lines {
		var fragments []string
		for len(line) > lineLimit {
			cut := lineLimit
			for cut > 0 && !utf8.RuneStart(line[cut]) {
				cut--
			}
			if cut == 0 {
				cut = lineLimit
			}
			fragments = append(fragments, line[:cut])
			line = line[cut:]
		}
		fragments = append(fragments, line)
		for j, fragment := range fragments {
			label := fmt.Sprintf("L%06d", i+1)
			if len(fragments) > 1 {
				label += fmt.Sprintf("[%d/%d]", j+1, len(fragments))
			}
			row := label + " | " + fragment + "\n"
			if part.Len()+len(row) > partLimit {
				flush()
			}
			if part.Len() == 0 {
				first = i + 1
			}
			last = i + 1
			part.WriteString(row)
		}
	}
	flush()
	index.WriteString("\n## 原文表格与图片位置\n\n")
	for _, table := range originalTables(lines) {
		fmt.Fprintf(&index, "- 表格 L%06d–L%06d\n", table.StartLine, table.EndLine)
	}
	for i, line := range lines {
		if count := len(originalImageReferences(line)); count > 0 {
			fmt.Fprintf(&index, "- 图片 L%06d（%d 张）\n", i+1, count)
		}
	}
	files[originalRestorationIndex] = []byte(index.String())
}

func validateOriginalRestoration(source, data []byte, sections []Section) (*validatedOriginalRestoration, error) {
	decoder := json.NewDecoder(bytes.NewBufferString(textutil.StripCodeFence(string(data))))
	decoder.DisallowUnknownFields()
	var response originalRestorationResponse
	if err := decoder.Decode(&response); err != nil {
		return nil, fmt.Errorf("还原结果不是预期 JSON：%w", err)
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF || response.Assignments == nil || response.Unassigned == nil {
		return nil, errors.New("还原结果须包含 assignments 和 unassigned 两个数组")
	}

	lines := originalPlanLines(source)
	tables := originalTables(lines)
	blocks, readableLines := originalBlocksAndReadableLines(lines)
	protected := make([]bool, len(lines))
	for _, r := range append(append([]originalLineRange(nil), tables...), blocks...) {
		for line := r.StartLine; line <= r.EndLine; line++ {
			protected[line-1] = true
		}
	}
	claims := make([]int, len(lines))
	retained := make([]bool, len(lines))
	claimID := 0
	claimRange := func(r originalLineRange) error {
		if r.StartLine < 1 || r.EndLine < r.StartLine || r.EndLine > len(lines) {
			return fmt.Errorf("原文范围 %d–%d 越界", r.StartLine, r.EndLine)
		}
		claimID++
		for i := r.StartLine - 1; i < r.EndLine; i++ {
			if claims[i] != 0 {
				return fmt.Errorf("原文第 %d 行被多次分配", i+1)
			}
			claims[i] = claimID
		}
		return nil
	}

	for i, line := range lines {
		if len(originalImageReferences(line)) > 0 {
			protected[i] = true
		}
	}
	totalImages := len(originalImageReferences(string(source)))
	restoredImages := 0
	targets := make(map[string]Section, len(sections))
	for _, section := range sections {
		targets[section.NodeID] = section
	}
	seen := make(map[string]bool, len(response.Assignments))
	output := &validatedOriginalRestoration{
		Sections:   make([]restoredOriginalSection, 0, len(response.Assignments)),
		Unassigned: response.Unassigned,
	}
	var invalidAssignments []error
	for _, assignment := range response.Assignments {
		target, exists := targets[assignment.NodeID]
		if !exists || seen[assignment.NodeID] {
			invalidAssignments = append(invalidAssignments, fmt.Errorf("小节 ID 无效或重复：%q", assignment.NodeID))
			continue
		}
		seen[assignment.NodeID] = true
		if assignment.SourceRanges == nil || (len(assignment.SourceRanges) == 0 && len(assignment.HeadingLines) != 0) {
			invalidAssignments = append(invalidAssignments, fmt.Errorf("「%s」（%s）的原文范围不完整，请补齐 source_ranges；没有对应原文时请省略整条分配", target.Title, target.NodeID))
		}
	}
	if err := errors.Join(invalidAssignments...); err != nil {
		return nil, err
	}
	for _, assignment := range response.Assignments {
		// Empty assignments claim nothing. Coverage checks still apply to
		// every original line, image, and table.
		if len(assignment.SourceRanges) == 0 {
			continue
		}
		title := originalHeadingKey(targets[assignment.NodeID].Title)
		if assignment.HeadingLines == nil {
			assignment.HeadingLines = []int{}
		}

		dropped := make(map[int]bool, len(assignment.HeadingLines))
		for _, line := range assignment.HeadingLines {
			if line < 1 || line > len(lines) || dropped[line] || protected[line-1] ||
				!matchingOriginalHeading(lines[line-1], title) {
				return nil, fmt.Errorf("标题行 %d 重复或与小节标题不匹配", line)
			}
			dropped[line] = true
		}

		var parts []string
		previousEnd, usedHeadings := 0, 0
		for _, r := range assignment.SourceRanges {
			if r.StartLine <= previousEnd {
				return nil, fmt.Errorf("小节 %q 的原文范围必须按行号递增", assignment.NodeID)
			}
			if err := claimRange(r); err != nil {
				return nil, err
			}
			previousEnd = r.EndLine
			part := make([]string, 0, r.EndLine-r.StartLine+1)
			for line := r.StartLine; line <= r.EndLine; line++ {
				if dropped[line] {
					usedHeadings++
					continue
				}
				part = append(part, lines[line-1])
				retained[line-1] = true
			}
			parts = append(parts, strings.Join(part, "\n"))
		}
		if usedHeadings != len(dropped) {
			return nil, fmt.Errorf("小节 %q 的标题行必须在本节的原文范围内", assignment.NodeID)
		}
		body := strings.TrimSpace(strings.Join(parts, "\n\n"))
		if body == "" {
			return nil, fmt.Errorf("小节 %q 缺少有效原文", assignment.NodeID)
		}
		images := originalImageReferences(body)
		restoredImages += len(images)
		output.Sections = append(output.Sections, restoredOriginalSection{
			NodeID:         assignment.NodeID,
			File:           path.Join(RestoredOriginalDirectory, url.PathEscape(assignment.NodeID)+".md"),
			SourceRanges:   assignment.SourceRanges,
			HeadingLines:   assignment.HeadingLines,
			OriginalImages: images,
			Body:           body,
		})
	}
	for _, r := range response.Unassigned {
		if strings.TrimSpace(r.Reason) == "" {
			return nil, fmt.Errorf("原文第 %d–%d 行缺少未回填原因", r.StartLine, r.EndLine)
		}
		if err := claimRange(r.originalLineRange); err != nil {
			return nil, err
		}
	}
	if restoredImages != totalImages {
		return nil, errors.New("原方案图片不能列入未还原范围，请按对应段落或表格分配全部原图")
	}
	for i, line := range lines {
		if claims[i] == 0 && strings.TrimSpace(line) != "" {
			return nil, fmt.Errorf("原文第 %d 行缺少去向", i+1)
		}
	}
	for _, span := range []struct {
		name   string
		ranges []originalLineRange
	}{
		{"表格", tables},
		{"代码块或注释", blocks},
	} {
		for _, r := range span.ranges {
			for i := r.StartLine; i < r.EndLine; i++ {
				if claims[i] != claims[r.StartLine-1] {
					return nil, fmt.Errorf("原文第 %d–%d 行的%s被拆分", r.StartLine, r.EndLine, span.name)
				}
			}
		}
	}
	output.Stats.SourceHash = storage.HashBytes(source)
	if totalImages > 0 {
		output.Stats.TotalImages = &totalImages
		output.Stats.RestoredImages = &restoredImages
	}
	for i, line := range readableLines {
		words := textutil.CountReadableWords(line)
		output.Stats.TotalWords += words
		if retained[i] {
			output.Stats.RestoredWords += words
		}
	}
	if output.Stats.TotalWords > 0 {
		rate := float64(output.Stats.RestoredWords) / float64(output.Stats.TotalWords) * 100
		output.Stats.Rate = &rate
	}
	return output, nil
}

func matchingOriginalHeading(line, title string) bool {
	match := originalHeadingPattern.FindStringSubmatch(line)
	return title != "" && len(match) == 3 && originalHeadingKey(match[2]) == title
}

var tableSeparator = regexp.MustCompile(`^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$`)
var htmlTableTag = regexp.MustCompile(`(?i)</?table\b[^>]*>`)

func originalTables(lines []string) []originalLineRange {
	var ranges []originalLineRange
	var depth, tableStart int
	for i, line := range lines {
		for _, tag := range htmlTableTag.FindAllString(line, -1) {
			if strings.HasPrefix(tag, "</") {
				if depth > 0 {
					depth--
					if depth == 0 {
						ranges = append(ranges, originalLineRange{tableStart, i + 1})
					}
				}
			} else {
				if depth == 0 {
					tableStart = i + 1
				}
				depth++
			}
		}
	}
	if depth > 0 {
		ranges = append(ranges, originalLineRange{tableStart, len(lines)})
	}
	for i := 1; i < len(lines); i++ {
		if !strings.Contains(lines[i-1], "|") || !strings.Contains(lines[i], "|") || !tableSeparator.MatchString(lines[i]) {
			continue
		}
		end := i + 1
		for end < len(lines) && strings.Contains(lines[end], "|") {
			end++
		}
		ranges = append(ranges, originalLineRange{i, end})
		i = end
	}
	return ranges
}

var originalNonBody = regexp.MustCompile("(?s)```.*?```|<!--.*?-->")

func originalBlocksAndReadableLines(lines []string) ([]originalLineRange, []string) {
	text := strings.Join(lines, "\n")
	matches := originalNonBody.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return nil, lines
	}
	starts := make([]int, len(lines))
	for i := 1; i < len(lines); i++ {
		starts[i] = starts[i-1] + len(lines[i-1]) + 1
	}
	lineOf := func(offset int) int {
		return sort.Search(len(starts), func(i int) bool { return starts[i] > offset })
	}
	ranges := make([]originalLineRange, 0, len(matches))
	sanitized := []byte(text)
	for _, match := range matches {
		ranges = append(ranges, originalLineRange{lineOf(match[0]), lineOf(match[1] - 1)})
		for i := match[0]; i < match[1]; i++ {
			if sanitized[i] != '\n' {
				sanitized[i] = ' '
			}
		}
	}
	return ranges, strings.Split(string(sanitized), "\n")
}

func loadOriginalRestoration(root *os.Root, source []byte, sections []Section, outlineHash string) (*validatedOriginalRestoration, error) {
	raw, err := root.ReadFile(originalRestorationResult)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败：%w", originalRestorationResult, err)
	}
	restoration, err := validateOriginalRestoration(source, raw, sections)
	if err != nil {
		return nil, err
	}
	restoration.OutlineHash = outlineHash
	return restoration, nil
}

func saveOriginalRestoration(workspace string, source []byte, sections []Section, outlineHash string) (*validatedOriginalRestoration, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	restoration, err := loadOriginalRestoration(root, source, sections, outlineHash)
	if err != nil {
		return nil, err
	}
	if err := writeOriginalRestoration(root, restoration); err != nil {
		return nil, err
	}
	return restoration, nil
}

func writeOriginalRestoration(root *os.Root, restoration *validatedOriginalRestoration) error {
	if err := root.Mkdir(RestoredOriginalDirectory, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := root.Lstat(RestoredOriginalDirectory)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("原方案回填目录不可用")
	}
	for _, section := range restoration.Sections {
		if err := replaceOriginalRestorationFile(root, section.File, []byte(section.Body)); err != nil {
			return err
		}
	}
	index, err := json.MarshalIndent(restoration, "", "  ")
	if err != nil {
		return err
	}
	if err := replaceOriginalRestorationFile(root, restoredOriginalIndex, index); err != nil {
		return err
	}
	if restoration.OutlineHash != "" {
		return replaceOriginalRestorationFile(root, originalRestorationAsset(restoration.Stats.SourceHash, restoration.OutlineHash), index)
	}
	return nil
}

func replaceOriginalRestorationFile(root *os.Root, name string, body []byte) error {
	temp := path.Join(RestoredOriginalDirectory, ".tmp-"+uuid.NewString())
	if err := root.WriteFile(temp, body, 0600); err != nil {
		return err
	}
	if err := root.Rename(temp, name); err != nil {
		_ = root.Remove(temp)
		return err
	}
	return nil
}

func hasSavedRestorationBody(root *os.Root, restoration *validatedOriginalRestoration) bool {
	index, err := root.ReadFile(restoredOriginalIndex)
	if err != nil {
		return false
	}
	expected, err := json.MarshalIndent(restoration, "", "  ")
	if err != nil || !bytes.Equal(index, expected) {
		return false
	}
	for _, section := range restoration.Sections {
		body, err := root.ReadFile(section.File)
		if err != nil || string(body) != section.Body {
			return false
		}
	}
	return true
}
