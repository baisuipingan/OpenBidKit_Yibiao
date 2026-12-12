// Package qualityfield locates explicit pending values without rewriting markup.
package qualityfield

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
	"milobid-web/internal/service/storage"
)

type Field struct {
	ID           string `json:"id"`
	Section      string `json:"sectionId,omitempty"`
	Title        string `json:"title"`
	Location     string `json:"location"`
	Name         string `json:"name"`
	Current      string `json:"current"`
	Context      string `json:"context"`
	WordLocation string `json:"wordLocation,omitempty"`
	Editable     bool   `json:"editable"`
	Before       string `json:"before,omitempty"`
	After        string `json:"after,omitempty"`
	start, end   int
}

var marker = regexp.MustCompile(`【(?:待填写|待补充|待确认|未填写|暂未填写|请填写|占位符)(?:[：: ]([^】\n]{1,120}))?】|\{\{(?:待填写[：:]?)?([\p{Han}a-zA-Z0-9_]{2,40})\}\}|\[(?:待填写|待补充|待确认|未填写|TBD|TODO)(?:[：:]([^\]\n]{1,80}))?\]|待填写|待补充|待确认|未填写|请在此输入|点击或轻触此处输入文字。?|_{3,}|＿{3,}|\b(?:TBD|TODO)\b`)
var label = regexp.MustCompile(`([\p{Han}a-zA-Z0-9（）()、]{2,32})\s*[：:]\s*$`)
var blankLabel = regexp.MustCompile(`(?:姓名|名称|编号|证号|日期|工期|电话|地址|金额|报价|负责人|项目经理|联系人|单位|签字|代表人|证书号|必填)$`)
var quote = regexp.MustCompile(`^(?:>|》|招标(?:文件)?原文|原文摘录|引用招标|示例[：:]|填表说明|填写说明)|(?:原文|条款)如下[：:]`)

func IsPlaceholder(v string) bool { return marker.MatchString(v) }

func Clip(s string, limit int) string {
	r := []rune(s)
	if len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}

// Only standalone labelled lines qualify. Never infer a value from an empty table cell.
func emptyLabel(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if !strings.HasSuffix(line, "：") && !strings.HasSuffix(line, ":") {
		return "", false
	}
	m := label.FindStringSubmatch(line)
	if len(m) < 2 || m[0] != line || !blankLabel.MatchString(m[1]) {
		return "", false
	}
	return m[1], true
}
func scan(line, prev, loc string, offset int) []Field {
	var out []Field
	if quote.MatchString(strings.TrimSpace(line)) {
		return nil
	}
	if name, ok := emptyLabel(line); ok {
		return []Field{{Name: name, Before: line, Context: line, Location: loc, start: offset + len(line), end: offset + len(line)}}
	}
	for _, m := range marker.FindAllStringSubmatchIndex(line, -1) {
		i, j := m[0], m[1]
		raw := line[i:j]
		name := ""
		for k := 2; k < len(m); k += 2 {
			if m[k] >= 0 {
				name = strings.TrimSpace(line[m[k]:m[k+1]])
			}
		}
		prefix := strings.TrimSpace(line[:i])
		suffix := strings.TrimSpace(line[j:])
		hint := label.FindStringSubmatch(prefix)
		if name == "" && len(hint) > 1 {
			name = hint[1]
		}
		if name == "" && prefix == "" && utf8.RuneCountInString(prev) <= 32 {
			name = strings.TrimRight(prev, "：:")
		}
		if strings.HasPrefix(raw, "_") || strings.HasPrefix(raw, "＿") {
			if !blankLabel.MatchString(name) || len(hint) == 0 {
				continue
			}
		}
		if raw == "待确认" || raw == "未填写" || raw == "待补充" || raw == "待填写" || raw == "TODO" || raw == "TBD" {
			if (prefix != "" && len(hint) == 0) || (suffix != "" && !strings.ContainsRune("，。；、;,）)", []rune(suffix)[0])) {
				continue
			}
		}
		if name == "" {
			name = "未命名字段"
		}
		before := []rune(line[:i])
		if len(before) > 55 {
			before = before[len(before)-55:]
		}
		out = append(out, Field{Name: name, Current: raw, Before: html.UnescapeString(string(before)), After: html.UnescapeString(Clip(line[j:], 55)), Context: html.UnescapeString(string(before) + raw + Clip(line[j:], 55)), Location: loc, start: offset + i, end: offset + j})
	}
	return out
}
func Source(id, title, body string, editable bool) []Field {
	if !marker.MatchString(body) && !strings.ContainsAny(body, "：:") {
		return nil
	}
	var fields []Field
	z := xhtml.NewTokenizer(strings.NewReader(body))
	pos, p, table, row, col, skip := 0, 0, 0, 0, 0, 0
	prev := ""
	cell := ""
	lineNo := 1
	for {
		typ := z.Next()
		if typ == xhtml.ErrorToken {
			break
		}
		raw := string(z.Raw())
		base := pos
		pos += len(raw)
		currentLine := lineNo
		lineNo += strings.Count(raw, "\n")
		if typ == xhtml.StartTagToken || typ == xhtml.EndTagToken {
			b, _ := z.TagName()
			tag := string(b)
			if typ == xhtml.EndTagToken {
				switch tag {
				case "blockquote", "script", "style", "code", "pre":
					if skip > 0 {
						skip--
					}
				case "td", "th":
					prev = strings.TrimSpace(cell)
					cell = ""
				case "table":
					col = 0
					prev = ""
				}
				continue
			}
			switch tag {
			case "blockquote", "script", "style", "code", "pre":
				skip++
			case "p", "li":
				p++
			case "table":
				table++
				row = 0
			case "tr":
				row++
				col = 0
				prev = ""
			case "td", "th":
				col++
			}
			continue
		}
		if typ != xhtml.TextToken || skip > 0 {
			continue
		}
		if col > 0 {
			cell += raw
		}
		for _, line := range strings.Split(raw, "\n") {
			loc := fmt.Sprintf("段落 %d", max(1, p))
			if col > 0 {
				loc = fmt.Sprintf("表 %d · 第 %d 行第 %d 列", table, row, col)
			} else if p == 0 {
				loc = fmt.Sprintf("第 %d 行", currentLine)
			}
			if strings.HasPrefix(strings.TrimSpace(line), "|") && !quote.MatchString(strings.TrimSpace(line)) {
				off := base
				prior := ""
				for k, v := range strings.Split(line, "|") {
					if _, blank := emptyLabel(v); !blank {
						fields = append(fields, scan(v, prior, fmt.Sprintf("%s · 第 %d 列", loc, k), off)...)
					}
					prior = strings.TrimSpace(v)
					off += len(v) + 1
				}
			} else {
				// A label followed by a separate inline run is not an empty value.
				if _, blank := emptyLabel(line); !blank || col == 0 && (base+len(line) == len(body) || strings.HasPrefix(body[base+len(line):], "\n") || strings.HasPrefix(body[base+len(line):], "</p>")) {
					fields = append(fields, scan(line, prev, loc, base)...)
				}
			}
			base += len(line) + 1
			currentLine++
		}
	}
	hash := storage.HashBytes([]byte(body))
	for i := range fields {
		f := &fields[i]
		f.Title = title
		f.Section = id
		f.ID = fmt.Sprintf("%s:%s:%d", id, hash, f.start)
		f.Editable = editable
	}
	return fields
}
func (f Field) Replace(body, value string) (string, error) {
	value = strings.TrimSpace(value)
	if !f.Editable || f.end < f.start || f.ID != fmt.Sprintf("%s:%s:%d", f.Section, storage.HashBytes([]byte(body)), f.start) || f.end > len(body) || body[f.start:f.end] != f.Current || value == "" || utf8.RuneCountInString(value) > 500 || strings.ContainsAny(value, "\r\n\x00<>|") || marker.MatchString(value) {
		return "", fmt.Errorf("字段已变化或填写内容无效，请核对后重试")
	}
	if strings.Contains(body, "section-html-v1") || strings.Contains(body, "<p>") || strings.Contains(body, "<td") {
		value = html.EscapeString(value)
	}
	return body[:f.start] + value + body[f.end:], nil
}

// Word reads text across split Word runs. Coordinates refer to the actual package part.
func Word(data []byte) ([]Field, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	var fields []Field
	for _, file := range z.File {
		if file.Name != "word/document.xml" && !strings.HasPrefix(file.Name, "word/header") && !strings.HasPrefix(file.Name, "word/footer") {
			continue
		}
		r, e := file.Open()
		if e != nil {
			return nil, e
		}
		d := xml.NewDecoder(io.LimitReader(r, 64<<20))
		p, table, row, col := 0, 0, 0, 0
		var text strings.Builder
		prev := ""
		part := strings.TrimSuffix(strings.TrimPrefix(file.Name, "word/"), ".xml")
		if part == "document" {
			part = "正文"
		}
		for {
			t, e := d.Token()
			if e == io.EOF {
				break
			}
			if e != nil {
				r.Close()
				return nil, e
			}
			switch v := t.(type) {
			case xml.StartElement:
				switch v.Name.Local {
				case "p":
					p++
					text.Reset()
				case "tbl":
					table++
					row = 0
				case "tr":
					row++
					col = 0
					prev = ""
				case "tc":
					col++
				case "t":
					var s string
					if err = d.DecodeElement(&s, &v); err != nil {
						r.Close()
						return nil, err
					}
					text.WriteString(s)
				}
			case xml.EndElement:
				switch v.Name.Local {
				case "tbl":
					col = 0
					prev = ""
				case "p":
					loc := fmt.Sprintf("Word %s · 第 %d 段", part, p)
					if col > 0 {
						loc += fmt.Sprintf(" · 表 %d 第 %d 行第 %d 列", table, row, col)
					}
					for _, f := range scan(text.String(), prev, loc, 0) {
						if col > 0 && f.Current == "" {
							continue
						}
						f.Title = "检查稿"
						f.ID = fmt.Sprintf("word:%d", len(fields))
						f.WordLocation = loc
						fields = append(fields, f)
					}
					if col > 0 {
						prev = strings.TrimSpace(text.String())
					}
				}
			}
		}
		r.Close()
	}
	return fields, nil
}
func Merge(source, word []Field) []Field {
	used := make([]bool, len(source))
	out := append([]Field(nil), source...)
	for _, w := range word {
		matched := -1
		for i, f := range source {
			if !used[i] && f.Current == w.Current && (f.Name == w.Name || f.Context == w.Context) {
				if f.Context == w.Context && f.Name == w.Name {
					matched = i
					break
				}
				if matched != -1 {
					matched = -2
				} else {
					matched = i
				}
			}
		}
		if matched >= 0 {
			used[matched] = true
			out[matched].WordLocation = w.WordLocation
		} else {
			out = append(out, w)
		}
	}
	return out
}
