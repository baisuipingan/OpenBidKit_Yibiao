package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patrick/yibiao-web/internal/service/duplicate"
	"github.com/patrick/yibiao-web/internal/service/xlsx"
	"github.com/patrick/yibiao-web/internal/store"
)

func (h *Duplicate) reportSheets(ctx context.Context, checkID uuid.UUID, files fileSelections, analyses []store.DuplicateAnalysis) ([]xlsx.Sheet, error) {
	names := make(map[string]string)
	joinNames := func(list []fileSelection) string {
		labels := make([]string, 0, len(list))
		for _, file := range list {
			names[file.ID] = file.Name
			labels = append(labels, file.Name)
		}
		return strings.Join(labels, "；")
	}
	tenderList, bidList := joinNames(files.TenderFiles), joinNames(files.BidFiles)
	label := func(id string) string { return firstNonEmptyStr(names[id], id) }
	labels := func(ids []string) string {
		fileNames := make([]string, 0, len(ids))
		for _, id := range ids {
			fileNames = append(fileNames, label(id))
		}
		return strings.Join(fileNames, "；")
	}
	overview := xlsx.Sheet{
		Name: "概览", Headers: []string{"分析维度", "状态", "招标条数", "匹配条数", "分析数量", "更新时间", "招标文件", "投标文件", "说明"},
		Widths: []int{14, 12, 13, 13, 13, 25, 35, 35, 52},
	}
	available := make(map[string]store.DuplicateAnalysis)
	for _, analysis := range analyses {
		available[analysis.Dimension] = analysis
	}
	for _, dim := range []struct{ key, title string }{
		{duplicate.DimMetadata, "元数据"}, {duplicate.DimOutline, "目录"},
		{duplicate.DimContent, "正文"}, {duplicate.DimImage, "图片"},
	} {
		analysis, ok := available[dim.key]
		if !ok {
			continue
		}
		status := map[string]string{"success": "已完成", "pending": "待分析", "running": "分析中", "error": "分析失败"}[analysis.Status]
		overview.Rows = append(overview.Rows, []any{dim.title, status, analysis.TenderCount, analysis.MatchedCount,
			analysis.TotalCount, analysis.UpdatedAt.Format(time.RFC3339), tenderList, bidList,
			firstNonEmptyStr(analysis.Error.String, analysis.Message)})
	}
	sources := xlsx.Sheet{Name: "文件清单", Headers: []string{"文件类型", "文件名", "文件大小（字节）"},
		Widths: []int{14, 50, 24}}
	for _, file := range files.TenderFiles {
		sources.Rows = append(sources.Rows, []any{"招标文件", file.Name, file.Size})
	}
	for _, file := range files.BidFiles {
		sources.Rows = append(sources.Rows, []any{"投标文件", file.Name, file.Size})
	}
	sheets := []xlsx.Sheet{overview, sources}

	metadata, err := duplicateMetadataSheet(available[duplicate.DimMetadata], files.BidFiles, labels)
	if err != nil {
		return nil, err
	}
	outline, pairwise, err := duplicateOutlineSheets(available[duplicate.DimOutline], label, labels)
	if err != nil {
		return nil, err
	}
	sheets = append(sheets, metadata, outline, pairwise)

	duplicates := xlsx.Sheet{Name: "正文重复", Headers: []string{"序号", "重复句子", "涉及文件", "各文件出现次数", "总出现次数"},
		Widths: []int{9, 72, 40, 50, 14}}
	var detail struct {
		DuplicateSentences []duplicate.DuplicateSentenceItem `json:"duplicateSentences"`
	}
	if err := decodeDuplicateReportDetail(available[duplicate.DimContent], &detail); err != nil {
		return nil, err
	}
	for index, row := range detail.DuplicateSentences {
		var files, appearances []string
		total := 0
		for _, id := range row.FileIDs {
			name, count := label(id), row.Occurrences[id]
			files = append(files, name)
			appearances = append(appearances, fmt.Sprintf("%s × %d", name, count))
			total += count
		}
		duplicates.Rows = append(duplicates.Rows, []any{index + 1, row.Sentence, strings.Join(files, "；"), strings.Join(appearances, "；"), total})
	}
	sheets = append(sheets, duplicates)

	images, err := duplicateImageSheet(available[duplicate.DimImage], label, labels)
	if err != nil {
		return nil, err
	}
	sheets = append(sheets, images)

	for _, section := range []struct{ key, title string }{
		{duplicate.DimOutline, "目录覆盖"}, {duplicate.DimContent, "招标响应"},
	} {
		if available[section.key].Status != duplicate.StatusSuccess {
			continue
		}
		sheet := xlsx.Sheet{Name: section.title, Headers: []string{"招标文件", "招标要求", "状态", "投标文件", "投标对应内容", "匹配方式", "相似度"},
			Widths: []int{30, 56, 13, 30, 56, 14, 13}}
		const pageSize = 1000
		for offset := int32(0); ; offset += pageSize {
			rows, err := h.q.ListMatchesWithSentences(ctx, store.ListMatchesWithSentencesParams{
				CheckID: checkID, Dimension: section.key, Limit: pageSize, Offset: offset,
			})
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				status := "漏项"
				if row.BidText.Valid {
					status = "已匹配"
				}
				sheet.Rows = append(sheet.Rows, []any{label(row.TenderFile), row.TenderText,
					status, label(row.BidFile.String), row.BidText.String, row.Reason, xlsx.Percentage(row.Similarity)})
			}
			if len(rows) < pageSize {
				break
			}
		}
		if len(sheet.Rows) > 0 {
			sheets = append(sheets, sheet)
		}
	}
	return sheets, nil
}

func decodeDuplicateReportDetail(analysis store.DuplicateAnalysis, detail any) error {
	if analysis.Status != duplicate.StatusSuccess || len(analysis.Detail) == 0 {
		return nil
	}
	return json.Unmarshal(analysis.Detail, detail)
}

func duplicateMetadataSheet(analysis store.DuplicateAnalysis, files []fileSelection, labels func([]string) string) (xlsx.Sheet, error) {
	sheet := xlsx.Sheet{
		Name:    "元数据",
		Headers: []string{"元数据项", "重复文件", "同日文件"},
		Widths:  []int{24, 32, 32},
	}
	var detail struct {
		Rows []struct {
			Label            string            `json:"label"`
			DuplicateFileIDs []string          `json:"duplicate_file_ids"`
			SameDayFileIDs   []string          `json:"same_day_file_ids"`
			Values           map[string]string `json:"values"`
		} `json:"rows"`
	}
	if err := decodeDuplicateReportDetail(analysis, &detail); err != nil {
		return xlsx.Sheet{}, err
	}
	for index, file := range files {
		sheet.Headers = append(sheet.Headers, fmt.Sprintf("投标文件%d：%s", index+1, file.Name))
		sheet.Widths = append(sheet.Widths, 32)
	}
	for _, item := range detail.Rows {
		row := []any{item.Label, labels(item.DuplicateFileIDs), labels(item.SameDayFileIDs)}
		for _, file := range files {
			row = append(row, item.Values[file.ID])
		}
		sheet.Rows = append(sheet.Rows, row)
	}
	return sheet, nil
}

func duplicateOutlineSheets(analysis store.DuplicateAnalysis, label func(string) string, labels func([]string) string) (xlsx.Sheet, xlsx.Sheet, error) {
	outline := xlsx.Sheet{
		Name:    "目录重复",
		Headers: []string{"序号", "类型", "标题", "相似度", "涉及文件", "路径明细"},
		Widths:  []int{8, 10, 32, 12, 34, 64},
	}
	pairwise := xlsx.Sheet{
		Name:    "文件相似度",
		Headers: []string{"文件 A", "文件 B", "综合相似度", "标题重合度", "路径重合度", "顺序相似度", "共享目录数量", "风险等级"},
		Widths:  []int{28, 28, 14, 14, 14, 14, 14, 12},
	}
	var detail struct {
		DuplicateGroups []struct {
			Type    string              `json:"type"`
			Title   string              `json:"title"`
			Score   float64             `json:"score"`
			FileIDs []string            `json:"file_ids"`
			Paths   map[string][]string `json:"paths"`
		} `json:"duplicateGroups"`
		PairwiseSimilarities []struct {
			FileAID         string  `json:"file_a_id"`
			FileBID         string  `json:"file_b_id"`
			Score           float64 `json:"score"`
			TitleOverlap    float64 `json:"title_overlap"`
			PathOverlap     float64 `json:"path_overlap"`
			OrderSimilarity float64 `json:"order_similarity"`
			SharedCount     int     `json:"shared_count"`
			Risk            string  `json:"risk"`
		} `json:"pairwiseSimilarities"`
	}
	if err := decodeDuplicateReportDetail(analysis, &detail); err != nil {
		return xlsx.Sheet{}, xlsx.Sheet{}, err
	}
	for index, group := range detail.DuplicateGroups {
		kind := "相似"
		if group.Type == "duplicate" {
			kind = "重复"
		}
		var paths []string
		for _, id := range group.FileIDs {
			for _, path := range group.Paths[id] {
				paths = append(paths, label(id)+"："+path)
			}
		}
		outline.Rows = append(outline.Rows, []any{
			index + 1, kind, group.Title, xlsx.Percentage(group.Score), labels(group.FileIDs), strings.Join(paths, "；"),
		})
	}
	risks := map[string]string{"high": "高", "medium": "中", "low": "低"}
	for _, item := range detail.PairwiseSimilarities {
		pairwise.Rows = append(pairwise.Rows, []any{
			label(item.FileAID), label(item.FileBID), xlsx.Percentage(item.Score),
			xlsx.Percentage(item.TitleOverlap), xlsx.Percentage(item.PathOverlap), xlsx.Percentage(item.OrderSimilarity),
			item.SharedCount, firstNonEmptyStr(risks[item.Risk], "无"),
		})
	}
	return outline, pairwise, nil
}

func duplicateImageSheet(analysis store.DuplicateAnalysis, label func(string) string, labels func([]string) string) (xlsx.Sheet, error) {
	sheet := xlsx.Sheet{
		Name:    "重复图片",
		Headers: []string{"序号", "图片 Hash", "涉及文件", "各文件出现次数", "出现位置", "图片前文"},
		Widths:  []int{8, 40, 34, 48, 64, 72},
	}
	var detail struct {
		DuplicateImages []struct {
			Hash        string         `json:"hash"`
			FileIDs     []string       `json:"file_ids"`
			Occurrences map[string]int `json:"occurrences"`
			Locations   map[string][]struct {
				ImageIndex       int    `json:"image_index"`
				Directory        string `json:"directory"`
				PreviousSentence string `json:"previous_sentence"`
			} `json:"locations"`
		} `json:"duplicateImages"`
	}
	if err := decodeDuplicateReportDetail(analysis, &detail); err != nil {
		return xlsx.Sheet{}, err
	}
	for index, image := range detail.DuplicateImages {
		var appearances, locations, previous []string
		for _, id := range image.FileIDs {
			fileName := label(id)
			appearances = append(appearances, fmt.Sprintf("%s × %d", fileName, image.Occurrences[id]))
			for _, location := range image.Locations[id] {
				position := firstNonEmptyStr(location.Directory, "未识别目录")
				if location.ImageIndex > 0 {
					position += fmt.Sprintf("（图片 %d）", location.ImageIndex)
				}
				locations = append(locations, fileName+"："+position)
				previous = append(previous, fileName+"："+location.PreviousSentence)
			}
		}
		sheet.Rows = append(sheet.Rows, []any{
			index + 1, image.Hash, labels(image.FileIDs), strings.Join(appearances, "；"),
			strings.Join(locations, "；"), strings.Join(previous, "；"),
		})
	}
	return sheet, nil
}
