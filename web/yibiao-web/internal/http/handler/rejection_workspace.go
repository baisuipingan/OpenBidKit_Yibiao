package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/rejection"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/store"
)

type rejectionWorkspaceDetails struct {
	TenderSource, ExtractionSource, ActiveDocumentTab, ActiveCheckResultTab string
}

func (h *Rejection) workspaceDetails(ctx context.Context, checkID uuid.UUID) (rejectionWorkspaceDetails, error) {
	var extra rejectionWorkspaceDetails
	err := h.pool.QueryRow(ctx, `
SELECT tender_source, extraction_source, active_document_tab, active_check_result_tab
FROM rejection_checks WHERE id = $1`, checkID).Scan(
		&extra.TenderSource, &extra.ExtractionSource, &extra.ActiveDocumentTab, &extra.ActiveCheckResultTab)
	return extra, err
}

func (h *Rejection) bidDocuments(ctx context.Context, check store.RejectionCheck) []rejectionDocView {
	docs := make([]rejectionDocView, 0, len(check.BidFileNames))
	for _, name := range check.BidFileNames {
		docs = append(docs, rejectionDocView{
			ID: bidDocumentID(name), FileName: name,
			Content: h.readDocumentContent(ctx, check.TenantID, check.ProjectID, "bid", name),
		})
	}
	return docs
}

func filenameDigest(s string) string { return storage.HashBytes([]byte(s)) }

func bidDocumentID(name string) string { return "bid-" + filenameDigest(name) }

func runRevision(kind string, bidDocs []rejectionDocView, items, custom string) string {
	if kind != rejection.KindRejection {
		items, custom = "", ""
	}
	raw, _ := json.Marshal([]any{bidDocs, strings.TrimSpace(items), strings.TrimSpace(custom)})
	return storage.HashBytes(raw)
}

func (h *Rejection) runRevisions(ctx context.Context, checkID uuid.UUID) (map[string]string, error) {
	rows, err := h.pool.Query(ctx, "SELECT kind, input_revision FROM rejection_runs WHERE check_id = $1", checkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	revisions := make(map[string]string)
	for rows.Next() {
		var kind, rev string
		if err := rows.Scan(&kind, &rev); err != nil {
			return nil, err
		}
		revisions[kind] = rev
	}
	return revisions, rows.Err()
}

func (h *Rejection) startRuns(ctx context.Context, check store.RejectionCheck, kinds []string, docs []rejectionDocView) error {
	return pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
		q := h.q.WithTx(tx)
		if _, err := tx.Exec(ctx, "UPDATE rejection_checks SET custom_check_items=$2 WHERE id=$1", check.ID, check.CustomCheckItems); err != nil {
			return err
		}
		for _, kind := range kinds {
			_, err := tx.Exec(ctx, `
INSERT INTO rejection_runs (check_id, kind, status, progress, message, input_revision, started_at)
VALUES ($1, $2, 'running', 5, '正在检查投标文件', $3, now())
ON CONFLICT(check_id, kind) DO UPDATE SET status = EXCLUDED.status, progress = EXCLUDED.progress,
  message = EXCLUDED.message, input_revision = EXCLUDED.input_revision, started_at = EXCLUDED.started_at,
  error = NULL, finished_at = NULL, finding_count = 0, updated_at = now()`,
				check.ID, kind, runRevision(kind, docs, check.InvalidItems, check.CustomCheckItems))
			if err != nil {
				return err
			}
			if err := q.DeleteFindingsByKind(ctx, store.DeleteFindingsByKindParams{CheckID: check.ID, Kind: kind}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (h *Rejection) saveExtraction(ctx context.Context, checkID uuid.UUID, status, source, items, signature, message string) error {
	var failure any
	if status == rejection.StatusError {
		failure = message
	}
	progress := 100
	if status == rejection.StatusRunning {
		progress = 10
	}
	_, err := h.pool.Exec(ctx, `
UPDATE rejection_checks SET extraction_status=$2, extraction_source=$3, invalid_items=$4, extraction_signature=$5,
 extraction_message=$6, extraction_error=$7, extraction_progress=$8, updated_at=now()
WHERE id=$1`, checkID, status, source, items, signature, message, failure, progress)
	return err
}

func writeRejectionMarkdown(path, text string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".rejection-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.WriteString(text)
	closeErr := temp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temp.Name(), path)
}

func (h *Rejection) saveImportedTender(ctx context.Context, checkID uuid.UUID, doc rejectionDocView, items string) error {
	status, source, signature, progress := rejection.StatusPending, "ai", "", 0
	if items != "" {
		status, source, signature, progress = rejection.StatusSuccess, "technical-plan", createTenderSignature(doc), 100
	}
	_, err := h.pool.Exec(ctx, `
UPDATE rejection_checks SET tender_source=$2, extraction_source=$3, invalid_items=$4, extraction_signature=$5,
 extraction_status=$6, extraction_progress=$7, extraction_error=NULL, extraction_message='', updated_at=now()
WHERE id=$1`, checkID, doc.Source, source, items, signature, status, progress)
	return err
}

func (h *Rejection) uniqueBidName(ctx context.Context, tenant, project uuid.UUID, filename, markdown string) string {
	base, ext := strings.TrimSuffix(filename, filepath.Ext(filename)), filepath.Ext(filename)
	name := filename
	for index := 2; ; index++ {
		previous := h.readDocumentContent(ctx, tenant, project, "bid", name)
		if previous == "" || previous == markdown {
			return name
		}
		name = fmt.Sprintf("%s (%d)%s", base, index, ext)
	}
}

func (h *Rejection) updateReviewedFindings(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	type review struct {
		InputSignature string `json:"inputSignature"`
		Findings       *[]struct {
			ID uuid.UUID `json:"id"`
		} `json:"findings"`
	}
	var patch struct {
		Rejection review `json:"rejectionCheckResult"`
		Typo      review `json:"typoCheckResult"`
		Logic     review `json:"logicCheckResult"`
	}
	if err := c.Bind(&patch); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if patch.Rejection.Findings == nil && patch.Typo.Findings == nil && patch.Logic.Findings == nil {
		return httpx.OK(c, map[string]bool{"success": true})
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
	revisions, err := h.runRevisions(ctx, check.ID)
	if err != nil {
		return httpx.Internal(err)
	}
	for _, result := range []struct {
		kind, signature string
		review
	}{
		{rejection.KindRejection, h.inputSignature(docs, check.InvalidItems, check.CustomCheckItems), patch.Rejection},
		{rejection.KindTypo, h.bidSignature(docs), patch.Typo},
		{rejection.KindLogic, h.bidSignature(docs), patch.Logic},
	} {
		if result.Findings != nil && (result.signature == "" || result.InputSignature != result.signature ||
			revisions[result.kind] != runRevision(result.kind, docs, check.InvalidItems, check.CustomCheckItems)) {
			return httpx.Conflict("INPUT_CHANGED", "检查输入已变更，请重新加载")
		}
	}
	err = pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
		for _, result := range []struct {
			kind string
			review
		}{
			{rejection.KindRejection, patch.Rejection},
			{rejection.KindTypo, patch.Typo},
			{rejection.KindLogic, patch.Logic},
		} {
			if result.Findings == nil {
				continue
			}
			keep := make([]uuid.UUID, 0, len(*result.Findings))
			for _, finding := range *result.Findings {
				keep = append(keep, finding.ID)
			}
			if _, err := tx.Exec(ctx, `
DELETE FROM rejection_findings
WHERE check_id = $1 AND kind = $2 AND NOT (id = ANY($3::uuid[]))`, check.ID, result.kind, keep); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `
UPDATE rejection_runs SET finding_count = (SELECT count(*) FROM rejection_findings WHERE check_id = $1 AND kind = $2),
message = '复核结果已更新', updated_at = now() WHERE check_id = $1 AND kind = $2`, check.ID, result.kind)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(c, map[string]bool{"success": true})
}
