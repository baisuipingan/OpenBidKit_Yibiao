package docparse

import (
	"html"
	"strings"
)

type docxTable struct {
	rows   [][]*docxTableCell
	cell   *docxTableCell
	nested bool
}

type docxTableCell struct {
	text      strings.Builder
	paragraph strings.Builder
	blocks    []docxCellBlock
}

type docxCellBlock struct {
	paragraph string
	table     *docxTable
}

func (cell *docxTableCell) flushParagraph() {
	text := strings.TrimSpace(cell.paragraph.String())
	cell.paragraph.Reset()
	if text != "" {
		cell.blocks = append(cell.blocks, docxCellBlock{paragraph: text})
	}
}

func (table *docxTable) writeHTML(out *strings.Builder) {
	out.WriteString("<table><tbody>")
	for _, row := range table.rows {
		out.WriteString("<tr>")
		for _, cell := range row {
			out.WriteString("<td>")
			for _, block := range cell.blocks {
				if block.table != nil {
					block.table.writeHTML(out)
					continue
				}
				out.WriteString("<p>")
				out.WriteString(block.paragraph)
				out.WriteString("</p>")
			}
			out.WriteString("</td>")
		}
		out.WriteString("</tr>")
	}
	out.WriteString("</tbody></table>")
}

var htmlTableLineBreaks = strings.NewReplacer("\r", " ", "\n", " ")

func (cell *docxTableCell) writeText(text string, inTextRun bool) {
	cell.text.WriteString(text)
	if inTextRun {
		cell.paragraph.WriteString(html.EscapeString(htmlTableLineBreaks.Replace(text)))
	}
}

func (cell *docxTableCell) writeImage(reference string) {
	cell.text.WriteString(markdownImage(reference))
	cell.paragraph.WriteString(`<img src="` + html.EscapeString(reference) + `" alt="原方案图片">`)
}

func markdownImage(reference string) string {
	return " ![原方案图片](" + reference + ") "
}

// writeMarkdownRow returns the end of the physical row before its separator.
func writeMarkdownRow(out *strings.Builder, cells []*docxTableCell) int {
	if len(cells) == 0 {
		return out.Len()
	}
	out.WriteByte('|')
	for _, cell := range cells {
		out.WriteString(" " + strings.TrimSpace(cell.text.String()) + " |")
	}
	out.WriteByte('\n')
	end := out.Len()
	out.WriteString("|" + strings.Repeat(" --- |", len(cells)) + "\n")
	return end
}
