package handler

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/patrick/yibiao-web/internal/http/httpx"

	"github.com/patrick/yibiao-web/internal/service"
)

// ErrMissingTender 表示项目没有可物化的招标 Markdown。
var ErrMissingTender = errors.New("missing tender markdown")

// TenderSource 读取当前项目选定的招标正文。
type TenderSource interface {
	ReadTenderMarkdown(ctx context.Context, tenantID, projectID string) (string, error)
}

// MaterializeTenderMarkdown 把招标 Markdown 落到临时文件，供 Agent 直接读盘。
//
// 从当前项目的资产库读取 tender.md。
// 调用方负责执行返回的 cleanup。
//
// 时序约定：Agent StartTask.prepareInputs 会在返回前同步把 tender.md
// 拷进工作区；因此 Generate 里 `defer cleanup()` 只在 Start 成功返回后
// 才会删临时文件，不会让后续 Agent 回合依赖已删除的源路径。
func MaterializeTenderMarkdown(
	ctx context.Context,
	source TenderSource,
	tenantID, projectID string,
) (string, func(), error) {
	noop := func() {}

	if source == nil {
		return "", noop, ErrMissingTender
	}

	markdown, err := source.ReadTenderMarkdown(ctx, tenantID, projectID)
	if errors.Is(err, service.ErrTenderNotFound) {
		return "", noop, ErrMissingTender
	}
	if err != nil {
		return "", noop, err
	}

	dir, err := os.MkdirTemp("", "yb-tender-*")
	if err != nil {
		return "", noop, err
	}
	dst := filepath.Join(dir, "tender.md")
	if err := os.WriteFile(dst, []byte(markdown), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", noop, err
	}

	cleanup := func() { _ = os.RemoveAll(dir) }
	return dst, cleanup, nil
}

func requestTenderMarkdown(c echo.Context, source TenderSource, tenantID, projectID string) (string, func(), error) {
	path, cleanup, err := MaterializeTenderMarkdown(c.Request().Context(), source, tenantID, projectID)
	if errors.Is(err, ErrMissingTender) {
		return "", cleanup, httpx.Fail(c, "MISSING_TENDER", "未找到招标文件，请先导入")
	}
	if err != nil {
		return "", cleanup, httpx.Internal(err)
	}
	return path, cleanup, nil
}
