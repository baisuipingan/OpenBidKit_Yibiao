package export

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/storage"
)

// PreviewSection renders a disposable DOCX without creating an export asset.
func (s *Service) PreviewSection(ctx context.Context, scope storage.Scope, nodeID, body string, format json.RawMessage) ([]byte, error) {
	return s.PreviewSectionWithFigures(ctx, scope, nodeID, body, format, nil, nil)
}

// PreviewSectionWithFigures renders a disposable DOCX for a single section along with bound engineering charts.
func (s *Service) PreviewSectionWithFigures(
	ctx context.Context,
	scope storage.Scope,
	nodeID, body string,
	format json.RawMessage,
	figures []openxml.Figure,
	figureData map[string][]byte,
) ([]byte, error) {
	if strings.TrimSpace(body) == "" && len(figures) == 0 {
		return nil, nil
	}
	html, stats, err := s.buildHTML([]Section{{NodeID: nodeID, Content: body, Figures: figures}})
	if err != nil {
		return nil, err
	}
	local, err := os.MkdirTemp("", "word-preview-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(local)

	files, html := s.stageProjectFigures(ctx, Request{
		TenantID:   scope.TenantID,
		ProjectID:  scope.ProjectID,
		FigureData: figureData,
	}, stats.AssetRefs, local, html)
	data, _, err := s.renderDocx(ctx, html, format, false, openxml.ExecuteOptions{JobFiles: files}, documentRenderInput{})
	if err == nil && len(data) == 0 {
		return nil, fmt.Errorf("生成的预览文档为空")
	}
	return data, err
}
