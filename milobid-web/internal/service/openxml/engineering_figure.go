package openxml

import (
	"fmt"
	"strings"
)

// EngineeringFigureInput 描述待嵌入 Word 章节的施工图件（进度图或现场总平面布置图）。
type EngineeringFigureInput struct {
	ChartID   string
	ChartType string
	Title     string
	AssetRef  string
	Width     int
	Height    int
	Grayscale bool
}

// ChooseA4FigureSize 根据图件真实像素宽高比选择最适配 A4 版心的 Word 画框尺寸。
// 结合 data-yb-fit="contain"，宽图/甘特图/总平图可占 80%~90% A4 版心宽度且不发生裁切。
func ChooseA4FigureSize(width, height int) FigureSize {
	if width > 0 && height > 0 {
		ratio := float64(width) / float64(height)
		switch {
		case ratio >= 1.65:
			return SizePanorama // 90% 宽（16:9 上界）
		case ratio >= 1.15:
			return SizeWide // 80% 宽（3:2 上界）
		default:
			return SizeSquare // 65% 宽（1:1 上界）
		}
	}
	return SizeWide
}

// FormatEngineeringFigureCaption 生成符合工程投标文件习惯的规范图注。
func FormatEngineeringFigureCaption(index int, sectionNumber, title string) string {
	clean := strings.TrimSpace(title)
	if clean == "" {
		clean = "工程施工图件"
	}
	if strings.HasPrefix(clean, "图") {
		return clean
	}
	if index < 1 {
		index = 1
	}
	secNum := strings.TrimSpace(sectionNumber)
	if secNum != "" {
		return fmt.Sprintf("图%s-%d %s", secNum, index, clean)
	}
	return fmt.Sprintf("图%d %s", index, clean)
}

// BuildEngineeringFigure 构造适配 A4 版面与受限 HTML 规范的工程图件 Figure。
func BuildEngineeringFigure(input EngineeringFigureInput, figureIndex int, sectionNumber string) Figure {
	caption := FormatEngineeringFigureCaption(figureIndex, sectionNumber, input.Title)
	alt := strings.TrimSpace(input.Title)
	if alt == "" {
		alt = caption
	}
	if input.Grayscale {
		alt += "（暗标黑白合规版）"
	}
	id := "fig_chart_" + sanitizeID(input.ChartID)
	if id == "fig_chart_" {
		id = fmt.Sprintf("fig_chart_%d", max(1, figureIndex))
	}
	return Figure{
		ID:         id,
		Size:       ChooseA4FigureSize(input.Width, input.Height),
		AssetRef:   strings.TrimSpace(input.AssetRef),
		Alt:        alt,
		Caption:    caption,
		Generation: "htmlImage",
		Fit:        "contain",
	}
}

// RenderEngineeringFigureBlock 将工程图件 Figure 渲染为符合 RestrictedBody 与 OpenXmlHelper 双重校验的受限 HTML 块。
func RenderEngineeringFigureBlock(f Figure) string {
	size := f.Size
	if size == "" {
		size = SizeWide
	}
	fit := f.Fit
	if fit != "cover" && fit != "contain" {
		fit = "contain"
	}
	var sb strings.Builder
	sb.WriteString("<!-- milobid:block -->\n")
	sb.WriteString(fmt.Sprintf(`<figure data-yb-size="%s" data-yb-fit="%s">`, escapeAttr(string(size)), escapeAttr(fit)))
	sb.WriteString(fmt.Sprintf(`<img alt="%s" data-yb-asset-ref="%s" />`, escapeAttr(f.Alt), escapeAttr(f.AssetRef)))
	if strings.TrimSpace(f.Caption) != "" {
		sb.WriteString(fmt.Sprintf(`<figcaption>%s</figcaption>`, escapeHTML(strings.TrimSpace(f.Caption))))
	}
	sb.WriteString("</figure>\n")
	return sb.String()
}

// AppendEngineeringFiguresToRestrictedBody 将工程图件安全追加到已有受限 HTML 正文末尾并校验通过。
func AppendEngineeringFiguresToRestrictedBody(stored string, figures []Figure) (string, error) {
	if len(figures) == 0 {
		return stored, nil
	}
	var extra strings.Builder
	for _, fig := range figures {
		if strings.TrimSpace(fig.AssetRef) == "" {
			continue
		}
		extra.WriteString(RenderEngineeringFigureBlock(fig))
	}
	if extra.Len() == 0 {
		return stored, nil
	}
	raw, marked := strings.CutPrefix(stored, RestrictedBodyPrefix)
	if !marked {
		return EncodeRestrictedBody(extra.String())
	}
	return EncodeRestrictedBody(raw + "\n" + extra.String())
}
