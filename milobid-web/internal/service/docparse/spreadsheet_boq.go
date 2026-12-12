package docparse

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type boqColumns struct {
	code int
	name int
	spec int
	unit int
	qty  int
	amt  int
}

type boqItem struct {
	division string
	code     string
	name     string
	spec     string
	unit     string
	qtyText  string
	qtyVal   float64
	amtVal   float64
	rowIndex int
}

type boqSheetSummary struct {
	name      string
	category  string
	dataRows  int
	colCount  int
	titles    []string
	items     []boqItem
	materials []string
}

var (
	boqMaterialPattern = regexp.MustCompile(`(?i)(?:C[1-8]0(?:混凝土)?|HRB[345]00E?|HPB300|Q[234]\d{2}[A-Z]?|DN\s*\d+(?:\.\d+)?|De\s*\d+|PN\s*\d+(?:\.\d+)?|(?:HD)?PE\d*|PVC(?:-U)?|PPR|SBS|AC-\d+|SMA-\d+)`)
	boqNumberPattern   = regexp.MustCompile(`-?\d+(?:,\d{3})*(?:\.\d+)?`)
)

func shouldBuildWorkbookSummary(filename string, sheets []calcSheet, totalRows int, fullMD string) bool {
	if len(sheets) > 1 || totalRows > 40 || utf8.RuneCountInString(fullMD) > 12000 {
		return true
	}
	return isBoqWorkbook(filename, sheets)
}

func isBoqWorkbook(filename string, sheets []calcSheet) bool {
	if containsAnyKeyword(filename, "清单", "工程量", "boq", "预算", "报价", "材料表", "设备表") {
		return true
	}
	for _, sheet := range sheets {
		if containsAnyKeyword(sheet.name, "清单", "分部分项", "措施", "主材", "材料", "设备", "工程量") {
			return true
		}
		header := calcHeader(sheet.rows)
		if header >= 0 {
			for _, cell := range sheet.rows[header].cells {
				if containsAnyKeyword(cell.value, "项目编码", "项目名称", "项目特征", "计量单位", "工程量", "综合单价") {
					return true
				}
			}
		}
	}
	return false
}

func buildWorkbookTechnicalSummary(filename string, sheets []calcSheet, totalDataRows int) string {
	isBOQ := isBoqWorkbook(filename, sheets)
	summaries := make([]boqSheetSummary, 0, len(sheets))
	allMaterials := make([]string, 0, 16)
	seenMaterials := make(map[string]bool)

	for _, sheet := range sheets {
		summary := summarizeCalcSheet(sheet, isBOQ)
		summaries = append(summaries, summary)
		for _, mat := range summary.materials {
			if !seenMaterials[mat] && len(allMaterials) < 30 {
				seenMaterials[mat] = true
				allMaterials = append(allMaterials, mat)
			}
		}
	}

	var out strings.Builder
	fmt.Fprintf(&out, "# %s\n\n", cleanCalcName(filename))
	if isBOQ {
		fmt.Fprintf(&out, "> 解析模式：工程量清单多工作表结构化摘要（共 %d 个工作表，%d 行原始数据）\n\n", len(sheets), totalDataRows)
		out.WriteString("## 工程量清单工作表目录\n\n")
	} else {
		fmt.Fprintf(&out, "> 解析模式：多工作表结构化摘要（共 %d 个工作表，%d 行原始数据）\n\n", len(sheets), totalDataRows)
		out.WriteString("## 工作表目录\n\n")
	}

	out.WriteString("| 序号 | 工作表名称 | 清单分类 | 数据行数 | 核心表头字段 |\n")
	out.WriteString("| --- | --- | --- | --- | --- |\n")
	for idx, s := range summaries {
		headerPreview := summarizeSheetHeaders(s.titles)
		fmt.Fprintf(&out, "| %d | %s | %s | %d | %s |\n", idx+1, cleanCalcName(s.name), s.category, s.dataRows, headerPreview)
	}
	out.WriteByte('\n')

	if len(allMaterials) > 0 {
		out.WriteString("### 核心主材与规格识别\n\n")
		out.WriteString("- 识别规格/牌号：")
		out.WriteString(strings.Join(allMaterials, "、"))
		out.WriteString("\n\n")
	}

	if isBOQ {
		out.WriteString("## 工程量清单技术摘要\n\n")
	} else {
		out.WriteString("## 核心数据技术摘要\n\n")
	}

	remainingBudget := boqSummaryBudgetRunes
	for _, s := range summaries {
		if remainingBudget <= 300 {
			fmt.Fprintf(&out, "- 其余工作表（含「%s」）受摘要篇幅上限保护已省略明细，完整表见归档原表。\n", cleanCalcName(s.name))
			break
		}
		var section strings.Builder
		fmt.Fprintf(&section, "### %s（%s · %d 行）\n\n", cleanCalcName(s.name), s.category, s.dataRows)
		if len(s.items) == 0 {
			if s.dataRows == 0 {
				section.WriteString("> 该工作表为空。\n\n")
			} else {
				section.WriteString("> 本表为说明/汇总类表格，未检出独立工程量明细行。\n\n")
			}
		} else {
			selected := selectKeyBoqItems(s.items, boqMaxItemsPerDivision)
			section.WriteString("| 分部/类别 | 编码 | 工程项/设备名称 | 项目特征与核心规格 | 单位 | 工程量 |\n")
			section.WriteString("| --- | --- | --- | --- | --- | --- |\n")
			for _, item := range selected {
				fmt.Fprintf(&section, "| %s | %s | %s | %s | %s | %s |\n",
					cleanTableCell(item.division, 24),
					cleanTableCell(item.code, 20),
					cleanTableCell(item.name, 42),
					cleanTableCell(item.spec, 80),
					cleanTableCell(item.unit, 12),
					cleanTableCell(item.qtyText, 18),
				)
			}
			if len(s.items) > len(selected) {
				fmt.Fprintf(&section, "\n> 共 %d 条清单项，已按分部覆盖与工程量/重要性保留核心 %d 条。\n", len(s.items), len(selected))
			}
			section.WriteByte('\n')
		}

		block := section.String()
		cost := utf8.RuneCountInString(block)
		if cost > remainingBudget && remainingBudget > 400 {
			// 截断当前表多余行，保证不超出预算
			lines := strings.Split(block, "\n")
			var trimmed strings.Builder
			for _, line := range lines {
				if utf8.RuneCountInString(trimmed.String())+utf8.RuneCountInString(line)+2 > remainingBudget {
					break
				}
				trimmed.WriteString(line)
				trimmed.WriteByte('\n')
			}
			block = trimmed.String() + "\n"
			cost = utf8.RuneCountInString(block)
		}
		out.WriteString(block)
		remainingBudget -= cost
	}

	return strings.TrimSpace(out.String()) + "\n"
}

func summarizeCalcSheet(sheet calcSheet, isBOQ bool) boqSheetSummary {
	summary := boqSheetSummary{
		name:     sheet.name,
		category: "通用数据表",
	}
	if len(sheet.rows) == 0 {
		if isBOQ {
			summary.category = classifyBoqSheet(sheet.name, nil)
		}
		return summary
	}

	width := max(1, sheet.maxCol-sheet.minCol)
	header := calcHeader(sheet.rows)
	headerStart := calcHeaderStart(sheet.rows, header)
	titles := make([]string, width)
	start := 0
	if header >= 0 {
		for _, row := range sheet.rows[headerStart : header+1] {
			for _, cell := range row.cells {
				for col := cell.start; col < cell.end; col++ {
					idx := col - sheet.minCol
					if idx < 0 || idx >= width {
						continue
					}
					if titles[idx] == "" {
						titles[idx] = cell.value
					} else if parts := strings.Split(titles[idx], " / "); parts[len(parts)-1] != cell.value {
						titles[idx] += " / " + cell.value
					}
				}
			}
		}
		start = header + 1
	}
	summary.titles = titles
	summary.colCount = width
	summary.dataRows = max(0, len(sheet.rows)-start)
	if isBOQ {
		summary.category = classifyBoqSheet(sheet.name, titles)
	}

	cols := detectBoqColumns(titles)
	currentDivision := cleanCalcName(sheet.name)
	seenMat := make(map[string]bool)

	for i := start; i < len(sheet.rows); i++ {
		values := materializeSheetRow(sheet.rows[i], sheet.minCol, width)
		if isEmptyRow(values) {
			continue
		}
		name := pickColValue(values, cols.name)
		code := pickColValue(values, cols.code)
		spec := pickColValue(values, cols.spec)
		unit := pickColValue(values, cols.unit)
		qtyText := pickColValue(values, cols.qty)
		amtText := pickColValue(values, cols.amt)

		// 若尚未命中语义列，兜底使用首两个非空文本列
		if name == "" {
			name, spec = fallbackNameAndSpec(values, cols)
		}
		joined := strings.Join(values, " ")
		if containsAnyKeyword(name, "合计", "小计", "本页小计", "总计", "表尾") && unit == "" {
			continue
		}

		// 识别分部小标题行（有分部名称但无计量单位和工程量）
		if name != "" && unit == "" && qtyText == "" && !looksNumericOnly(name) &&
			(strings.Contains(name, "工程") || strings.Contains(name, "分部") || strings.Contains(name, "部分") ||
				strings.HasPrefix(name, "第") || strings.Contains(name, "、")) {
			currentDivision = strings.ReplaceAll(name, "<br>", " ")
			continue
		}
		if name == "" && strings.TrimSpace(joined) == "" {
			continue
		}

		qtyVal := parseFirstNumber(qtyText)
		amtVal := parseFirstNumber(amtText)

		for _, mat := range boqMaterialPattern.FindAllString(name+" "+spec, -1) {
			normalized := strings.ToUpper(strings.ReplaceAll(mat, " ", ""))
			if !seenMat[normalized] {
				seenMat[normalized] = true
				summary.materials = append(summary.materials, normalized)
			}
		}

		summary.items = append(summary.items, boqItem{
			division: currentDivision,
			code:     code,
			name:     name,
			spec:     spec,
			unit:     unit,
			qtyText:  qtyText,
			qtyVal:   qtyVal,
			amtVal:   amtVal,
			rowIndex: i,
		})
	}
	return summary
}

func classifyBoqSheet(name string, titles []string) string {
	joinedTitles := strings.Join(titles, " ")
	switch {
	case containsAnyKeyword(name, "材料", "主材", "设备", "甲供", "暂估") ||
		containsAnyKeyword(joinedTitles, "材料名称", "主材", "品牌", "暂估单价"):
		return "主要材料设备表"
	case containsAnyKeyword(name, "措施"):
		return "措施项目清单"
	case containsAnyKeyword(name, "汇总", "规费", "税金", "总价", "封面", "说明", "目录", "其他项目"):
		return "工程汇总与附表"
	case containsAnyKeyword(name, "分部分项", "清单", "实体", "土建", "安装", "市政", "路基", "桥梁", "隧道", "管网", "装饰") ||
		containsAnyKeyword(joinedTitles, "项目编码", "项目特征", "工程量"):
		return "分部分项工程量清单"
	default:
		return "工程清单附表"
	}
}

func detectBoqColumns(titles []string) boqColumns {
	cols := boqColumns{code: -1, name: -1, spec: -1, unit: -1, qty: -1, amt: -1}
	for idx, raw := range titles {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		switch {
		case cols.code < 0 && containsAnyKeyword(t, "项目编码", "清单编码", "编码", "序号", "编号"):
			cols.code = idx
		case cols.name < 0 && containsAnyKeyword(t, "项目名称", "工程名称", "清单名称", "材料名称", "设备名称", "名称", "子目"):
			cols.name = idx
		case cols.spec < 0 && containsAnyKeyword(t, "项目特征", "特征描述", "工作内容", "规格型号", "规格", "型号", "技术参数"):
			cols.spec = idx
		case cols.unit < 0 && containsAnyKeyword(t, "计量单位", "单位"):
			cols.unit = idx
		case cols.qty < 0 && containsAnyKeyword(t, "工程量", "工程数量", "数量", "暂定数量"):
			cols.qty = idx
		case cols.amt < 0 && containsAnyKeyword(t, "合价", "金额", "总价", "暂估合价"):
			cols.amt = idx
		}
	}
	return cols
}

func selectKeyBoqItems(items []boqItem, maxPerDivision int) []boqItem {
	if len(items) <= maxPerDivision*2 {
		return items
	}
	byDiv := make(map[string][]boqItem)
	divOrder := make([]string, 0)
	for _, it := range items {
		if _, ok := byDiv[it.division]; !ok {
			divOrder = append(divOrder, it.division)
		}
		byDiv[it.division] = append(byDiv[it.division], it)
	}

	limitPerDiv := maxPerDivision
	if len(divOrder) > 6 {
		limitPerDiv = max(4, 60/len(divOrder))
	}

	selected := make([]boqItem, 0, min(len(items), len(divOrder)*limitPerDiv))
	for _, div := range divOrder {
		group := append([]boqItem(nil), byDiv[div]...)
		if len(group) > limitPerDiv {
			sort.SliceStable(group, func(i, j int) bool {
				scoreI := itemImportanceScore(group[i])
				scoreJ := itemImportanceScore(group[j])
				if scoreI != scoreJ {
					return scoreI > scoreJ
				}
				return group[i].rowIndex < group[j].rowIndex
			})
			group = group[:limitPerDiv]
			// 恢复原表格顺序，方便阅读
			sort.SliceStable(group, func(i, j int) bool {
				return group[i].rowIndex < group[j].rowIndex
			})
		}
		selected = append(selected, group...)
	}
	return selected
}

func itemImportanceScore(it boqItem) float64 {
	if it.amtVal > 0 {
		return it.amtVal*10 + it.qtyVal
	}
	score := it.qtyVal
	if it.spec != "" {
		score += 5
	}
	if boqMaterialPattern.MatchString(it.name + " " + it.spec) {
		score += 10
	}
	return score
}

func materializeSheetRow(row calcRow, minCol, width int) []string {
	values := make([]string, width)
	for _, cell := range row.cells {
		for col := cell.start; col < cell.end; col++ {
			idx := col - minCol
			if idx >= 0 && idx < width {
				values[idx] = cell.value
			}
		}
	}
	return values
}

func isEmptyRow(values []string) bool {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return true
}

func pickColValue(values []string, idx int) string {
	if idx < 0 || idx >= len(values) {
		return ""
	}
	return strings.TrimSpace(values[idx])
}

func fallbackNameAndSpec(values []string, cols boqColumns) (string, string) {
	var nonEmpty []string
	for idx, v := range values {
		if idx == cols.code || idx == cols.unit || idx == cols.qty || idx == cols.amt {
			continue
		}
		if t := strings.TrimSpace(v); t != "" && !looksNumericOnly(t) {
			nonEmpty = append(nonEmpty, t)
		}
	}
	if len(nonEmpty) == 0 {
		return "", ""
	}
	if len(nonEmpty) == 1 {
		return nonEmpty[0], ""
	}
	return nonEmpty[0], nonEmpty[1]
}

func summarizeSheetHeaders(titles []string) string {
	var clean []string
	for _, t := range titles {
		t = cleanCalcName(strings.ReplaceAll(t, "<br>", " "))
		if t != "" && !strings.HasPrefix(t, "列") {
			clean = append(clean, t)
		}
		if len(clean) >= 6 {
			break
		}
	}
	if len(clean) == 0 {
		return "-"
	}
	return strings.Join(clean, "、")
}

func cleanTableCell(s string, maxRunes int) string {
	s = strings.ReplaceAll(s, "<br>", "；")
	s = cleanCalcName(s)
	if s == "" {
		return "-"
	}
	runes := []rune(s)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return s
}

func containsAnyKeyword(text string, keywords ...string) bool {
	lower := strings.ToLower(text)
	for _, kw := range keywords {
		if strings.Contains(lower, strings.ToLower(kw)) {
			return true
		}
	}
	return false
}

func looksNumericOnly(s string) bool {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	if s == "" {
		return false
	}
	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}

func parseFirstNumber(s string) float64 {
	m := boqNumberPattern.FindString(s)
	if m == "" {
		return 0
	}
	v, err := strconv.ParseFloat(strings.ReplaceAll(m, ",", ""), 64)
	if err != nil {
		return 0
	}
	return v
}
