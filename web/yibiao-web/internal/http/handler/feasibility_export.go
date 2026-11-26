package handler

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/export"
	"github.com/patrick/yibiao-web/internal/store"
)

type feasibilityExportOptions struct {
	IncludeCover            *bool  `json:"includeCover"`
	IncludePreparationNotes *bool  `json:"includePreparationNotes"`
	IncludeAppendixTables   *bool  `json:"includeAppendixTables"`
	PreparationUnit         string `json:"preparationUnit"`
	SecurityLevel           string `json:"securityLevel"`
	DocumentCode            string `json:"documentCode"`
}

func (h *Export) prepareFeasibilityExport(c echo.Context, req *export.Request, options feasibilityExportOptions) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	report, err := h.templates.GetFeasibilityReport(c.Request().Context(), store.GetFeasibilityReportParams{TenantID: tenantID, ProjectID: projectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.BadRequest("请先生成报告目录")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	var tasks struct {
		Content *feasibilityTask `json:"contentTask"`
	}
	if err = json.Unmarshal(report.Tasks, &tasks); err != nil {
		return httpx.Internal(err)
	}
	if tasks.Content != nil {
		tasks.Content.expire()
		if tasks.Content.Status == "running" || tasks.Content.Status == "pausing" {
			return httpx.Conflict("TASK_RUNNING", "请暂停正文生成或等待生成结束后再导出")
		}
	}
	var outline struct {
		Nodes []feasibilityExportNode `json:"outline"`
	}
	if len(report.OutlineData) > 0 {
		if err = json.Unmarshal(report.OutlineData, &outline); err != nil {
			return httpx.Internal(err)
		}
	}
	if len(outline.Nodes) == 0 {
		return httpx.BadRequest("请先生成报告目录")
	}
	var info feasibilityProjectInfo
	if err = json.Unmarshal(report.ProjectInfo, &info); err != nil {
		return httpx.Internal(err)
	}
	if len(req.Format) > 0 && !isFormatObject(req.Format) {
		return httpx.BadRequest("排版配置格式错误")
	}
	req.ProjectName = firstNonEmpty(strings.TrimSpace(info.ProjectName), "项目可研")
	req.DocumentType = "可行性研究报告"
	req.Sections = feasibilityExportSections(outline.Nodes)
	req.Feasibility = &export.FeasibilityReport{
		IncludeCover:            enabledFeasibilityExportOption(options.IncludeCover),
		IncludePreparationNotes: enabledFeasibilityExportOption(options.IncludePreparationNotes),
		IncludeAppendixTables:   enabledFeasibilityExportOption(options.IncludeAppendixTables),
		ProjectName:             strings.TrimSpace(info.ProjectName),
		Industry:                firstNonEmpty(strings.TrimSpace(info.Industry), "国家标准大纲"),
		ConstructionUnit:        info.ConstructionUnit,
		PreparationUnit:         firstNonEmpty(strings.TrimSpace(options.PreparationUnit), strings.TrimSpace(info.ConstructionUnit), "可行性研究报告编制中心"),
		SecurityLevel:           firstNonEmpty(strings.TrimSpace(options.SecurityLevel), "内部资料 / 普通"),
		DocumentCode:            options.DocumentCode,
		PublicationMonth:        time.Now().Format("2006年01月"),
		Location:                info.Location,
		ConstructionContent:     info.ConstructionContent,
		ConstructionPeriodYears: info.ConstructionPeriodYears,
		OperationPeriodYears:    info.OperationPeriodYears,
		TotalInvestment:         info.TotalInvestment,
		FundingSource:           info.FundingSource,
	}
	return nil
}

type feasibilityExportNode struct {
	ID       string                  `json:"id"`
	Title    string                  `json:"title"`
	Content  string                  `json:"content"`
	Children []feasibilityExportNode `json:"children"`
}

func enabledFeasibilityExportOption(flag *bool) bool {
	return flag == nil || *flag
}

func feasibilityExportSections(nodes []feasibilityExportNode) []export.Section {
	var sections []export.Section
	var walk func([]feasibilityExportNode, int, string)
	walk = func(items []feasibilityExportNode, level int, prefix string) {
		for i, item := range items {
			number := prefix + strconv.Itoa(i+1)
			sections = append(sections, export.Section{
				NodeID: firstNonEmpty(item.ID, number), Title: item.Title, Content: item.Content, Level: level, Number: number,
			})
			walk(item.Children, level+1, number+".")
		}
	}
	walk(nodes, 1, "")
	return sections
}
