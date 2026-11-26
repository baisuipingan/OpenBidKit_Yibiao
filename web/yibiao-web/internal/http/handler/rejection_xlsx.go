package handler

import (
	"bytes"
	"net/http"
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

	sheets := []xlsx.Sheet{{Name: "检查概览",
		Headers: []string{"检查类型", "状态", "发现数量", "更新时间", "招标文件", "说明"},
		Widths:  []int{16, 12, 12, 26, 32, 52}}}
	runsByKind := make(map[string]store.RejectionRun)
	for _, run := range runs {
		runsByKind[run.Kind] = run
	}
	docNames := make(map[string]string)
	for _, doc := range docs {
		docNames[doc.ID] = doc.FileName
	}
	for _, kind := range []string{rejection.KindRejection, rejection.KindTypo, rejection.KindLogic} {
		run, ok := runsByKind[kind]
		if !ok || run.Status != rejection.StatusSuccess ||
			revisions[kind] != runRevision(kind, docs, check.InvalidItems, check.CustomCheckItems) {
			continue
		}
		findings := h.loadFindingsWithDocs(ctx, check.ID, kind, docs)
		sheets[0].Rows = append(sheets[0].Rows, []any{kindLabel(kind), "已完成", len(findings),
			run.UpdatedAt.Format(time.RFC3339), check.TenderFileName, run.Message})
		sheet := xlsx.Sheet{Name: kindLabel(kind)}
		switch kind {
		case rejection.KindRejection:
			sheet.Headers = []string{"序号", "投标文件", "严重程度", "问题", "招标要求", "投标原文", "风险说明", "修复建议"}
			sheet.Widths = []int{8, 28, 12, 28, 48, 48, 42, 42}
			for i, f := range findings {
				sheet.Rows = append(sheet.Rows, []any{i + 1, docNames[f.BidDocumentID], severityLabel(f.Severity),
					f.Title, f.Requirement, f.BidEvidence, f.RiskReason, f.Suggestion})
			}
		case rejection.KindTypo:
			sheet.Headers = []string{"序号", "投标文件", "原文字词", "建议改为", "原文", "位置", "原因"}
			sheet.Widths = []int{8, 28, 22, 22, 48, 24, 42}
			for i, f := range findings {
				sheet.Rows = append(sheet.Rows, []any{i + 1, docNames[f.BidDocumentID], f.WrongText, f.CorrectText,
					f.OriginalExcerpt, f.LocationHint, f.Reason})
			}
		case rejection.KindLogic:
			sheet.Headers = []string{"序号", "投标文件", "标题", "位置", "原文", "问题原因", "修改建议"}
			sheet.Widths = []int{8, 28, 28, 24, 48, 42, 42}
			for i, f := range findings {
				sheet.Rows = append(sheet.Rows, []any{i + 1, docNames[f.BidDocumentID], f.Title, f.LocationHint,
					f.OriginalText, f.FallacyReason, f.Suggestion})
			}
		}
		sheets = append(sheets, sheet)
	}
	if len(sheets) == 1 {
		return httpx.Fail(c, "NO_RESULTS", "没有可导出的当前检查结果")
	}
	var workbook bytes.Buffer
	if err := xlsx.Write(&workbook, sheets); err != nil {
		return httpx.Internal(err)
	}
	c.Response().Header().Set("Content-Disposition", `attachment; filename="rejection-check-report.xlsx"`)
	return c.Blob(http.StatusOK, xlsx.MIME, workbook.Bytes())
}
