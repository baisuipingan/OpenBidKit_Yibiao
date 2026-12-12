package export

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/storage"
)

type TemplatePreview struct {
	Key   string   `json:"key"`
	Bytes []byte   `json:"bytes"`
	Roles []string `json:"roles"`
}

func (s *Service) PreviewTemplate(ctx context.Context, html string, format json.RawMessage) (*TemplatePreview, error) {
	return s.PreviewWithFigures(ctx, html, format, nil)
}

func (s *Service) PreviewWithFigures(ctx context.Context, html string, format json.RawMessage, figures map[string]string) (*TemplatePreview, error) {
	files := s.sampleAssets()
	for ref, source := range figures {
		files[ref] = source
	}
	data, result, err := s.renderDocx(ctx, html, format, false, openxml.ExecuteOptions{JobFiles: files}, documentRenderInput{})
	if err != nil {
		return nil, err
	}
	var details struct {
		Roles []string `json:"paragraphRoles"`
	}
	if err := json.Unmarshal(result.Raw, &details); err != nil {
		return nil, err
	}
	return &TemplatePreview{
		Key:   fmt.Sprintf("%x", sha256.Sum256(data)),
		Bytes: data,
		Roles: details.Roles,
	}, nil
}

func (s *Service) sampleAssets() map[string]string {
	files := make(map[string]string)
	for _, name := range []string{
		"standard-quality-control.webp",
		"visual-master-plan-scene.webp",
		"visual-quality-closed-loop.webp",
		"visual-technical-architecture.webp",
		"visual-wbs-mindmap.webp",
	} {
		path := filepath.Join(s.templatesDir, "sample-assets", name)
		if _, err := os.Stat(path); err == nil {
			files["assets/"+name] = path
		}
	}
	return files
}

type documentRenderInput struct {
	business    *businessRenderInput
	feasibility *FeasibilityReport
	tocPath     string
}

func (s *Service) renderDocx(ctx context.Context, html string, format json.RawMessage, wholeDocument bool, opts openxml.ExecuteOptions, input documentRenderInput) ([]byte, *openxml.Result, error) {
	if len(format) == 0 {
		format = json.RawMessage("{}")
	}
	tmp, err := os.MkdirTemp("", "word-render-*")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)

	const output = "document.docx"
	path := filepath.Join(tmp, output)
	request := map[string]any{
		"action":         "render-restricted-html-docx",
		"html":           html,
		"export_format":  format,
		"whole_document": wholeDocument,
		"output":         output,
	}
	chrome, err := s.stageWordChrome(ctx, format, tmp, &opts)
	if err != nil {
		return nil, nil, err
	}
	if chrome != nil {
		request["chrome_assets"] = chrome
	}
	if input.business != nil {
		request["business_template"] = input.business
	}
	if input.feasibility != nil {
		request["feasibility_report"] = input.feasibility
	}
	opts.CollectJobFiles = map[string]string{output: path}
	if input.tocPath != "" {
		request["toc_measure"] = true
		opts.CollectJobFiles[tocOnlyFilename] = input.tocPath
	}
	result, err := s.openxml.ExecuteWithFiles(ctx, request, opts)
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(path)
	return data, result, err
}

func (s *Service) exportFormatted(ctx context.Context, req Request, html string, stats HTMLStats, measurePageFields bool) ([]byte, *openxml.Result, []string, error) {
	folder, err := os.MkdirTemp("", "word-assets-*")
	if err != nil {
		return nil, nil, nil, err
	}
	defer os.RemoveAll(folder)
	files, html := s.stageProjectFigures(ctx, req, stats.AssetRefs, folder, html)
	opts := openxml.ExecuteOptions{JobFiles: files}
	var business *businessRenderInput
	if req.BusinessTemplate == nil && !req.AIOnlyFormat {
		html = `<section data-yb-export-template="true" data-yb-export-page-template="true">` + html + "</section>"
	}
	if req.BusinessTemplate != nil {
		input, err := s.stageBusinessDocument(ctx, req, folder, &opts)
		if err != nil {
			return nil, nil, nil, &Failure{Phase: "business", HTML: html, Cause: err}
		}
		business = &input
	}
	tocPath := ""
	for _, section := range req.Sections {
		if measurePageFields && section.TOC {
			tocPath = filepath.Join(folder, tocOnlyFilename)
			break
		}
	}
	data, result, err := s.renderDocx(ctx, html, req.Format, true, opts, documentRenderInput{business: business, feasibility: req.Feasibility, tocPath: tocPath})
	if err != nil {
		return nil, nil, nil, &Failure{Phase: "convert", HTML: html, Cause: err}
	}
	if !measurePageFields {
		return data, result, nil, nil
	}
	if req.OnProgress != nil && tocPath != "" {
		req.OnProgress(75, "正在计算目录及引用页码")
	}
	filled, warnings, err := s.fillPageFields(ctx, folder, data, tocPath, req.Format, result)
	if err != nil {
		return nil, nil, nil, &Failure{Phase: "page-numbers", HTML: html, Cause: err}
	}
	return filled, result, warnings, nil
}

func (s *Service) stageProjectFigures(ctx context.Context, req Request, refs []string, folder, html string) (map[string]string, string) {
	scope := storage.Scope{TenantID: req.TenantID, ProjectID: req.ProjectID}
	files := make(map[string]string, len(refs))
	diagrams := make(map[string]bool)
	for _, ref := range refs {
		if !filepath.IsLocal(ref) || strings.ContainsAny(ref, `\:`) || strings.Contains(ref, "..") ||
			ref == "request.json" || ref == "result.json" || ref == "document.docx" || ref == "export/template.docx" {
			continue
		}
		if _, exists := files[ref]; exists {
			continue
		}
		path := filepath.Join(folder, fmt.Sprintf("figure-%d", len(files)))
		if data, staged := req.FigureData[ref]; staged {
			if err := os.WriteFile(path, data, 0o600); err != nil {
				s.log.Warn("准备候选配图失败", "ref", ref, "error", err)
				continue
			}
			files[ref] = path
			continue
		}
		reader, asset, err := s.artifacts.Get(ctx, scope, ref, 0)
		if err != nil {
			s.log.Warn("导出配图不可用", "ref", ref, "error", err)
			continue
		}
		diagram, processed := htmlFigureStatus(asset)
		if diagram {
			diagrams[ref] = true
		}
		if diagram && !processed && asset.SizeBytes <= 32<<20 {
			err = stageLegacyHTMLFigure(path, reader)
		} else {
			err = copyProjectFigure(path, reader)
		}
		if err != nil {
			s.log.Warn("读取导出配图失败", "ref", ref, "error", err)
			continue
		}
		files[ref] = path
	}
	return files, containHTMLFigures(html, diagrams)
}

func copyProjectFigure(path string, input io.ReadCloser) error {
	defer input.Close()
	output, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = io.Copy(output, input)
	return errors.Join(err, output.Close())
}

func (s *Service) exportLegacy(ctx context.Context, req Request, html string, stats HTMLStats) ([]byte, *openxml.Result, error) {
	template, cleanup, err := s.prepareTemplate(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	defer cleanup()
	folder, err := os.MkdirTemp("", "word-legacy-*")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(folder)

	const remoteTemplate = "export/template.docx"
	files, html := s.stageProjectFigures(ctx, req, stats.AssetRefs, folder, html)
	files[remoteTemplate] = template
	path := filepath.Join(folder, "document.docx")
	target := req.TargetID
	if target == "" {
		target = "technical-plan"
	}
	result, err := s.openxml.ExecuteWithFiles(ctx, map[string]any{
		"action":                  "insert-body-html",
		"input":                   remoteTemplate,
		"target_id":               target,
		"image_max_width_percent": 90,
		"html":                    html,
	}, openxml.ExecuteOptions{
		Files:       files,
		CollectBack: map[string]string{remoteTemplate: path},
	})
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(path)
	return data, result, err
}
