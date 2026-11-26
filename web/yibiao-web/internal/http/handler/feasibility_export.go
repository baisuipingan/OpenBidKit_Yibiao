package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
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
	req.ProjectName = firstNonEmpty(info.ProjectName, "项目可研")
	req.DocumentType = "可行性研究报告"
	req.Sections = feasibilityExportSections(outline.Nodes, info, options)
	return nil
}

type feasibilityExportNode struct {
	ID       string                  `json:"id"`
	Title    string                  `json:"title"`
	Content  string                  `json:"content"`
	Children []feasibilityExportNode `json:"children"`
}

func feasibilityExportSections(nodes []feasibilityExportNode, info feasibilityProjectInfo, options feasibilityExportOptions) []export.Section {
	enabled := func(flag *bool) bool { return flag == nil || *flag }
	var sections []export.Section
	if enabled(options.IncludeCover) {
		sections = append(sections, export.Section{
			NodeID: "report-cover",
			Content: fmt.Sprintf("**%s**\n\n**可行性研究报告**\n\n%s\n\n所属行业：%s\n\n项目建设单位：%s\n\n报告编制单位：%s\n\n文档识别编号：%s\n\n编制出版日期：%s",
				plainReportField(info.ProjectName), plainReportField(firstNonEmpty(options.SecurityLevel, "内部资料 / 普通")), plainReportField(info.Industry),
				plainReportField(info.ConstructionUnit), plainReportField(firstNonEmpty(options.PreparationUnit, info.ConstructionUnit, "可行性研究报告编制中心")),
				plainReportField(options.DocumentCode), time.Now().Format("2006年01月")),
		})
	}
	if enabled(options.IncludePreparationNotes) {
		sections = append(sections, export.Section{
			NodeID:  "report-notes",
			Content: fmt.Sprintf("**可行性研究报告编制说明**\n\n本报告围绕“%s”项目所提供的资料，论证项目技术、经济、社会与生态可行性。\n\n**项目编制人员责任签发表**\n\n| 编制角色 | 人员姓名 | 专业职称 / 职务 | 签章 / 审核状态 |\n| --- | --- | --- | --- |\n| 项目总负责人 |  |  |  |\n| 技术审定人 |  |  |  |\n| 主要校核人 |  |  |  |\n| 报告主编人 |  |  |  |", plainReportField(info.ProjectName)),
		})
	}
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
	if enabled(options.IncludeAppendixTables) {
		fields := [][4]string{
			{"项目名称", info.ProjectName, "—", "立项全称"},
			{"建设单位", info.ConstructionUnit, "—", "申报主体"},
			{"建设地点", info.Location, "—", "建设区域"},
			{"建设规模", info.ConstructionContent, "—", "产能或建设面积"},
			{"建设工期", info.ConstructionPeriodYears, "年", "施工与调试"},
			{"运营期限", info.OperationPeriodYears, "年", "运营评价期"},
			{"估算总投资", info.TotalInvestment, "万元", "含建设投资及流动资金"},
			{"资金来源", info.FundingSource, "—", "资本金及融资结构"},
		}
		var appendix strings.Builder
		appendix.WriteString("**可研报告附表汇总**\n\n**附表 1：项目基本情况汇总表**\n\n| 指标名称 | 数值 / 内容 | 单位 | 备注说明 |\n| --- | --- | --- | --- |\n")
		for _, field := range fields {
			fmt.Fprintf(&appendix, "| %s | %s | %s | %s |\n", field[0], plainReportField(strings.ReplaceAll(field[1], "|", "｜")), field[2], field[3])
		}
		sections = append(sections, export.Section{NodeID: "report-appendix", Content: appendix.String()})
	}
	return sections
}

var reportFieldMarkdown = regexp.MustCompile("[\\\\`*_{}\\[\\]()<>#|!~]")

func plainReportField(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	return reportFieldMarkdown.ReplaceAllStringFunc(firstNonEmpty(value, "—"), func(character string) string { return "\\" + character })
}
