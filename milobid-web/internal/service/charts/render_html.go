package charts

import (
	"fmt"
	"html"
	"math"
	"strings"
)

// RenderScheduleGanttHTML 生成可供 Chromium 2x 高清渲染的施工进度横道图（甘特图）HTML/SVG。
func RenderScheduleGanttHTML(title string, spec ScheduleSpec, grayscale bool) string {
	cpm := ComputeCPM(spec.Tasks)
	totalDays := cpm.TotalDurationDays
	if totalDays <= 0 {
		totalDays = maxInt(spec.TotalDurationDays, 30)
	}

	// 颜色方案：暗标使用纯黑/深灰/虚线高对比，明标使用专业工程蓝红配色
	bg := "#ffffff"
	fg := "#0f172a"
	muted := "#475569"
	border := "#cbd5e1"
	gridLine := "#e2e8f0"
	headerBg := "#f1f5f9"
	critFill := "#dc2626"
	nonCritFill := "#4f46e5"
	floatStroke := "#94a3b8"
	if grayscale {
		fg = "#000000"
		muted = "#262626"
		border = "#171717"
		gridLine = "#d4d4d4"
		headerBg = "#f5f5f5"
		critFill = "#000000"
		nonCritFill = "#737373"
		floatStroke = "#404040"
	}

	const (
		canvasW    = 1200.0
		leftMargin = 24.0
		colNoW     = 46.0
		colNameW   = 270.0
		colDurW    = 74.0
		colEsEfW   = 96.0
		tableW     = colNoW + colNameW + colDurW + colEsEfW
		rightPad   = 28.0
		chartX     = leftMargin + tableW
		chartW     = canvasW - chartX - rightPad
		headerH    = 62.0
		subHeadH   = 38.0
		rowH       = 36.0
		legendH    = 48.0
	)

	rowCount := len(cpm.Tasks)
	if rowCount == 0 {
		rowCount = 1
	}
	svgH := headerH + subHeadH + float64(rowCount)*rowH + legendH + 16.0

	var sb strings.Builder
	sb.WriteString(`<div style="background:#ffffff;padding:8px;">`)
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f" style="display:block;width:100%%;height:auto;font-family:'Noto Sans CJK SC','Microsoft YaHei',sans-serif;background:%s;">`,
		canvasW, svgH, canvasW, svgH, bg)

	// 标题栏
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" {
		cleanTitle = "施工进度计划横道图（甘特图）"
	}
	critLabel := strings.Join(cpm.CriticalPathCodes, " → ")
	if critLabel == "" {
		critLabel = "—"
	}
	startHint := strings.TrimSpace(spec.StartDate)
	if startHint == "" {
		startHint = "第 1 天"
	}
	fmt.Fprintf(&sb, `<text x="%.1f" y="28" font-size="18" font-weight="700" fill="%s">%s</text>`,
		leftMargin, fg, html.EscapeString(cleanTitle))
	fmt.Fprintf(&sb, `<text x="%.1f" y="49" font-size="12" fill="%s">计划总工期：%d 天 ｜ 基准开工：%s ｜ 关键线路：%s%s</text>`,
		leftMargin, muted, totalDays, html.EscapeString(startHint), html.EscapeString(critLabel),
		ternaryStr(grayscale, " ｜ 暗标高对比黑白版", ""))

	// 表头背景与外框
	tableTop := headerH
	bodyH := float64(rowCount) * rowH
	fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s" stroke="%s" stroke-width="1.2"/>`,
		leftMargin, tableTop, canvasW-leftMargin-rightPad, subHeadH, headerBg, border)
	fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="none" stroke="%s" stroke-width="1.2"/>`,
		leftMargin, tableTop, canvasW-leftMargin-rightPad, subHeadH+bodyH, border)

	// 列标题
	colPositions := []struct {
		x, w  float64
		label string
	}{
		{leftMargin, colNoW, "代号"},
		{leftMargin + colNoW, colNameW, "施工工序名称"},
		{leftMargin + colNoW + colNameW, colDurW, "工期(天)"},
		{leftMargin + colNoW + colNameW + colDurW, colEsEfW, "起止时间"},
	}
	for _, col := range colPositions {
		fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="1"/>`,
			col.x+col.w, tableTop, col.x+col.w, tableTop+subHeadH+bodyH, border)
		fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="12.5" font-weight="700" fill="%s">%s</text>`,
			col.x+col.w/2, tableTop+24, fg, html.EscapeString(col.label))
	}

	// 时间刻度
	ticks := 6
	if totalDays <= 30 {
		ticks = 5
	} else if totalDays > 180 {
		ticks = 8
	}
	for t := 0; t <= ticks; t++ {
		day := int(math.Round(float64(totalDays) * float64(t) / float64(ticks)))
		tx := chartX + chartW*(float64(day)/float64(totalDays))
		if t > 0 && t < ticks {
			fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="1" stroke-dasharray="3,3"/>`,
				tx, tableTop+subHeadH, tx, tableTop+subHeadH+bodyH, gridLine)
		}
		anchor := "middle"
		labelX := tx
		if t == 0 {
			anchor = "start"
			labelX = tx + 4
		} else if t == ticks {
			anchor = "end"
			labelX = tx - 4
		}
		fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" text-anchor="%s" font-size="11.5" font-weight="600" fill="%s">D%d</text>`,
			labelX, tableTop+24, anchor, muted, day)
	}

	// 逐行工序与横道条
	for i, ct := range cpm.Tasks {
		ry := tableTop + subHeadH + float64(i)*rowH
		if i%2 == 1 {
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="#fafafa"/>`,
				leftMargin, ry, canvasW-leftMargin-rightPad, rowH)
		}
		fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="0.9"/>`,
			leftMargin, ry+rowH, canvasW-rightPad, ry+rowH, gridLine)

		textY := ry + 23
		codeLabel := ct.Task.Code
		if ct.IsCritical {
			codeLabel += "*"
		}
		weight := "500"
		if ct.IsCritical {
			weight = "700"
		}
		fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="12" font-weight="700" fill="%s">%s</text>`,
			leftMargin+colNoW/2, textY, ternaryStr(ct.IsCritical, critFill, fg), html.EscapeString(codeLabel))
		fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" font-size="12" font-weight="%s" fill="%s">%s</text>`,
			leftMargin+colNoW+10, textY, weight, fg, html.EscapeString(truncateRunes(ct.Task.Name, 20)))
		fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="12" font-weight="%s" fill="%s">%d</text>`,
			leftMargin+colNoW+colNameW+colDurW/2, textY, weight, fg, ct.Duration)
		fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="11.5" fill="%s">D%d~D%d</text>`,
			leftMargin+colNoW+colNameW+colDurW+colEsEfW/2, textY, muted, ct.ES, ct.EF)

		// 甘特条
		bx := chartX + chartW*(float64(ct.ES)/float64(totalDays))
		bw := math.Max(6.0, chartW*(float64(ct.Duration)/float64(totalDays)))
		by := ry + 9
		bh := 18.0
		fill := nonCritFill
		if ct.IsCritical {
			fill = critFill
		}
		if grayscale && !ct.IsCritical {
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3" fill="#ffffff" stroke="%s" stroke-width="1.6"/>`,
				bx, by, bw, bh, fg)
		} else {
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3" fill="%s"/>`,
				bx, by, bw, bh, fill)
		}

		// 总时差虚线
		if ct.TF > 0 {
			fx2 := chartX + chartW*(float64(ct.EF+ct.TF)/float64(totalDays))
			fy := by + bh/2
			fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="1.6" stroke-dasharray="4,3"/>`,
				bx+bw, fy, fx2, fy, floatStroke)
			fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="1.4"/>`,
				fx2, fy-4, fx2, fy+4, floatStroke)
		}

		// 条形右侧数值标签
		labelText := fmt.Sprintf("%dd", ct.Duration)
		if ct.TF > 0 {
			labelText = fmt.Sprintf("%dd (TF:%d)", ct.Duration, ct.TF)
		}
		tx := bx + bw + 6
		if ct.TF > 0 {
			tx = chartX + chartW*(float64(ct.EF+ct.TF)/float64(totalDays)) + 6
		}
		if tx+68 < canvasW-rightPad {
			fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" font-size="11" fill="%s">%s</text>`,
				tx, by+13, muted, html.EscapeString(labelText))
		}
	}

	// 图例区
	ly := tableTop + subHeadH + bodyH + 26
	fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="18" height="10" rx="2" fill="%s"/>`, leftMargin, ly-9, critFill)
	fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" font-size="12" font-weight="600" fill="%s">关键工序（TF=0，标 *）</text>`, leftMargin+24, ly, fg)

	if grayscale {
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="18" height="10" rx="2" fill="#ffffff" stroke="%s" stroke-width="1.5"/>`, leftMargin+185, ly-9, fg)
	} else {
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="18" height="10" rx="2" fill="%s"/>`, leftMargin+185, ly-9, nonCritFill)
	}
	fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" font-size="12" fill="%s">非关键工序</text>`, leftMargin+209, ly, fg)

	fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="1.8" stroke-dasharray="4,3"/>`,
		leftMargin+295, ly-4, leftMargin+322, ly-4, floatStroke)
	fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" font-size="12" fill="%s">总时差（TF 机动时间）</text>`, leftMargin+328, ly, fg)

	sb.WriteString(`</svg></div>`)
	return sb.String()
}

// RenderScheduleNetworkHTML 生成可供 Chromium 2x 高清渲染的双代号网络图（AOA SVG）HTML。
func RenderScheduleNetworkHTML(title string, spec ScheduleSpec, grayscale bool) string {
	cpm := ComputeCPM(spec.Tasks)
	graph := BuildAOAGraph(cpm)

	fg := "#0f172a"
	muted := "#475569"
	border := "#cbd5e1"
	critColor := "#dc2626"
	normalColor := "#334155"
	nodeFill := "#ffffff"
	nodeCritFill := "#fef2f2"
	if grayscale {
		fg = "#000000"
		muted = "#262626"
		border = "#171717"
		critColor = "#000000"
		normalColor = "#525252"
		nodeFill = "#ffffff"
		nodeCritFill = "#f5f5f5"
	}

	const headerH = 66.0
	const legendH = 50.0
	totalW := math.Max(1120.0, graph.Width)
	totalH := headerH + graph.Height + legendH

	nodeByID := make(map[int]AOANode, len(graph.Nodes))
	nodeCrit := make(map[int]bool, len(graph.Nodes))
	for _, n := range graph.Nodes {
		nodeByID[n.ID] = n
	}
	for _, e := range graph.Edges {
		if e.IsCritical {
			nodeCrit[e.From] = true
			nodeCrit[e.To] = true
		}
	}

	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" {
		cleanTitle = "施工进度双代号网络计划图"
	}
	critLabel := strings.Join(cpm.CriticalPathCodes, " → ")
	if critLabel == "" {
		critLabel = "—"
	}

	var sb strings.Builder
	sb.WriteString(`<div style="background:#ffffff;padding:8px;">`)
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f" style="display:block;width:100%%;height:auto;font-family:'Noto Sans CJK SC','Microsoft YaHei',sans-serif;background:#ffffff;">`,
		totalW, totalH, totalW, totalH)

	// 箭头 marker 定义
	fmt.Fprintf(&sb, `<defs>
  <marker id="arr-crit" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M 0 1 L 10 5 L 0 9 z" fill="%s"/></marker>
  <marker id="arr-norm" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6.5" markerHeight="6.5" orient="auto-start-reverse"><path d="M 0 1 L 10 5 L 0 9 z" fill="%s"/></marker>
</defs>`, critColor, normalColor)

	// 外边框与标题
	fmt.Fprintf(&sb, `<rect x="12" y="10" width="%.1f" height="%.1f" rx="6" fill="#ffffff" stroke="%s" stroke-width="1.2"/>`,
		totalW-24, totalH-20, border)
	fmt.Fprintf(&sb, `<text x="28" y="36" font-size="18" font-weight="700" fill="%s">%s</text>`,
		fg, html.EscapeString(cleanTitle))
	fmt.Fprintf(&sb, `<text x="28" y="56" font-size="12" fill="%s">双代号网络计划（AOA） ｜ 计算总工期：%d 天 ｜ 关键线路：%s%s</text>`,
		muted, cpm.TotalDurationDays, html.EscapeString(critLabel),
		ternaryStr(grayscale, " ｜ 暗标黑白高对比", ""))

	// 绘制箭线
	const rNode = 22.0
	for _, e := range graph.Edges {
		u, okU := nodeByID[e.From]
		v, okV := nodeByID[e.To]
		if !okU || !okV {
			continue
		}
		ux, uy := u.X, u.Y+headerH
		vx, vy := v.X, v.Y+headerH
		dx := vx - ux
		dy := vy - uy
		dist := math.Hypot(dx, dy)
		if dist < 1 {
			continue
		}
		sx := ux + (dx/dist)*rNode
		sy := uy + (dy/dist)*rNode
		ex := vx - (dx/dist)*(rNode+3)
		ey := vy - (dy/dist)*(rNode+3)

		stroke := normalColor
		strokeW := 1.6
		marker := "url(#arr-norm)"
		if e.IsCritical {
			stroke = critColor
			strokeW = 3.0
			marker = "url(#arr-crit)"
		}
		dash := ""
		if e.IsDummy {
			dash = ` stroke-dasharray="6,4"`
			if !e.IsCritical {
				strokeW = 1.4
			}
		}

		// 若两节点水平跨度较大且 y 相同，稍微错开中点文字；正常直连箭线
		fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="%.1f"%s marker-end="%s"/>`,
			sx, sy, ex, ey, stroke, strokeW, dash, marker)
		if e.IsCritical && grayscale && !e.IsDummy {
			// 暗标黑白下给关键线路加细双线标记，视觉更鲜明
			nx, ny := -dy/dist*2.6, dx/dist*2.6
			fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="1.1"/>`,
				sx+nx, sy+ny, ex+nx, ey+ny, critColor)
		}

		if !e.IsDummy {
			mx := (sx + ex) / 2
			my := (sy + ey) / 2
			angle := math.Atan2(dy, dx) * 180 / math.Pi
			if angle > 65 || angle < -65 {
				angle = 0
			}
			label := fmt.Sprintf("%s·%s", e.Code, truncateRunes(e.Name, 10))
			durLabel := fmt.Sprintf("%d 天", e.Duration)
			fmt.Fprintf(&sb, `<g transform="translate(%.1f,%.1f) rotate(%.1f)">`, mx, my, angle)
			fmt.Fprintf(&sb, `<rect x="-62" y="-22" width="124" height="17" rx="3" fill="#ffffff" fill-opacity="0.92"/>`)
			fmt.Fprintf(&sb, `<text x="0" y="-9" text-anchor="middle" font-size="11.5" font-weight="%s" fill="%s">%s</text>`,
				ternaryStr(e.IsCritical, "700", "600"), ternaryStr(e.IsCritical, critColor, fg), html.EscapeString(label))
			fmt.Fprintf(&sb, `<rect x="-26" y="4" width="52" height="15" rx="3" fill="#ffffff" fill-opacity="0.92"/>`)
			fmt.Fprintf(&sb, `<text x="0" y="15" text-anchor="middle" font-size="11" font-weight="%s" fill="%s">%s</text>`,
				ternaryStr(e.IsCritical, "700", "500"), ternaryStr(e.IsCritical, critColor, muted), html.EscapeString(durLabel))
			sb.WriteString(`</g>`)
		}
	}

	// 绘制圆圈事件节点
	for _, n := range graph.Nodes {
		cx, cy := n.X, n.Y+headerH
		isCrit := nodeCrit[n.ID]
		stroke := normalColor
		fill := nodeFill
		sw := 1.6
		if isCrit {
			stroke = critColor
			fill = nodeCritFill
			sw = 2.4
		}
		fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s" stroke="%s" stroke-width="%.1f"/>`,
			cx, cy, rNode, fill, stroke, sw)
		fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="13.5" font-weight="700" fill="%s">%s</text>`,
			cx, cy+5, ternaryStr(isCrit, critColor, fg), html.EscapeString(n.Label))
		fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="10" fill="%s">ET:%d / LT:%d</text>`,
			cx, cy+rNode+13, muted, n.ET, n.LT)
	}

	// 图例
	ly := totalH - 22
	fmt.Fprintf(&sb, `<line x1="28" y1="%.1f" x2="64" y2="%.1f" stroke="%s" stroke-width="3" marker-end="url(#arr-crit)"/>`, ly-4, ly-4, critColor)
	fmt.Fprintf(&sb, `<text x="72" y="%.1f" font-size="12" font-weight="600" fill="%s">关键线路实工作</text>`, ly, fg)

	fmt.Fprintf(&sb, `<line x1="186" y1="%.1f" x2="222" y2="%.1f" stroke="%s" stroke-width="1.6" marker-end="url(#arr-norm)"/>`, ly-4, ly-4, normalColor)
	fmt.Fprintf(&sb, `<text x="230" y="%.1f" font-size="12" fill="%s">非关键实工作</text>`, ly, fg)

	fmt.Fprintf(&sb, `<line x1="336" y1="%.1f" x2="372" y2="%.1f" stroke="%s" stroke-width="1.5" stroke-dasharray="6,4" marker-end="url(#arr-norm)"/>`, ly-4, ly-4, normalColor)
	fmt.Fprintf(&sb, `<text x="380" y="%.1f" font-size="12" fill="%s">虚箭线（逻辑关系）</text>`, ly, fg)

	fmt.Fprintf(&sb, `<circle cx="534" cy="%.1f" r="9" fill="#ffffff" stroke="%s" stroke-width="1.6"/>`, ly-4, normalColor)
	fmt.Fprintf(&sb, `<text x="534" y="%.1f" text-anchor="middle" font-size="10" font-weight="700" fill="%s">i</text>`, ly, fg)
	fmt.Fprintf(&sb, `<text x="550" y="%.1f" font-size="12" fill="%s">事件节点（ET 最早 / LT 最迟时间）</text>`, ly, fg)

	sb.WriteString(`</svg></div>`)
	return sb.String()
}

// RenderSiteLayoutHTML 当未上传前端画布截图时，按现场总平面布置图 spec_json 由 Chromium 渲染高清矢量 PNG。
func RenderSiteLayoutHTML(title string, spec SiteLayoutSpec, bgDataURL string, grayscale bool) string {
	cw := float64(spec.CanvasWidth)
	ch := float64(spec.CanvasHeight)
	if cw <= 0 {
		cw = 1200
	}
	if ch <= 0 {
		ch = 760
	}

	fg := "#0f172a"
	border := "#334155"
	grid := "#e2e8f0"
	if grayscale {
		fg = "#000000"
		border = "#000000"
		grid = "#d4d4d4"
	}

	var sb strings.Builder
	sb.WriteString(`<div style="background:#ffffff;padding:8px;">`)
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f" style="display:block;width:100%%;height:auto;font-family:'Noto Sans CJK SC','Microsoft YaHei',sans-serif;background:#ffffff;">`,
		cw, ch, cw, ch)

	// 网格底纹
	sb.WriteString(`<defs>`)
	fmt.Fprintf(&sb, `<pattern id="sl-grid" width="40" height="40" patternUnits="userSpaceOnUse"><path d="M 40 0 L 0 0 0 40" fill="none" stroke="%s" stroke-width="0.8"/></pattern>`, grid)
	if grayscale || spec.Background.Grayscale {
		contrast := spec.Background.Contrast
		if contrast <= 0 {
			contrast = 1.25
		}
		fmt.Fprintf(&sb, `<filter id="sl-bw"><feColorMatrix type="saturate" values="0"/><feComponentTransfer><feFuncR type="linear" slope="%.2f" intercept="%.2f"/><feFuncG type="linear" slope="%.2f" intercept="%.2f"/><feFuncB type="linear" slope="%.2f" intercept="%.2f"/></feComponentTransfer></filter>`,
			contrast, (1-contrast)/2, contrast, (1-contrast)/2, contrast, (1-contrast)/2)
	}
	sb.WriteString(`</defs>`)

	fmt.Fprintf(&sb, `<rect x="0" y="0" width="%.0f" height="%.0f" fill="#ffffff"/>`, cw, ch)
	fmt.Fprintf(&sb, `<rect x="12" y="12" width="%.0f" height="%.0f" fill="url(#sl-grid)" stroke="%s" stroke-width="1.6"/>`,
		cw-24, ch-24, border)

	// 底图
	if bgDataURL != "" {
		op := spec.Background.Opacity
		if op <= 0 {
			op = 0.85
		}
		sc := spec.Background.Scale
		if sc <= 0 {
			sc = 1.0
		}
		filterAttr := ""
		if grayscale || spec.Background.Grayscale {
			filterAttr = ` filter="url(#sl-bw)"`
		}
		preserve := "xMidYMid meet"
		if spec.Background.Fit == "cover" {
			preserve = "xMidYMid slice"
		}
		fmt.Fprintf(&sb, `<g opacity="%.2f"%s transform="translate(%.1f,%.1f) scale(%.2f)"><image href="%s" x="16" y="16" width="%.0f" height="%.0f" preserveAspectRatio="%s"/></g>`,
			op, filterAttr, spec.Background.OffsetX, spec.Background.OffsetY, sc, html.EscapeString(bgDataURL), cw-32, ch-32, preserve)
	}

	// 图元
	seenKinds := make(map[string]string)
	legendOrder := make([]string, 0)
	for _, el := range spec.Elements {
		w := el.Width
		if w <= 0 {
			w = 96
		}
		h := el.Height
		if h <= 0 {
			h = 46
		}
		color := siteElementColor(el.Kind, grayscale)
		cx := el.X
		cy := el.Y
		fmt.Fprintf(&sb, `<g transform="translate(%.1f,%.1f) rotate(%.1f)">`, cx, cy, el.Rotation)
		switch el.Kind {
		case "tower_crane":
			rad := el.Radius
			if rad <= 0 {
				rad = 120
			}
			fmt.Fprintf(&sb, `<circle cx="0" cy="0" r="%.1f" fill="%s" fill-opacity="0.06" stroke="%s" stroke-width="1.6" stroke-dasharray="7,4"/>`,
				rad, color, color)
			fmt.Fprintf(&sb, `<line x1="0" y1="0" x2="%.1f" y2="-18" stroke="%s" stroke-width="3"/>`, rad*0.86, color)
			fmt.Fprintf(&sb, `<rect x="-10" y="-10" width="20" height="20" fill="#ffffff" stroke="%s" stroke-width="2"/>`, color)
			fmt.Fprintf(&sb, `<line x1="-10" y1="-10" x2="10" y2="10" stroke="%s" stroke-width="1.5"/>`, color)
			fmt.Fprintf(&sb, `<line x1="10" y1="-10" x2="-10" y2="10" stroke="%s" stroke-width="1.5"/>`, color)
			fmt.Fprintf(&sb, `<text x="0" y="24" text-anchor="middle" font-size="12" font-weight="700" fill="%s">%s</text>`, fg, html.EscapeString(el.Label))
		case "fence", "red_line", "river_flood", "underground_pipe":
			dash := ""
			if el.Kind == "red_line" {
				dash = ` stroke-dasharray="12,4,3,4"`
			} else if el.Kind == "underground_pipe" {
				dash = ` stroke-dasharray="6,4"`
			} else if el.Kind == "fence" {
				dash = ` stroke-dasharray="10,4"`
			}
			fmt.Fprintf(&sb, `<line x1="%.1f" y1="0" x2="%.1f" y2="0" stroke="%s" stroke-width="3.2"%s/>`, -w/2, w/2, color, dash)
			fmt.Fprintf(&sb, `<rect x="-46" y="-22" width="92" height="18" rx="3" fill="#ffffff" fill-opacity="0.9"/>`)
			fmt.Fprintf(&sb, `<text x="0" y="-9" text-anchor="middle" font-size="11.5" font-weight="700" fill="%s">%s</text>`, color, html.EscapeString(el.Label))
		case "temp_road":
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="4" fill="#e2e8f0" stroke="%s" stroke-width="1.5"/>`, -w/2, -h/2, w, h, color)
			fmt.Fprintf(&sb, `<line x1="%.1f" y1="0" x2="%.1f" y2="0" stroke="%s" stroke-width="1.6" stroke-dasharray="8,6"/>`, -w/2+8, w/2-8, fg)
			fmt.Fprintf(&sb, `<text x="0" y="4" text-anchor="middle" font-size="11.5" font-weight="700" fill="%s">%s</text>`, fg, html.EscapeString(el.Label))
		case "traffic_arrow":
			fmt.Fprintf(&sb, `<line x1="%.1f" y1="0" x2="%.1f" y2="0" stroke="%s" stroke-width="4"/>`, -w/2, w/2-12, color)
			fmt.Fprintf(&sb, `<polygon points="%.1f,-8 %.1f,0 %.1f,8" fill="%s"/>`, w/2-14, w/2, w/2-14, color)
			fmt.Fprintf(&sb, `<text x="0" y="-11" text-anchor="middle" font-size="11.5" font-weight="700" fill="%s">%s</text>`, color, html.EscapeString(el.Label))
		default:
			fillBg := "#ffffff"
			if el.Kind == "high_voltage" {
				fillBg = ternaryStr(grayscale, "#f5f5f5", "#fef2f2")
			}
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="5" fill="%s" stroke="%s" stroke-width="2"/>`,
				-w/2, -h/2, w, h, fillBg, color)
			fmt.Fprintf(&sb, `<text x="0" y="5" text-anchor="middle" font-size="12" font-weight="700" fill="%s">%s</text>`,
				fg, html.EscapeString(el.Label))
		}
		sb.WriteString(`</g>`)

		if _, exists := seenKinds[el.Kind]; !exists {
			seenKinds[el.Kind] = el.Label
			legendOrder = append(legendOrder, el.Kind)
		}
	}

	// 指北针
	showNorth := spec.ShowNorthArrow == nil || *spec.ShowNorthArrow
	if showNorth {
		nx, ny := cw-56, 62.0
		fmt.Fprintf(&sb, `<g transform="translate(%.1f,%.1f)">`, nx, ny)
		fmt.Fprintf(&sb, `<circle cx="0" cy="0" r="24" fill="#ffffff" fill-opacity="0.92" stroke="%s" stroke-width="1.4"/>`, border)
		fmt.Fprintf(&sb, `<polygon points="0,-18 -7,10 0,4" fill="%s"/>`, fg)
		fmt.Fprintf(&sb, `<polygon points="0,-18 7,10 0,4" fill="#ffffff" stroke="%s" stroke-width="1.2"/>`, fg)
		fmt.Fprintf(&sb, `<text x="0" y="-27" text-anchor="middle" font-size="12" font-weight="800" fill="%s">N</text>`, fg)
		sb.WriteString(`</g>`)
	}

	// 图名与比例尺框（左下角）
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" {
		cleanTitle = "施工现场总平面布置图"
	}
	scaleLbl := strings.TrimSpace(spec.ScaleLabel)
	if scaleLbl == "" {
		scaleLbl = "1:500"
	}
	fmt.Fprintf(&sb, `<rect x="24" y="%.1f" width="320" height="52" rx="4" fill="#ffffff" fill-opacity="0.94" stroke="%s" stroke-width="1.4"/>`, ch-76, border)
	fmt.Fprintf(&sb, `<text x="36" y="%.1f" font-size="14" font-weight="700" fill="%s">%s</text>`, ch-52, fg, html.EscapeString(cleanTitle))
	fmt.Fprintf(&sb, `<text x="36" y="%.1f" font-size="11.5" fill="%s">比例尺 %s%s</text>`,
		ch-33, fg, html.EscapeString(scaleLbl), ternaryStr(grayscale, " ｜ 暗标高对比黑白版", ""))

	// 自动图例（右下角）
	showLegend := spec.ShowLegend == nil || *spec.ShowLegend
	if showLegend && len(legendOrder) > 0 {
		cols := 2
		if len(legendOrder) <= 4 {
			cols = 1
		}
		rows := int(math.Ceil(float64(len(legendOrder)) / float64(cols)))
		lw := float64(cols)*152 + 24
		lh := float64(rows)*24 + 34
		lx := cw - lw - 24
		ly := ch - lh - 24
		fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="5" fill="#ffffff" fill-opacity="0.94" stroke="%s" stroke-width="1.4"/>`,
			lx, ly, lw, lh, border)
		fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" font-size="12.5" font-weight="700" fill="%s">图 例</text>`, lx+12, ly+20, fg)
		for idx, kind := range legendOrder {
			col := idx / rows
			row := idx % rows
			ix := lx + 14 + float64(col)*152
			iy := ly + 40 + float64(row)*24
			c := siteElementColor(kind, grayscale)
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="14" height="10" rx="2" fill="#ffffff" stroke="%s" stroke-width="2"/>`, ix, iy-9, c)
			fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" font-size="11.5" fill="%s">%s</text>`,
				ix+20, iy, fg, html.EscapeString(siteElementDefaultLabel(kind)))
		}
	}

	sb.WriteString(`</svg></div>`)
	return sb.String()
}

func siteElementColor(kind string, grayscale bool) string {
	if grayscale {
		switch kind {
		case "high_voltage", "red_line", "tower_crane", "entrance":
			return "#000000"
		case "river_flood", "underground_pipe", "traffic_arrow":
			return "#262626"
		default:
			return "#404040"
		}
	}
	switch kind {
	case "office", "entrance":
		return "#2563eb"
	case "processing", "storage", "rebar_shed":
		return "#0d9488"
	case "car_wash", "power_room":
		return "#4f46e5"
	case "tower_crane", "hoist", "pump_truck":
		return "#d97706"
	case "fence", "temp_road":
		return "#475569"
	case "traffic_arrow":
		return "#059669"
	case "red_line", "high_voltage":
		return "#dc2626"
	case "river_flood":
		return "#0284c7"
	case "underground_pipe":
		return "#7c3aed"
	default:
		return "#334155"
	}
}

func siteElementDefaultLabel(kind string) string {
	labels := map[string]string{
		"office":           "项目部/临建办公区",
		"processing":       "材料加工区",
		"storage":          "材料堆场",
		"rebar_shed":       "钢筋棚",
		"car_wash":         "洗车槽/沉淀池",
		"power_room":       "配电房",
		"entrance":         "主出入口",
		"tower_crane":      "塔吊（含覆盖半径）",
		"hoist":            "施工电梯",
		"pump_truck":       "混凝土泵车",
		"fence":            "施工围挡线",
		"temp_road":        "临时便道",
		"traffic_arrow":    "交通导改流向",
		"red_line":         "红线/用地边界",
		"high_voltage":     "高压线安全警示区",
		"river_flood":      "河道/防汛警戒线",
		"underground_pipe": "既有地下管线",
	}
	if v, ok := labels[kind]; ok {
		return v
	}
	return kind
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen || maxLen <= 0 {
		return string(r)
	}
	if maxLen <= 1 {
		return string(r[:maxLen])
	}
	return string(r[:maxLen-1]) + "…"
}

func ternaryStr(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
