package handler

import (
	"bytes"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/rejection"
	"github.com/patrick/yibiao-web/internal/service/xlsx"
	"github.com/patrick/yibiao-web/internal/store"
)

func (h *Rejection) ExportExcel(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	var request struct {
		RejectionInputSignature string `json:"rejectionInputSignature"`
		BidSignature            string `json:"bidSignature"`
	}
	if err := c.Bind(&request); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if _, busy := h.active.LoadOrStore(projectID, struct{}{}); busy {
		return httpx.Conflict("TASK_RUNNING", "请等待当前废标检查结束")
	}
	defer h.active.Delete(projectID)

	ctx := c.Request().Context()
	check, err := h.q.GetRejectionCheck(ctx, store.GetRejectionCheckParams{TenantID: tenantID, ProjectID: projectID})
	if err != nil {
		return httpx.NotFound("检查工作区不存在")
	}
	docs := h.bidDocuments(ctx, check)
	bidSignature := h.bidSignature(docs)
	inputSignature := h.inputSignature(docs, check.InvalidItems, check.CustomCheckItems)
	if (request.BidSignature != "" && request.BidSignature != bidSignature) ||
		(request.RejectionInputSignature != "" && request.RejectionInputSignature != inputSignature) {
		return httpx.Conflict("INPUT_CHANGED", "检查输入已变更，请重新加载")
	}
	runs, err := h.q.ListRejectionRuns(ctx, check.ID)
	if err != nil {
		return httpx.Internal(err)
	}
	revisions, err := h.runRevisions(ctx, check.ID)
	if err != nil {
		return httpx.Internal(err)
	}

	runsByKind := make(map[string]rejectionWorkbookRun, len(runs))
	for _, run := range runs {
		current := revisions[run.Kind] == runRevision(run.Kind, docs, check.InvalidItems, check.CustomCheckItems)
		result := rejectionWorkbookRun{run: run, current: current}
		if current {
			result.findings = h.loadFindingsWithDocs(ctx, check.ID, run.Kind, docs)
		}
		runsByKind[run.Kind] = result
	}
	sheets, exportable := buildRejectionWorkbook(docs, runsByKind)
	if !exportable {
		return httpx.Fail(c, "NO_RESULTS", "没有可导出的当前检查结果")
	}
	var workbook bytes.Buffer
	if err := xlsx.Write(&workbook, sheets); err != nil {
		return httpx.Internal(err)
	}
	c.Response().Header().Set("Content-Disposition", `attachment; filename="rejection-check-report.xlsx"`)
	return c.Blob(http.StatusOK, xlsx.MIME, workbook.Bytes())
}

type rejectionWorkbookRun struct {
	run      store.RejectionRun
	current  bool
	findings []rejectionFindingView
}

func buildRejectionWorkbook(docs []rejectionDocView, runs map[string]rejectionWorkbookRun) ([]xlsx.Sheet, bool) {
	sheets := []xlsx.Sheet{{Name: "检查概览",
		Headers: []string{"检查类型", "状态", "问题数量", "更新时间", "检查对象", "说明"},
		Widths:  []int{16, 14, 12, 26, 32, 52}}}
	docNames := make([]string, 0, len(docs))
	docIndices := make(map[string]int, len(docs))
	for index, doc := range docs {
		docIndices[doc.ID] = index
		if doc.FileName != "" {
			docNames = append(docNames, doc.FileName)
		}
	}
	checkObject := strings.Join(docNames, "；")
	exportable := false
	for _, kind := range []string{rejection.KindRejection, rejection.KindTypo, rejection.KindLogic} {
		result, found := runs[kind]
		status, message, updatedAt := "未执行", "", ""
		var findings []rejectionFindingView
		if found {
			updatedAt = result.run.UpdatedAt.Format(time.RFC3339)
			if result.current {
				findings = result.findings
				status, message = rejectionWorkbookRunStatus(result.run, len(findings))
				exportable = exportable || result.run.Status == rejection.StatusSuccess || len(findings) > 0
			} else {
				status, message = "结果已失效", "结果签名与当前检查输入不一致"
			}
		}
		sheets[0].Rows = append(sheets[0].Rows, []any{kindLabel(kind) + "检查", status, len(findings), updatedAt, checkObject, message})
		sheets = append(sheets, rejectionWorkbookDetail(kind, findings, docs, docIndices))
	}
	return sheets, exportable
}

func rejectionWorkbookRunStatus(run store.RejectionRun, count int) (string, string) {
	switch run.Status {
	case rejection.StatusSuccess:
		if count == 0 {
			return "已完成", "检查已完成，未发现问题"
		}
		return "已完成", run.Message
	case rejection.StatusError:
		if run.Error.Valid && run.Error.String != "" {
			return "失败", run.Error.String
		}
		if run.Message != "" {
			return "失败", run.Message
		}
		return "失败", "检查失败"
	case rejection.StatusRunning:
		// Export holds the project lock, so a stored running task is interrupted.
		return "失败", "检查任务已中断，请重新开始"
	default:
		return "未执行", run.Message
	}
}

func rejectionWorkbookDetail(kind string, findings []rejectionFindingView, docs []rejectionDocView, docIndices map[string]int) xlsx.Sheet {
	sheet := xlsx.Sheet{Name: kindLabel(kind)}
	switch kind {
	case rejection.KindRejection:
		sheet.Headers = []string{"序号", "投标文件序号", "投标文件名", "类型", "风险等级", "标题", "摘要", "招标要求", "投标证据", "风险原因", "修改建议"}
		sheet.Widths = []int{8, 14, 28, 12, 12, 24, 36, 42, 42, 42, 42}
	case rejection.KindTypo:
		sheet.Headers = []string{"序号", "投标文件序号", "投标文件名", "错误文本", "建议改正", "位置", "原文摘录", "判断原因"}
		sheet.Widths = []int{8, 14, 28, 18, 18, 26, 48, 38}
	case rejection.KindLogic:
		sheet.Headers = []string{"序号", "投标文件序号", "投标文件名", "标题", "位置", "原文", "问题原因", "修改建议"}
		sheet.Widths = []int{8, 14, 28, 24, 28, 48, 42, 42}
	}
	for i, finding := range findings {
		row := []any{i + 1, "", ""}
		if index, ok := docIndices[finding.BidDocumentID]; ok {
			row[1], row[2] = index+1, docs[index].FileName
		}
		switch kind {
		case rejection.KindRejection:
			findingType := "废标项"
			if finding.Type == "invalidBid" {
				findingType = "无效标"
			}
			row = append(row, findingType, severityLabel(finding.Severity), finding.Title, finding.Summary,
				finding.Requirement, finding.BidEvidence, finding.RiskReason, finding.Suggestion)
		case rejection.KindTypo:
			row = append(row, finding.WrongText, finding.CorrectText, finding.LocationHint, finding.OriginalExcerpt, finding.Reason)
		case rejection.KindLogic:
			row = append(row, finding.Title, finding.LocationHint, finding.OriginalText, finding.FallacyReason, finding.Suggestion)
		}
		sheet.Rows = append(sheet.Rows, row)
	}
	return sheet
}
