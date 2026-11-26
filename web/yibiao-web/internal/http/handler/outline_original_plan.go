package handler

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func materializeOriginalPlan(ctx context.Context, assets *artifact.Service, tenantID, projectID string) (string, func(), error) {
	content, _, err := assets.Get(ctx, storage.Scope{TenantID: tenantID, ProjectID: projectID}, "original-plan.md", 0)
	if err != nil {
		return "", nil, err
	}
	defer content.Close()
	dir, err := os.MkdirTemp("", "yb-original-plan-*")
	if err != nil {
		return "", nil, err
	}
	remove := func() { _ = os.RemoveAll(dir) }
	path := filepath.Join(dir, "original-plan.md")
	output, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		remove()
		return "", nil, err
	}
	_, copyErr := io.Copy(output, content)
	closeErr := output.Close()
	if copyErr != nil {
		remove()
		return "", nil, copyErr
	}
	if closeErr != nil {
		remove()
		return "", nil, closeErr
	}
	return path, remove, nil
}

// readOriginalPlan checks the active source against the metadata loaded for this run.
func readOriginalPlan(ctx context.Context, assets *artifact.Service, tenantID, projectID string, file *service.TenderFile) ([]byte, error) {
	if file == nil {
		return nil, nil
	}
	reader, asset, err := assets.Get(ctx, storage.Scope{TenantID: tenantID, ProjectID: projectID}, "original-plan.md", 0)
	if err != nil {
		return nil, fmt.Errorf("读取原方案失败：%w", err)
	}
	defer reader.Close()

	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("读取原方案失败：%w", err)
	}
	hash := storage.HashBytes(data)
	if asset.ContentHash != hash || (file.ContentHash != "" && file.ContentHash != hash) {
		return nil, fmt.Errorf("原方案版本已变更，请刷新后重试")
	}
	if err := content.VerifyOriginalImageAssets(ctx, assets, storage.Scope{TenantID: tenantID, ProjectID: projectID}, data); err != nil {
		return nil, err
	}
	return data, nil
}
