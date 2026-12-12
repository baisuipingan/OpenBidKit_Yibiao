package handler

import (
	"context"

	"milobid-web/internal/service"
	"milobid-web/internal/service/charts"
	"milobid-web/internal/service/export"
	"milobid-web/internal/service/openxml"
)

// attachEngineeringCharts 将已绑定到对应章节的施工进度图与现场总平面布置图自动注入导出结构与内存配图字节。
func (h *Export) attachEngineeringCharts(
	ctx context.Context,
	exportReq *export.Request,
	state *service.PlanState,
	flat []flatEntry,
	requestedNodeIDs []string,
	wholeDocument bool,
) {
	if h.chartsSvc == nil || exportReq == nil || state == nil {
		return
	}
	blindMode := state.BidFormatMode == "blind"
	boundCharts, err := h.chartsSvc.ResolveBoundExportCharts(ctx, exportReq.TenantID, exportReq.ProjectID, blindMode)
	if err != nil || len(boundCharts) == 0 {
		return
	}

	// 支持通过 NodeID 或 ExternalID 匹配目录节点
	aliasToNodeID := make(map[string]string, len(state.Outline)*2)
	for _, n := range state.Outline {
		aliasToNodeID[n.NodeID] = n.NodeID
		if n.ExternalID != "" {
			aliasToNodeID[n.ExternalID] = n.NodeID
		}
	}

	byNodeID := make(map[string][]charts.ExportChartImage)
	for _, ch := range boundCharts {
		nid := aliasToNodeID[ch.SectionID]
		if nid == "" {
			nid = ch.SectionID
		}
		byNodeID[nid] = append(byNodeID[nid], ch)
	}

	// 若局部导出指定了仅含图件的节点，补齐到 Sections 中
	if !wholeDocument && len(requestedNodeIDs) > 0 {
		present := make(map[string]bool, len(exportReq.Sections))
		for _, sec := range exportReq.Sections {
			present[sec.NodeID] = true
		}
		wanted := make(map[string]bool, len(requestedNodeIDs))
		for _, id := range requestedNodeIDs {
			wanted[id] = true
		}
		for _, entry := range flat {
			if wanted[entry.NodeID] && !present[entry.NodeID] && len(byNodeID[entry.NodeID]) > 0 {
				exportReq.Sections = append(exportReq.Sections, export.Section{
					NodeID: entry.NodeID,
					Title:  entry.Title,
					Number: entry.Number,
					Level:  entry.Level,
				})
				present[entry.NodeID] = true
			}
		}
	}

	if exportReq.FigureData == nil {
		exportReq.FigureData = make(map[string][]byte, len(boundCharts))
	}

	for i := range exportReq.Sections {
		sec := &exportReq.Sections[i]
		matched := byNodeID[sec.NodeID]
		if len(matched) == 0 {
			continue
		}
		for idx, ch := range matched {
			fig := openxml.BuildEngineeringFigure(openxml.EngineeringFigureInput{
				ChartID:   ch.ChartID,
				ChartType: ch.ChartType,
				Title:     ch.Title,
				AssetRef:  ch.AssetRef,
				Width:     ch.Width,
				Height:    ch.Height,
				Grayscale: ch.Grayscale,
			}, idx+1, sec.Number)
			sec.Figures = append(sec.Figures, fig)
			exportReq.FigureData[ch.AssetRef] = ch.PNGBytes
		}
		if len(sec.Figures) > 0 && sec.Pending != "" {
			sec.Pending = ""
		}
	}
}

// resolveSingleSectionCharts 为单节 Word 预览加载该章节已绑定的施工图件。
func (h *Export) resolveSingleSectionCharts(
	ctx context.Context,
	tenantID, projectID, sectionID string,
) ([]openxml.Figure, map[string][]byte) {
	if h.chartsSvc == nil {
		return nil, nil
	}
	state, err := h.planSvc.LoadState(ctx, tenantID, projectID)
	if err != nil || state == nil {
		return nil, nil
	}
	blindMode := state.BidFormatMode == "blind"
	boundCharts, err := h.chartsSvc.ResolveBoundExportCharts(ctx, tenantID, projectID, blindMode)
	if err != nil || len(boundCharts) == 0 {
		return nil, nil
	}

	targetAliases := map[string]bool{sectionID: true}
	var secNum string
	for _, n := range state.Outline {
		if n.NodeID == sectionID || n.ExternalID == sectionID {
			targetAliases[n.NodeID] = true
			if n.ExternalID != "" {
				targetAliases[n.ExternalID] = true
			}
			break
		}
	}

	var figures []openxml.Figure
	figureData := make(map[string][]byte)
	for _, ch := range boundCharts {
		if !targetAliases[ch.SectionID] {
			continue
		}
		fig := openxml.BuildEngineeringFigure(openxml.EngineeringFigureInput{
			ChartID:   ch.ChartID,
			ChartType: ch.ChartType,
			Title:     ch.Title,
			AssetRef:  ch.AssetRef,
			Width:     ch.Width,
			Height:    ch.Height,
			Grayscale: ch.Grayscale,
		}, len(figures)+1, secNum)
		figures = append(figures, fig)
		figureData[ch.AssetRef] = ch.PNGBytes
	}
	return figures, figureData
}
