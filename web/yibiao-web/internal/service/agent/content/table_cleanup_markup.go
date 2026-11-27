package content

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/openxml"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type tableCleanupCell struct {
	name                    string
	node                    *html.Node
	row, column             int
	rows, columns           int
	columnHeader, rowHeader bool
}

type tableCleanupRow struct {
	cells []*tableCleanupCell
}

func cleanSectionDataTables(source string) (string, bool, error) {
	body, marked, err := openxml.DecodeRestrictedBody(source)
	if err != nil || !marked {
		return source, false, err
	}
	nodes, err := parseWordRepairFragment(body.HTML)
	if err != nil {
		return source, false, err
	}
	var output []*html.Node
	changed := false
	for _, node := range nodes {
		if isDataTable(node) {
			blocks, err := tableTextBlocks(node)
			if err != nil {
				return source, false, err
			}
			output = append(output, blocks...)
			changed = true
		} else {
			output = append(output, node)
		}
	}
	if !changed {
		return source, false, nil
	}
	var raw strings.Builder
	for _, node := range output {
		if err := html.Render(&raw, node); err != nil {
			return source, false, err
		}
		raw.WriteByte('\n')
	}
	result, err := openxml.ParseRestrictedBody(raw.String())
	if err != nil {
		return source, false, err
	}
	if !slices.Equal(result.AssetRefs, body.AssetRefs) {
		return source, false, fmt.Errorf("转换会改变原有图片引用")
	}
	return openxml.RestrictedBodyPrefix + result.HTML, true, nil
}

func isDataTable(node *html.Node) bool {
	if node.DataAtom != atom.Table {
		return false
	}
	switch tableAttribute(node, "data-yb-preset") {
	case "imageText", "twoImages", "threeImages", "fourImages":
		return false
	default:
		return true
	}
}

func tableAttribute(node *html.Node, name string) string {
	for _, attr := range node.Attr {
		if attr.Key == name {
			return attr.Val
		}
	}
	return ""
}

func tableSpan(node *html.Node, name string) int {
	size, _ := strconv.Atoi(tableAttribute(node, name))
	return max(1, size)
}

// Track horizontal and vertical merges within each row group. HTML table
// row spans are confined to the tbody, thead or tfoot that owns the cell.
func tableGrid(table *html.Node) ([]tableCleanupRow, []*tableCleanupCell, error) {
	preset := tableAttribute(table, "data-yb-preset")
	var rows []tableCleanupRow
	var headers []*tableCleanupCell
	for group := table.FirstChild; group != nil; group = group.NextSibling {
		switch group.DataAtom {
		case atom.Thead, atom.Tbody, atom.Tfoot:
		default:
			continue
		}
		rowCount := 0
		for row := group.FirstChild; row != nil; row = row.NextSibling {
			if row.DataAtom == atom.Tr {
				rowCount++
			}
		}
		endRow := len(rows) + rowCount
		occupied := make(map[int]int)
		for row := group.FirstChild; row != nil; row = row.NextSibling {
			if row.DataAtom != atom.Tr {
				continue
			}
			rowIndex := len(rows)
			entry := tableCleanupRow{}
			column := 0
			columnHeaderRow := group.DataAtom == atom.Thead || rowIndex == 0 && unscopedTableHeaderRow(row)
			for node := row.FirstChild; node != nil; node = node.NextSibling {
				if node.DataAtom != atom.Th && node.DataAtom != atom.Td {
					continue
				}
				for occupied[column] > rowIndex {
					column++
				}
				scope := tableAttribute(node, "scope")
				cell := &tableCleanupCell{
					node: node, row: rowIndex, column: column,
					rows: min(tableSpan(node, "rowspan"), endRow-rowIndex), columns: tableSpan(node, "colspan"),
					columnHeader: scope == "col" || columnHeaderRow && scope != "row",
					rowHeader: scope == "row" || scope == "" && node.DataAtom == atom.Th &&
						group.DataAtom != atom.Thead && column == 0 &&
						(preset == "headerColumn" || preset == "headerRowAndColumn"),
				}
				if cell.columnHeader || cell.rowHeader {
					cell.name = tableLabel(node)
				}
				for end := column + cell.columns; column < end; column++ {
					if occupied[column] > rowIndex {
						return nil, nil, fmt.Errorf("第 %d 行的合并单元格有重叠", rowIndex+1)
					}
					occupied[column] = rowIndex + cell.rows
				}
				entry.cells = append(entry.cells, cell)
				if cell.columnHeader {
					headers = append(headers, cell)
				}
			}
			rows = append(rows, entry)
		}
	}
	return rows, headers, nil
}

func unscopedTableHeaderRow(row *html.Node) bool {
	hasHeader := false
	for cell := row.FirstChild; cell != nil; cell = cell.NextSibling {
		if cell.Type != html.ElementNode {
			continue
		}
		if cell.DataAtom != atom.Th || tableAttribute(cell, "scope") == "row" {
			return false
		}
		hasHeader = true
	}
	return hasHeader
}

func tableTextBlocks(table *html.Node) ([]*html.Node, error) {
	rows, columnHeaders, err := tableGrid(table)
	if err != nil {
		return nil, err
	}
	var output []*html.Node
	for child := table.FirstChild; child != nil; child = child.NextSibling {
		if child.DataAtom == atom.Caption {
			if err := appendTableCell(&output, child, "", ""); err != nil {
				return nil, err
			}
		}
	}
	var continuingHeaders []*tableCleanupCell
	for rowIndex, row := range rows {
		continuingHeaders = slices.DeleteFunc(continuingHeaders, func(cell *tableCleanupCell) bool {
			return rowIndex >= cell.row+cell.rows
		})
		label := fmt.Sprintf("第 %d 行", rowIndex+1)
		for _, header := range continuingHeaders {
			if header.name != "" {
				label += " · " + header.name
			}
		}
		for _, cell := range row.cells {
			if cell.rowHeader && cell.rows > 1 {
				continuingHeaders = append(continuingHeaders, cell)
			}
		}
		// Keep the row label even for all-empty rows and rows composed only of
		// carried cells, so a following value can still name its original row.
		rowHeading := tableElement(atom.P)
		rowHeading.AppendChild(tableBold(label))
		output = append(output, rowHeading)
		for _, cell := range row.cells {
			field := tableCellLabel(cell, columnHeaders)
			coverage := ""
			if cell.rows > 1 {
				coverage = fmt.Sprintf("（第 %d 至 %d 行）", cell.row+1, cell.row+cell.rows)
			}
			if err := appendTableCell(&output, cell.node, field, coverage); err != nil {
				return nil, err
			}
		}
	}
	return output, nil
}

func tableCellLabel(cell *tableCleanupCell, headers []*tableCleanupCell) string {
	var labels []string
	for _, header := range headers {
		if cell.columnHeader || header.row > cell.row ||
			cell.column >= header.column+header.columns || header.column >= cell.column+cell.columns {
			continue
		}
		if header.name != "" {
			labels = append(labels, header.name)
		}
	}
	switch {
	case len(labels) > 0:
		return strings.Join(labels, " / ")
	case cell.columnHeader:
		return "表头"
	case cell.rowHeader:
		return "行标题"
	case cell.columns > 1:
		return fmt.Sprintf("第 %d 至 %d 列", cell.column+1, cell.column+cell.columns)
	default:
		return fmt.Sprintf("第 %d 列", cell.column+1)
	}
}

func tableLabel(node *html.Node) string {
	var text strings.Builder
	var visit func(*html.Node)
	visit = func(child *html.Node) {
		switch {
		case child.Type == html.TextNode:
			text.WriteString(child.Data)
		case child.DataAtom == atom.Br:
			text.WriteByte(' ')
		default:
			for item := child.FirstChild; item != nil; item = item.NextSibling {
				visit(item)
			}
			switch child.DataAtom {
			case atom.P, atom.Li, atom.Figcaption:
				text.WriteByte(' ')
			}
		}
	}
	visit(node)
	return strings.Join(strings.Fields(text.String()), " ")
}

// Move rich cell content into its new document blocks without rewriting
// text, numbers, formulas, lists, figures or image references.
func appendTableCell(output *[]*html.Node, cell *html.Node, label, suffix string) error {
	var paragraph *html.Node
	if label != "" {
		paragraph = tableElement(atom.P)
		paragraph.AppendChild(tableBold(label + suffix + "："))
	}
	flush := func() {
		if paragraph != nil {
			*output = append(*output, paragraph)
			paragraph = nil
		}
	}
	for child := cell.FirstChild; child != nil; {
		next := child.NextSibling
		cell.RemoveChild(child)
		switch child.DataAtom {
		case atom.P:
			if paragraph == nil {
				paragraph = child
			} else {
				for child.FirstChild != nil {
					inline := child.FirstChild
					child.RemoveChild(inline)
					paragraph.AppendChild(inline)
				}
			}
			flush()
		case atom.Table:
			flush()
			if isDataTable(child) {
				blocks, err := tableTextBlocks(child)
				if err != nil {
					return err
				}
				*output = append(*output, blocks...)
			} else {
				*output = append(*output, child)
			}
		case atom.Ol, atom.Ul, atom.Figure:
			flush()
			*output = append(*output, child)
		default:
			if paragraph == nil && child.Type == html.TextNode && strings.TrimSpace(child.Data) == "" {
				break
			}
			if paragraph == nil {
				paragraph = tableElement(atom.P)
			}
			paragraph.AppendChild(child)
		}
		child = next
	}
	flush()
	return nil
}

func tableElement(tag atom.Atom) *html.Node {
	return &html.Node{Type: html.ElementNode, Data: tag.String(), DataAtom: tag}
}

func tableBold(label string) *html.Node {
	node := tableElement(atom.Strong)
	node.AppendChild(&html.Node{Type: html.TextNode, Data: label})
	return node
}
