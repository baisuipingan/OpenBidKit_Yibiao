package export

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

// PreviewSection renders a disposable DOCX without creating an export asset.
func (s *Service) PreviewSection(ctx context.Context, scope storage.Scope, nodeID, body string, format json.RawMessage) ([]byte, error) {
	if strings.TrimSpace(body) == "" {
		return nil, nil
	}
	html, stats, err := s.buildHTML([]Section{{NodeID: nodeID, Content: body}})
	if err != nil {
		return nil, err
	}
	local, err := os.MkdirTemp("", "word-preview-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(local)

	files := s.stageProjectFigures(ctx, Request{TenantID: scope.TenantID, ProjectID: scope.ProjectID}, stats.AssetRefs, local)
	data, _, err := s.renderDocx(ctx, html, format, false, openxml.ExecuteOptions{JobFiles: files}, documentRenderInput{})
	if err == nil && len(data) == 0 {
		return nil, fmt.Errorf("生成的预览文档为空")
	}
	return data, err
}
