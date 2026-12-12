package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const MIME = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

type Sheet struct {
	Name    string
	Headers []string
	Widths  []int
	Rows    [][]any
}

type Percentage float64

const header = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
const mainNS = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
const docRelationships = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
const pkgRelationships = "http://schemas.openxmlformats.org/package/2006/relationships"

func Write(output io.Writer, sheets []Sheet) error {
	archive := zip.NewWriter(output)
	workbook := strings.Builder{}
	contentTypes := strings.Builder{}
	relations := strings.Builder{}
	for i, sheet := range sheets {
		n := i + 1
		fmt.Fprintf(&workbook, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, escaped(sheet.Name), n, n)
		fmt.Fprintf(&contentTypes, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, n)
		fmt.Fprintf(&relations, `<Relationship Id="rId%d" Type="%s/worksheet" Target="worksheets/sheet%d.xml"/>`, n, docRelationships, n)
		entry, err := archive.Create(fmt.Sprintf("xl/worksheets/sheet%d.xml", n))
		if err != nil {
			return err
		}
		if err := writeSheet(entry, sheet); err != nil {
			return err
		}
	}
	parts := []struct{ name, content string }{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` + contentTypes.String() + `</Types>`},
		{"_rels/.rels", `<Relationships xmlns="` + pkgRelationships + `"><Relationship Id="rId1" Type="` + docRelationships + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="` + pkgRelationships + `">` + relations.String() + `<Relationship Id="rIdStyles" Type="` + docRelationships + `/styles" Target="styles.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="` + mainNS + `" xmlns:r="` + docRelationships + `"><sheets>` + workbook.String() + `</sheets></workbook>`},
		{"xl/styles.xml", styles},
	}
	for _, part := range parts {
		entry, err := archive.Create(part.name)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(entry, header+part.content); err != nil {
			return err
		}
	}
	return archive.Close()
}

const styles = `<styleSheet xmlns="` + mainNS + `">
<fonts count="2"><font><sz val="11"/><name val="Arial"/></font><font><b/><sz val="11"/><color rgb="FFFFFFFF"/><name val="Arial"/></font></fonts>
<fills count="3"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill><fill><patternFill patternType="solid"><fgColor rgb="FF244769"/><bgColor indexed="64"/></patternFill></fill></fills>
<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>
<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>
<cellXfs count="4"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1"/><xf numFmtId="10" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0" applyAlignment="1"><alignment vertical="top" wrapText="1"/></xf></cellXfs>
<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>
</styleSheet>`

func writeSheet(output io.Writer, sheet Sheet) error {
	var render strings.Builder
	fmt.Fprintf(&render, `%s<worksheet xmlns="%s"><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><cols>`, header, mainNS)
	for index, width := range sheet.Widths {
		fmt.Fprintf(&render, `<col min="%d" max="%d" width="%d" customWidth="1"/>`, index+1, index+1, width)
	}
	render.WriteString("</cols><sheetData>")
	headerRow := make([]any, len(sheet.Headers))
	for i, label := range sheet.Headers {
		headerRow[i] = label
	}
	writeRow(&render, 1, headerRow, true)
	for index, row := range sheet.Rows {
		writeRow(&render, index+2, row, false)
	}
	fmt.Fprintf(&render, `</sheetData><autoFilter ref="A1:%s%d"/></worksheet>`, columnName(len(sheet.Headers)), len(sheet.Rows)+1)
	_, err := io.WriteString(output, render.String())
	return err
}

func writeRow(output *strings.Builder, row int, values []any, isHeader bool) {
	fmt.Fprintf(output, `<row r="%d">`, row)
	for i, value := range values {
		ref := columnName(i+1) + strconv.Itoa(row)
		switch typed := value.(type) {
		case int, int32, int64, float64, Percentage:
			style := 0
			if percent, ok := value.(Percentage); ok {
				style, typed = 2, float64(percent)
			}
			fmt.Fprintf(output, `<c r="%s" s="%d"><v>%v</v></c>`, ref, style, typed)
		case string:
			style := 3
			if isHeader {
				style = 1
			}
			fmt.Fprintf(output, `<c r="%s" s="%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, style, escaped(typed))
		}
	}
	output.WriteString("</row>")
}

func columnName(index int) string {
	result := ""
	for index > 0 {
		index--
		result = string(rune('A'+index%26)) + result
		index /= 26
	}
	return result
}

func escaped(value string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(value))
	return buf.String()
}
