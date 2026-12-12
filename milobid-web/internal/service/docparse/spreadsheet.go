package docparse

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	calcOffice             = "urn:oasis:names:tc:opendocument:xmlns:office:1.0"
	calcTable              = "urn:oasis:names:tc:opendocument:xmlns:table:1.0"
	calcText               = "urn:oasis:names:tc:opendocument:xmlns:text:1.0"
	calcMaxColumns         = 16384
	calcMaxRows            = 1048576
	calcMaxCells           = 4000000
	calcMaxMarkdown        = 32 << 20
	boqInlineMaxRows       = 120
	boqInlineMaxFullRunes  = 24000
	boqSummaryBudgetRunes  = 16000
	boqMaxItemsPerDivision = 12
)

var errSpreadsheetTooLarge = errors.New("Excel 表格内容超过可导入范围，请拆分工作簿后重试")

func parseSpreadsheet(ctx context.Context, path string) (*Result, error) {
	office, err := FindLibreOffice()
	if err != nil {
		return nil, errors.New("服务器缺少 LibreOffice Calc，无法解析 Excel 文件")
	}
	temporary, err := os.MkdirTemp("", "milobid-spreadsheet-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temporary)

	output, err := convertWithLibreOffice(ctx, office, path, temporary, "fods:OpenDocument Spreadsheet Flat XML")
	if err != nil {
		return nil, fmt.Errorf("Excel 转换失败: %w", err)
	}
	stream, err := os.Open(output)
	if err != nil {
		return nil, errors.New("无法读取 Excel 转换结果，请确认文件未加密且可在 Calc 中打开")
	}
	defer stream.Close()
	markdown, fullMarkdown, err := parseCalcWorkbookWithSummary(ctx, filepath.Base(path), stream)
	if err != nil {
		return nil, err
	}
	label := "libreoffice-calc"
	if strings.Contains(markdown, "## 工程量清单工作表目录") || strings.Contains(markdown, "## 工作表目录") {
		label = "libreoffice-calc-boq"
	}
	return &Result{Markdown: markdown, FullMarkdown: fullMarkdown, ParserLabel: label}, nil
}

type calcCell struct {
	start, end int
	value      string
}

type calcRow struct {
	cells []calcCell
}

type calcMerge struct {
	calcCell
	endRow int
}

type calcSheet struct {
	name           string
	rows           []calcRow
	minCol, maxCol int
}

func calcAttr(attrs []xml.Attr, namespace, key string) string {
	for _, attr := range attrs {
		if attr.Name.Space == namespace && attr.Name.Local == key {
			return attr.Value
		}
	}
	return ""
}

func calcRepeat(attrs []xml.Attr, key string, limit int) int {
	value, _ := strconv.Atoi(calcAttr(attrs, calcTable, key))
	return max(1, min(value, limit))
}

func parseCalcWorkbook(ctx context.Context, filename string, input io.Reader) (string, error) {
	md, _, err := parseCalcWorkbookWithSummary(ctx, filename, input)
	return md, err
}

func parseCalcWorkbookWithSummary(ctx context.Context, filename string, input io.Reader) (string, string, error) {
	sheets, err := readCalcWorkbookSheets(ctx, input)
	if err != nil {
		return "", "", err
	}

	var fullOut strings.Builder
	fmt.Fprintf(&fullOut, "# %s\n", cleanCalcName(filename))
	totalDataRows := 0
	for _, sheet := range sheets {
		totalDataRows += len(sheet.rows)
		if err := writeCalcSheet(&fullOut, sheet); err != nil {
			return "", "", err
		}
	}
	fullMD := fullOut.String()

	if !shouldBuildWorkbookSummary(filename, sheets, totalDataRows, fullMD) {
		return fullMD, "", nil
	}

	summaryMD := buildWorkbookTechnicalSummary(filename, sheets, totalDataRows)
	// 小型工程量清单直接附带完整原表；大体积清单返回结构化压缩摘要，同时通过 fullMD 保留完整原表供按需检索。
	if totalDataRows <= boqInlineMaxRows && utf8.RuneCountInString(fullMD) <= boqInlineMaxFullRunes {
		combined := summaryMD + "\n---\n\n## 完整原始工作表\n" + strings.TrimPrefix(fullMD, fmt.Sprintf("# %s\n", cleanCalcName(filename)))
		return combined, "", nil
	}
	note := fmt.Sprintf("\n> 注：本 Excel 工作簿共 %d 个工作表、合计 %d 行数据；上方已按分部结构与工程量关键性提炼「工程量清单技术摘要」，完整原表已同步归档，支持按需检索。\n", len(sheets), totalDataRows)
	return summaryMD + note, fullMD, nil
}

func readCalcWorkbookSheets(ctx context.Context, input io.Reader) ([]calcSheet, error) {
	decoder := xml.NewDecoder(input)
	depth, spreadsheetDepth := 0, 0
	sheets := make([]calcSheet, 0, 4)
	budget := calcMaxCells
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("无法读取 Excel 转换结果: %w", err)
		}
		switch token := token.(type) {
		case xml.StartElement:
			depth++
			if token.Name == (xml.Name{Space: calcOffice, Local: "spreadsheet"}) {
				spreadsheetDepth = depth
			}
			if spreadsheetDepth == 0 || depth != spreadsheetDepth+1 || token.Name != (xml.Name{Space: calcTable, Local: "table"}) {
				continue
			}
			sheet, err := readCalcSheet(ctx, decoder, token, &budget)
			if err != nil {
				return nil, err
			}
			depth--
			sheets = append(sheets, sheet)
		case xml.EndElement:
			if depth == spreadsheetDepth {
				spreadsheetDepth = 0
			}
			depth--
		}
	}
	if len(sheets) == 0 {
		return nil, errors.New("Excel 文件未包含工作表")
	}
	return sheets, nil
}

func readCalcSheet(ctx context.Context, decoder *xml.Decoder, start xml.StartElement, budget *int) (calcSheet, error) {
	sheet := calcSheet{name: calcAttr(start.Attr, calcTable, "name"), minCol: calcMaxColumns}
	rowNumber := 0
	var merges []calcMerge
	for {
		if ctx.Err() != nil {
			return sheet, ctx.Err()
		}
		token, err := decoder.Token()
		if err != nil {
			return sheet, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if token.Name.Space != calcTable {
				if err := decoder.Skip(); err != nil {
					return sheet, err
				}
				continue
			}
			switch token.Name.Local {
			case "table-row-group", "table-rows", "table-header-rows":
				continue
			case "table-row":
				row, nextMerges, err := readCalcRow(decoder, token, rowNumber)
				if err != nil {
					return sheet, err
				}
				repeat := calcRepeat(token.Attr, "number-rows-repeated", calcMaxRows-rowNumber)
				if rowNumber >= calcMaxRows && len(row.cells) > 0 {
					return sheet, errSpreadsheetTooLarge
				}
				endRow := min(rowNumber+repeat, calcMaxRows)
				for rowNumber < endRow && len(merges) > 0 {
					filled := calcRow{cells: make([]calcCell, 0, len(merges)+len(row.cells))}
					for _, merge := range merges {
						filled.cells = append(filled.cells, merge.calcCell)
					}
					filled.cells = append(filled.cells, row.cells...)
					if err := sheet.addRow(filled, 1, budget); err != nil {
						return sheet, err
					}
					rowNumber++
					merges = activeCalcMerges(merges, rowNumber)
				}
				if remaining := endRow - rowNumber; remaining > 0 {
					if err := sheet.addRow(row, remaining, budget); err != nil {
						return sheet, err
					}
				}
				rowNumber = endRow
				merges = append(merges, nextMerges...)
			default:
				if err := decoder.Skip(); err != nil {
					return sheet, err
				}
			}
		case xml.EndElement:
			if token.Name == start.Name {
				return sheet, nil
			}
		}
	}
}

func (sheet *calcSheet) addRow(row calcRow, repeat int, budget *int) error {
	if len(row.cells) == 0 {
		return nil
	}
	used := 0
	for _, cell := range row.cells {
		sheet.minCol, sheet.maxCol = min(sheet.minCol, cell.start), max(sheet.maxCol, cell.end)
		used += cell.end - cell.start
	}
	if repeat > *budget/used {
		return errSpreadsheetTooLarge
	}
	*budget -= used * repeat
	for i := 0; i < repeat; i++ {
		sheet.rows = append(sheet.rows, row)
	}
	return nil
}

func activeCalcMerges(merges []calcMerge, row int) []calcMerge {
	active := merges[:0]
	for _, merge := range merges {
		if merge.endRow > row {
			active = append(active, merge)
		}
	}
	return active
}

func readCalcRow(decoder *xml.Decoder, start xml.StartElement, rowNumber int) (calcRow, []calcMerge, error) {
	row := calcRow{}
	var merges []calcMerge
	column := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return row, nil, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if token.Name.Space != calcTable || (token.Name.Local != "table-cell" && token.Name.Local != "covered-table-cell") {
				if err := decoder.Skip(); err != nil {
					return row, nil, err
				}
				continue
			}
			count := calcRepeat(token.Attr, "number-columns-repeated", calcMaxColumns-column)
			if token.Name.Local == "covered-table-cell" {
				column += count
				if err := decoder.Skip(); err != nil {
					return row, nil, err
				}
				continue
			}
			value, err := readCalcCell(decoder, token)
			if err != nil {
				return row, nil, err
			}
			if value != "" && column < calcMaxColumns {
				width := calcRepeat(token.Attr, "number-columns-spanned", calcMaxColumns-column)
				height := calcRepeat(token.Attr, "number-rows-spanned", calcMaxRows-rowNumber)
				cell := calcCell{start: column, end: min(calcMaxColumns, column+max(count, width)), value: value}
				row.cells = append(row.cells, cell)
				if height > 1 {
					merges = append(merges, calcMerge{calcCell: cell, endRow: rowNumber + height})
				}
			}
			column += count
		case xml.EndElement:
			if token.Name == start.Name {
				return row, merges, nil
			}
		}
	}
}

func readCalcCell(decoder *xml.Decoder, start xml.StartElement) (string, error) {
	var text strings.Builder
	var paragraphs int
	depth := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return "", err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if token.Name != (xml.Name{Space: calcText, Local: "p"}) {
					if err := decoder.Skip(); err != nil {
						return "", err
					}
					continue
				}
				if paragraphs > 0 {
					text.WriteByte('\n')
				}
				paragraphs++
			}
			depth++
			if token.Name.Space == calcText {
				switch token.Name.Local {
				case "line-break":
					text.WriteByte('\n')
				case "s", "tab":
					text.WriteByte(' ')
				}
			}
		case xml.CharData:
			if depth > 0 {
				text.Write(token)
				if text.Len() > calcMaxMarkdown {
					return "", errSpreadsheetTooLarge
				}
			}
		case xml.EndElement:
			if depth > 0 {
				depth--
				continue
			}
			if token.Name == start.Name {
				value := text.String()
				if paragraphs == 0 {
					value = findCalcCellValue(start.Attr)
				}
				return normalizeCalcCell(value), nil
			}
		}
	}
}

func findCalcCellValue(attrs []xml.Attr) string {
	for _, name := range []string{"string-value", "value", "date-value", "time-value", "boolean-value"} {
		if value := calcAttr(attrs, calcOffice, name); value != "" {
			return value
		}
	}
	return ""
}

func cleanCalcName(value string) string {
	return cleanCalcText(strings.Join(strings.Fields(value), " "))
}

func cleanCalcText(value string) string {
	return strings.NewReplacer("\\", "\\\\", "|", "\\|", "<", "&lt;", ">", "&gt;", "\x00", "").Replace(value)
}

func normalizeCalcCell(value string) string {
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(value, "\r", ""), "\n") {
		if text := cleanCalcName(line); text != "" {
			lines = append(lines, text)
		}
	}
	return strings.Join(lines, "<br>")
}

func writeCalcSheet(output *strings.Builder, sheet calcSheet) error {
	fmt.Fprintf(output, "\n## 工作表：%s\n\n", cleanCalcName(sheet.name))
	if len(sheet.rows) == 0 {
		output.WriteString("> 该工作表为空。\n")
		return nil
	}
	width := sheet.maxCol - sheet.minCol
	if width*len(sheet.rows) > calcMaxCells {
		return errSpreadsheetTooLarge
	}
	fmt.Fprintf(output, "> %d 行 x %d 列。\n\n", len(sheet.rows), width)
	header := calcHeader(sheet.rows)
	headerStart := calcHeaderStart(sheet.rows, header)
	start := 0
	titles := make([]string, width)
	if header >= 0 {
		for _, row := range sheet.rows[:headerStart] {
			fmt.Fprintf(output, "> 表格说明：%s\n\n", strings.Join(calcDistinct(row), "；"))
		}
		for _, row := range sheet.rows[headerStart : header+1] {
			for _, cell := range row.cells {
				for column := cell.start; column < cell.end; column++ {
					index := column - sheet.minCol
					if titles[index] == "" {
						titles[index] = cell.value
					} else if parts := strings.Split(titles[index], " / "); parts[len(parts)-1] != cell.value {
						titles[index] += " / " + cell.value
					}
				}
			}
		}
		start = header + 1
	}
	separator := make([]string, width)
	for index := range titles {
		separator[index] = "---"
		if titles[index] == "" {
			titles[index] = fmt.Sprintf("列%d", index+1)
		}
	}
	rowValues := make([]string, width)
	writeRow := func(values []string) error {
		length := 3 + len(values)*3
		for _, value := range values {
			length += len(value)
		}
		if output.Len()+length > calcMaxMarkdown {
			return errSpreadsheetTooLarge
		}
		output.WriteString("| ")
		for _, value := range values {
			output.WriteString(value)
			output.WriteString(" | ")
		}
		output.WriteByte('\n')
		return nil
	}
	for i := start; i < len(sheet.rows) || i == start; i++ {
		if (i-start)%200 == 0 {
			if i != start {
				output.WriteByte('\n')
			}
			if err := writeRow(titles); err != nil {
				return err
			}
			if err := writeRow(separator); err != nil {
				return err
			}
		}
		if i == len(sheet.rows) {
			break
		}
		clear(rowValues)
		for _, cell := range sheet.rows[i].cells {
			for column := cell.start; column < cell.end; column++ {
				rowValues[column-sheet.minCol] = cell.value
			}
		}
		if err := writeRow(rowValues); err != nil {
			return err
		}
	}
	return nil
}

func calcHeader(rows []calcRow) int {
	best, maxScore := -1, 1
	for i, row := range rows[:min(len(rows), 20)] {
		score := len(calcDistinct(row))
		if score > maxScore {
			best, maxScore = i, score
		}
	}
	return best
}

func calcHeaderStart(rows []calcRow, header int) int {
	if header <= 0 {
		return max(0, header)
	}
	occupied := func(row calcRow) int {
		total := 0
		for _, cell := range row.cells {
			total += cell.end - cell.start
		}
		return total
	}
	minimum := max(3, (3*occupied(rows[header])+3)/4)
	start := header
	for i := header - 1; i >= max(0, header-2); i-- {
		if len(calcDistinct(rows[i])) < 2 || occupied(rows[i]) < minimum {
			break
		}
		start = i
	}
	return start
}

func calcDistinct(row calcRow) []string {
	seen := make(map[string]bool)
	var result []string
	for _, cell := range row.cells {
		if !seen[cell.value] {
			seen[cell.value] = true
			result = append(result, cell.value)
		}
	}
	return result
}
