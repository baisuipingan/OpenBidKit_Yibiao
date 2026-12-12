// Package docparse 把文档转成 Markdown。
//
// 支持的格式：
//   - .docx  → 用 mammoth 等价的纯 Go 方案（ZIP + XML 解析）
//   - .pdf   → 用 pdftotext（poppler）或纯 Go 解析，纯扫描件按关键页转图多模态识图
//   - .doc/.wps → 先用 LibreOffice 转 docx，再解析
//   - .xls/.xlsx → 用 LibreOffice Calc 解析工作表并生成工程量清单结构化摘要
//   - .png/.jpg/.jpeg/.webp → 调用多模态视觉模型提取施工图纸工程要点（含 OCR 兜底）
//   - .txt/.md  → 直接读
//
// 与桌面版的差异：
//
//	桌面版用 mammoth（Node 库）+ pdf-parse，全套 JS。
//	Web 版 Go 没有等价的成熟库，策略：
//	  1. docx 自己解析（ZIP + document.xml），保留结构
//	  2. pdf / doc 走 LibreOffice headless 或 pdftotext
//
// 关键要求（来自桌面版）：保留标题层级和表格结构，
// 因为后续的目录生成和正文生成依赖这些结构。
package docparse

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"milobid-web/internal/service/textutil"
)

// VisionAnalyzer 是图像/扫描件多模态解析回调，由上层注入租户配置的多模态模型调用能力。
type VisionAnalyzer func(ctx context.Context, prompt string, imageDataURL string) (string, error)

// Options 控制文档解析的可选能力（如图纸多模态识图）。
type Options struct {
	Vision VisionAnalyzer
}

// Result 是解析结果。
type Result struct {
	Markdown     string `json:"markdown"`
	FullMarkdown string `json:"-"`
	ParserLabel  string `json:"parserLabel"`
	// Pages 页数（PDF）
	Pages      int              `json:"pages,omitempty"`
	WordBlocks []WordBlockLines `json:"-"`
}

// WordBlockLines maps a top-level Word body block to zero-based Markdown lines.
// TableRows maps physical rows of a top-level table, excluding generated
// Markdown separators. Unsupported table structures have no row map.
type WordBlockLines struct {
	Lines     []int
	TableRows [][]int
}

// ToMarkdown 把文档转成 Markdown。
//
// 按扩展名分派解析器。
func ToMarkdown(ctx context.Context, path string) (*Result, error) {
	return ToMarkdownWithOptions(ctx, path, Options{})
}

// ToMarkdownWithOptions 支持传入多模态视觉回调等扩展参数解析文档。
func ToMarkdownWithOptions(ctx context.Context, path string, opts Options) (*Result, error) {
	ext := strings.ToLower(filepath.Ext(path))

	switch ext {
	case ".md", ".markdown", ".txt":
		return parsePlainText(path)
	case ".docx":
		return parseDocx(path)
	case ".doc", ".wps":
		// 先转 docx 再解析
		return parseLegacyDoc(ctx, path)
	case ".pdf":
		return parsePDFWithOptions(ctx, path, opts)
	case ".xls", ".xlsx":
		return parseSpreadsheet(ctx, path)
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
		return parseDrawingImage(ctx, path, opts.Vision)
	default:
		return nil, fmt.Errorf("不支持的文件格式：%s", ext)
	}
}

// parsePlainText 直接读取纯文本。
func parsePlainText(path string) (*Result, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取文件失败: %w", err)
	}
	return &Result{
		Markdown:    string(data),
		ParserLabel: "local",
	}, nil
}

// parseDocx 解析 .docx。
//
// 实现方式：docx 是 ZIP 包，里面 word/document.xml 是正文。
// 解析 XML 提取段落、标题、表格，转成 Markdown。
//
// 为什么自己解析而不用第三方库：
//
//	Go 没有成熟的 docx → markdown 库（mammoth 只有 JS 版）。
//	docx 的 XML 结构稳定，自己解析可控且无依赖。
func parseDocx(path string) (*Result, error) {
	result, _, err := parseDocxDocument(context.Background(), path, false)
	return result, err
}

func parseDocxDocument(ctx context.Context, path string, preserveImages bool) (*Result, []EmbeddedImage, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, nil, fmt.Errorf("打开 docx 失败（文件可能损坏）: %w", err)
	}
	defer zr.Close()

	var docFile *zip.File
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			docFile = f
			break
		}
	}
	if docFile == nil {
		return nil, nil, fmt.Errorf("docx 内缺少 document.xml（不是有效的 Word 文件）")
	}

	rc, err := docFile.Open()
	if err != nil {
		return nil, nil, fmt.Errorf("读取 document.xml 失败: %w", err)
	}
	defer rc.Close()

	var media *docxMedia
	if preserveImages {
		media, err = newDocxMedia(zr)
		if err != nil {
			return nil, nil, err
		}
	}
	md, lines, err := convertDocumentXMLWithImages(ctx, rc, media)
	if err != nil {
		return nil, nil, err
	}
	var images []EmbeddedImage
	if media != nil {
		images = media.images
	}

	return &Result{
		Markdown:    md,
		ParserLabel: "local",
		WordBlocks:  lines,
	}, images, nil
}

// convertDocumentXML 把 WordprocessingML 转成 Markdown。
func convertDocumentXMLWithImages(ctx context.Context, r io.Reader, media *docxMedia) (string, []WordBlockLines, error) {
	dec := xml.NewDecoder(r)
	// 关闭严格模式：Word 生成的 XML 常有不规范之处
	dec.Strict = false
	dec.AutoClose = xml.HTMLAutoClose
	dec.Entity = xml.HTMLEntity

	var sb strings.Builder
	var (
		inParagraph bool
		paraStyle   string
		paraText    strings.Builder
		tables      []*docxTable
		// numPr 表示列表项
		isListItem bool
		level      int
	)

	flushParagraph := func() {
		text := strings.TrimSpace(paraText.String())
		paraText.Reset()
		if text == "" {
			return
		}

		// 按样式判断标题级别
		if lvl := headingLevel(paraStyle); lvl > 0 {
			sb.WriteString(strings.Repeat("#", lvl))
			sb.WriteString(" ")
			sb.WriteString(text)
			sb.WriteString("\n\n")
			return
		}

		// 列表项
		if isListItem {
			sb.WriteString(strings.Repeat("  ", level))
			sb.WriteString("- ")
			sb.WriteString(text)
			sb.WriteString("\n")
			return
		}

		sb.WriteString(text)
		sb.WriteString("\n\n")
	}

	// 当前处理的元素栈
	var stack []string
	type textSpan struct{ start, end int }
	type blockText struct {
		textSpan
		table        bool
		rowSpans     []textSpan
		complexTable bool
		wrapperStart int
	}
	var blocks []blockText
	depthInBody := func() int {
		for index := len(stack) - 1; index >= 0; index-- {
			if stack[index] == "body" {
				return len(stack) - index - 1
			}
		}
		return -1
	}
	isTableRow := func() bool {
		depth := depthInBody()
		switch depth {
		case 1:
			return stack[len(stack)-1] == "tbl"
		case 2:
			return stack[len(stack)-2] == "tbl" && stack[len(stack)-1] == "customXml"
		case 3:
			return stack[len(stack)-3] == "tbl" && stack[len(stack)-2] == "sdt" && stack[len(stack)-1] == "sdtContent"
		default:
			return false
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			if media != nil {
				return "", nil, fmt.Errorf("读取含图片的 Word 正文失败: %w", err)
			}
			// 解析出错时保留已解析内容，不整个失败
			break
		}

		var table *docxTable
		var cell *docxTableCell
		if len(tables) > 0 {
			table = tables[len(tables)-1]
			cell = table.cell
		}

		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if media != nil {
				reference, err := media.reference(t, len(stack))
				if err != nil {
					return "", nil, err
				}
				if reference != "" {
					if cell != nil {
						cell.writeImage(reference)
					} else if inParagraph {
						paraText.WriteString(markdownImage(reference))
					}
				}
			}
			if len(stack) > 0 && stack[len(stack)-1] == "body" {
				blocks = append(blocks, blockText{textSpan: textSpan{start: sb.Len()}, table: name == "tbl"})
			} else if len(blocks) > 0 && blocks[len(blocks)-1].table {
				block := &blocks[len(blocks)-1]
				if name == "tbl" || (name == "tr" && !isTableRow()) {
					block.complexTable = true
				}
				if (name == "sdt" || name == "customXml") && depthInBody() == 1 {
					block.wrapperStart = len(table.rows)
				}
			}
			stack = append(stack, name)

			switch name {
			case "p":
				if cell == nil {
					inParagraph = true
					paraStyle = ""
					isListItem = false
					level = 0
					paraText.Reset()
				}

			case "pStyle":
				if cell == nil {
					paraStyle = attrValue(t.Attr, "val")
				}

			case "numPr":
				if cell == nil {
					isListItem = true
				}

			case "ilvl":
				if cell == nil {
					level = atoiSafe(attrValue(t.Attr, "val"))
				}

			case "tbl":
				child := &docxTable{}
				if cell != nil {
					table.nested = true
					cell.flushParagraph()
					cell.blocks = append(cell.blocks, docxCellBlock{table: child})
				} else if table == nil && inParagraph {
					// A text box can embed a table inside a top-level paragraph.
					flushParagraph()
				}
				tables = append(tables, child)

			case "tr":
				if table != nil {
					table.rows = append(table.rows, nil)
				}

			case "tc":
				if table != nil && len(table.rows) > 0 {
					row := &table.rows[len(table.rows)-1]
					table.cell = &docxTableCell{}
					*row = append(*row, table.cell)
				}

			case "t":
				// 文本内容在 CharData 里处理

			case "tab":
				if cell != nil {
					cell.paragraph.WriteByte(' ')
				} else if inParagraph {
					paraText.WriteByte('\t')
				}

			case "br":
				if cell != nil {
					cell.paragraph.WriteString("<br>")
				} else if inParagraph {
					paraText.WriteByte(' ')
				}
			}

		case xml.CharData:
			text := string(t)
			if cell != nil {
				cell.writeText(text, len(stack) > 0 && stack[len(stack)-1] == "t")
			} else if inParagraph {
				paraText.WriteString(text)
			}

		case xml.EndElement:
			name := t.Name.Local
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			if media != nil {
				media.end(t, len(stack))
			}

			switch name {
			case "p":
				if cell != nil {
					cell.text.WriteByte(' ')
					cell.flushParagraph()
				} else if inParagraph {
					flushParagraph()
					inParagraph = false
				}

			case "tc":
				if table != nil {
					table.cell = nil
				}

			case "tbl":
				if table != nil {
					tables = tables[:len(tables)-1]
					if len(tables) != 0 {
						break
					}
					sb.WriteByte('\n')
					if table.nested {
						// A single HTML block keeps every nested row inside its outer cell.
						table.writeHTML(&sb)
						sb.WriteByte('\n')
					} else {
						for _, cells := range table.rows {
							row := textSpan{start: sb.Len(), end: writeMarkdownRow(&sb, cells)}
							if depthInBody() == 0 {
								block := &blocks[len(blocks)-1]
								block.rowSpans = append(block.rowSpans, row)
							}
						}
					}
					sb.WriteByte('\n')
				}
			}
			if (name == "sdt" || name == "customXml") && depthInBody() == 1 && stack[len(stack)-1] == "tbl" {
				block := &blocks[len(blocks)-1]
				if len(table.rows) == block.wrapperStart {
					block.complexTable = true
				}
			}
			if len(stack) > 0 && stack[len(stack)-1] == "body" && len(blocks) > 0 {
				blocks[len(blocks)-1].end = sb.Len()
			}
		}
	}

	// 收尾：最后一个段落
	if inParagraph {
		flushParagraph()
	}

	md := sb.String()
	// 清理多余空行
	for strings.Contains(md, "\n\n\n") {
		md = strings.ReplaceAll(md, "\n\n\n", "\n\n")
	}

	md = strings.TrimSpace(md)
	// Empty lines may be collapsed by the parser. Associate nonblank lines
	// in sequence so the stored Markdown and the Word ranges stay aligned.
	numbered := make([]int, 0)
	for index, line := range strings.Split(md, "\n") {
		if strings.TrimSpace(line) != "" {
			numbered = append(numbered, index)
		}
	}
	var sourceLines []WordBlockLines
	for _, block := range blocks {
		if block.end < block.start {
			return md + "\n", nil, nil
		}
		owned := WordBlockLines{}
		if !block.complexTable && len(block.rowSpans) > 0 {
			owned.TableRows = make([][]int, len(block.rowSpans))
		}
		position, row := block.start, 0
		for _, line := range strings.Split(sb.String()[block.start:block.end], "\n") {
			lineStart := position
			position += len(line) + 1
			if strings.TrimSpace(line) == "" {
				continue
			}
			if len(numbered) == 0 {
				return md + "\n", nil, nil
			}
			lineIndex := numbered[0]
			owned.Lines, numbered = append(owned.Lines, lineIndex), numbered[1:]
			if owned.TableRows != nil {
				for row < len(block.rowSpans) && lineStart >= block.rowSpans[row].end {
					row++
				}
				if row < len(block.rowSpans) && lineStart >= block.rowSpans[row].start {
					owned.TableRows[row] = append(owned.TableRows[row], lineIndex)
				}
			}
		}
		sourceLines = append(sourceLines, owned)
	}
	if len(numbered) != 0 {
		sourceLines = nil
	}
	return md + "\n", sourceLines, nil
}

// headingLevel 从样式名推断标题级别。
//
// Word 的标题样式通常是 "Heading1"、"1"、"标题 1" 等。
func headingLevel(style string) int {
	if style == "" {
		return 0
	}
	s := strings.ToLower(style)

	// Heading1 / heading1 / 标题1
	for i := 1; i <= 6; i++ {
		if strings.Contains(s, fmt.Sprintf("heading%d", i)) ||
			strings.Contains(s, fmt.Sprintf("heading %d", i)) ||
			strings.Contains(s, fmt.Sprintf("标题%d", i)) ||
			strings.Contains(s, fmt.Sprintf("标题 %d", i)) {
			return i
		}
	}

	// 纯数字样式（少见）
	if len(s) == 1 && s[0] >= '1' && s[0] <= '6' {
		return int(s[0] - '0')
	}

	// Title 视为一级
	if strings.Contains(s, "title") {
		return 1
	}

	return 0
}

// parseLegacyDoc 处理 .doc / .wps：先用 LibreOffice 转 docx。
func parseLegacyDoc(ctx context.Context, path string) (*Result, error) {
	tmpDir, err := os.MkdirTemp("", "milobid-doc-*")
	if err != nil {
		return nil, fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	converted, err := ConvertLegacyDocx(ctx, path, tmpDir)
	if err != nil {
		return nil, err
	}
	result, err := parseDocx(converted)
	if err != nil {
		return nil, err
	}
	result.ParserLabel = "libreoffice"
	return result, nil
}

// ConvertLegacyDocx writes a Word copy to the caller's working directory.
func ConvertLegacyDocx(ctx context.Context, source, workDir string) (string, error) {
	soffice, err := FindLibreOffice()
	if err != nil {
		return "", fmt.Errorf("需要先安装 LibreOffice 才能解析 %s 格式，或请另存为 .docx 后重试", filepath.Ext(source))
	}
	return convertWithLibreOffice(ctx, soffice, source, workDir, "docx")
}

func convertWithLibreOffice(ctx context.Context, office, source, workDir, format string) (string, error) {
	path, err := filepath.Abs(source)
	if err != nil {
		return "", err
	}
	profileDir, err := os.MkdirTemp(workDir, "profile-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(profileDir)
	ctx2, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	profileURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(profileDir)}).String()
	cmd := exec.CommandContext(ctx2, office,
		"-env:UserInstallation="+profileURL,
		"--headless", "--norestore", "--convert-to", format,
		"--outdir", workDir, path,
	)
	cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8", "TZ=UTC")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("LibreOffice 转换失败: %v（输出：%s）", err, textutil.Truncate(string(out), 300))
	}

	base := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
	extension, _, _ := strings.Cut(format, ":")
	converted := filepath.Join(workDir, base+"."+extension)
	if _, err := os.Stat(converted); err != nil {
		return "", fmt.Errorf("转换后文件不存在")
	}
	return converted, nil
}

// parsePDF 解析 PDF（文本过少时自动尝试扫描件关键页转图与视觉识图）。
//
// 优先用 pdftotext（poppler-utils，输出质量最好），
// 若为纯扫描图纸/图片 PDF 且配置了多模态或 OCR，则转图识别。
func parsePDF(ctx context.Context, path string) (*Result, error) {
	return parsePDFWithOptions(ctx, path, Options{})
}

func parsePDFWithOptions(ctx context.Context, path string, opts Options) (*Result, error) {
	pdftotext, err := exec.LookPath("pdftotext")
	if err != nil {
		return nil, fmt.Errorf("需要先安装 poppler-utils（pdftotext）才能解析 PDF")
	}

	tmpDir, err := os.MkdirTemp("", "milobid-pdf-*")
	if err != nil {
		return nil, fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	outFile := filepath.Join(tmpDir, "out.txt")

	ctx2, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	// -layout 保留原始版式（表格对齐），-enc UTF-8 保证中文
	cmd := exec.CommandContext(ctx2, pdftotext, "-layout", "-enc", "UTF-8", path, outFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("pdftotext 失败: %v（输出：%s）", err, textutil.Truncate(string(out), 300))
	}

	data, err := os.ReadFile(outFile)
	if err != nil {
		return nil, fmt.Errorf("读取转换结果失败: %w", err)
	}

	md := normalizePDFText(string(data))
	if utf8.RuneCountInString(strings.TrimSpace(md)) < 80 {
		if scanned, scanErr := parseScannedPDFPages(ctx, path, opts.Vision); scanErr == nil && scanned != nil &&
			utf8.RuneCountInString(strings.TrimSpace(scanned.Markdown)) > utf8.RuneCountInString(strings.TrimSpace(md)) {
			return scanned, nil
		}
	}

	return &Result{
		Markdown:    md,
		ParserLabel: "pdftotext",
	}, nil
}

// normalizePDFText 把 pdftotext 的输出整理成 Markdown。
//
// PDF 提取的文本没有结构信息，只能做基础整理：
//   - 去掉页眉页脚（重复出现的短行）
//   - 合并被硬换行打断的段落
//   - 识别明显的编号行作为小标题
func normalizePDFText(text string) string {
	lines := strings.Split(text, "\n")

	// 统计行频次，找出重复的页眉页脚
	freq := make(map[string]int)
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t != "" && len([]rune(t)) < 60 {
			freq[t]++
		}
	}

	var sb strings.Builder
	var para strings.Builder

	flushPara := func() {
		t := strings.TrimSpace(para.String())
		para.Reset()
		if t == "" {
			return
		}
		sb.WriteString(t)
		sb.WriteString("\n\n")
	}

	// 页眉页脚阈值：出现 3 次以上且很短
	isRepeated := func(s string) bool {
		return freq[s] >= 3 && len([]rune(s)) < 40
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// 空行 = 段落结束
		if trimmed == "" {
			flushPara()
			continue
		}

		// 页眉页脚
		if isRepeated(trimmed) {
			flushPara()
			continue
		}

		// 纯数字（页码）
		if isDigits(trimmed) && len(trimmed) < 6 {
			flushPara()
			continue
		}

		// 明显的编号标题：第一章、1.1、一、
		if looksLikeHeading(trimmed) {
			flushPara()
			// 按编号深度推断标题级别
			lvl := headingDepth(trimmed)
			sb.WriteString(strings.Repeat("#", lvl))
			sb.WriteString(" ")
			sb.WriteString(trimmed)
			sb.WriteString("\n\n")
			continue
		}

		// 普通正文：累积（PDF 的硬换行要合并）
		if para.Len() > 0 {
			para.WriteString(" ")
		}
		para.WriteString(trimmed)
	}
	flushPara()

	return strings.TrimSpace(sb.String()) + "\n"
}

// looksLikeHeading 判断一行是否像标题。
func looksLikeHeading(s string) bool {
	if len([]rune(s)) > 60 {
		return false
	}
	// 第一章 / 第一节 / 一、
	prefixes := []string{"第", "一、", "二、", "三、", "四、", "五、", "六、", "七、", "八、", "九、", "十、"}
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) && strings.ContainsAny(s, "章节、 ") {
			return true
		}
	}
	// 1.1 / 1.1.1
	if len(s) > 3 && s[0] >= '0' && s[0] <= '9' {
		if strings.Contains(s[:min(6, len(s))], ".") {
			return true
		}
	}
	return false
}

// headingDepth 推断标题深度。
func headingDepth(s string) int {
	// 第一章 → 1
	// 1.1 → 2
	// 1.1.1 → 3
	dots := strings.Count(s[:min(12, len(s))], ".")
	if dots > 0 {
		return min(dots+1, 4)
	}
	return 1
}

// FindLibreOffice 查找 LibreOffice 可执行文件。
func FindLibreOffice() (string, error) {
	candidates := []string{"soffice", "libreoffice"}
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
	}
	// 常见安装路径
	for _, p := range []string{
		"/usr/bin/libreoffice",
		"/usr/lib/libreoffice/program/soffice",
		"/Applications/LibreOffice.app/Contents/MacOS/soffice",
	} {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("未找到 LibreOffice")
}

// --- 工具函数 ---

func attrValue(attrs []xml.Attr, name string) string {
	for _, a := range attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func atoiSafe(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
