package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/storage"
)

func (h *Export) PreviewWordPDF(c echo.Context) error {
	if h.svc == nil {
		return httpx.Fail(c, "EXPORT_PREVIEW_FAILED", "Word 分页预览尚未就绪")
	}
	tenant, _ := identity(c)
	project, err := projectUUID(c)
	if err != nil {
		return err
	}
	var request struct {
		AssetID string `json:"assetId"`
	}
	if err := c.Bind(&request); err != nil || uuid.Validate(request.AssetID) != nil {
		return httpx.BadRequest("缺少有效的 Word 导出文件标识")
	}
	preview, err := h.svc.PreviewWordPDF(c.Request().Context(), storage.Scope{
		TenantID: tenant, ProjectID: project.String(),
	}, request.AssetID)
	if errors.Is(err, artifact.ErrAssetNotFound) {
		return httpx.NotFound("当前项目中没有这个 Word 导出文件")
	}
	if err != nil {
		return httpx.Fail(c, "EXPORT_PREVIEW_FAILED", "无法生成 Word 分页预览，请稍后重试")
	}
	defer preview.Close()
	header := c.Response().Header()
	header.Set(echo.HeaderCacheControl, "private, no-store")
	header.Set(echo.HeaderContentDisposition, mime.FormatMediaType("inline", map[string]string{"filename": preview.FileName}))

	if h.commercialSvc != nil {
		if unlocked, requirePay, uerr := h.commercialSvc.IsProjectExportUnlocked(c.Request().Context(), tenant, project.String()); uerr == nil && requirePay && !unlocked {
			limit := h.commercialSvc.PreviewPageLimit()
			rawPDF, rerr := io.ReadAll(io.LimitReader(preview.File, 128<<20))
			if rerr == nil {
				slicedPDF, totalPages, truncated, terr := truncatePDFBytes(c.Request().Context(), rawPDF, limit)
				if terr == nil {
					rawPDF = slicedPDF
				}
				header.Set("X-Preview-Limit", strconv.Itoa(limit))
				if totalPages > 0 {
					header.Set("X-Preview-Total-Pages", strconv.Itoa(totalPages))
				}
				if truncated || terr == nil {
					header.Set("X-Preview-Truncated", strconv.FormatBool(truncated))
				} else {
					header.Set("X-Preview-Truncated", "true")
				}
				header.Set(echo.HeaderContentLength, strconv.FormatInt(int64(len(rawPDF)), 10))
				return c.Stream(http.StatusOK, "application/pdf", bytes.NewReader(rawPDF))
			}
		}
	}

	header.Set(echo.HeaderContentLength, strconv.FormatInt(preview.Size, 10))
	return c.Stream(http.StatusOK, "application/pdf", preview.File)
}

var truncatePDFBytes = truncatePreviewPDFWithPython

func truncatePreviewPDFWithPython(ctx context.Context, rawPDF []byte, limit int) ([]byte, int, bool, error) {
	if limit <= 0 || len(rawPDF) == 0 {
		return rawPDF, 0, false, nil
	}
	dir, err := os.MkdirTemp("", "milobid-preview-pdf-*")
	if err != nil {
		return rawPDF, 0, false, err
	}
	defer os.RemoveAll(dir)

	inPath := dir + "/in.pdf"
	outPath := dir + "/out.pdf"
	if err := os.WriteFile(inPath, rawPDF, 0o600); err != nil {
		return rawPDF, 0, false, err
	}

	script := `
import sys, json, pikepdf
in_path, out_path, limit = sys.argv[1], sys.argv[2], int(sys.argv[3])
with pikepdf.open(in_path) as pdf:
    total = len(pdf.pages)
    if total <= limit:
        print(json.dumps({"total": total, "sliced": False}))
    else:
        out = pikepdf.Pdf.new()
        out.pages.extend(pdf.pages[:limit])
        out.save(out_path)
        print(json.dumps({"total": total, "sliced": True}))
`
	cmd := exec.CommandContext(ctx, "python3", "-c", script, inPath, outPath, strconv.Itoa(limit))
	stdout, err := cmd.Output()
	if err != nil {
		return rawPDF, 0, false, err
	}
	var meta struct {
		Total  int  `json:"total"`
		Sliced bool `json:"sliced"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout), &meta); err != nil {
		return rawPDF, 0, false, err
	}
	if !meta.Sliced {
		return rawPDF, meta.Total, false, nil
	}
	slicedBytes, err := os.ReadFile(outPath)
	if err != nil {
		return rawPDF, meta.Total, false, err
	}
	return slicedBytes, meta.Total, true, nil
}
