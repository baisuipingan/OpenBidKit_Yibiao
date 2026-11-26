package export

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/patrick/yibiao-web/internal/service/docparse"
	"github.com/patrick/yibiao-web/internal/service/openxml"
)

const tocOnlyFilename = "toc-only.docx"

type pageBookmark struct {
	Name     string `json:"bookmark"`
	AfterTOC bool   `json:"afterToc"`
}

type documentPageFields struct {
	TOC *struct {
		Entries []pageBookmark `json:"entries"`
	} `json:"toc"`
	References *struct {
		Anchors []pageBookmark `json:"anchors"`
	} `json:"pageRefs"`
}

func (s *Service) fillPageFields(ctx context.Context, root string, full []byte, tocPath string, format json.RawMessage, rendered *openxml.Result) ([]byte, []string, error) {
	var fields documentPageFields
	if err := json.Unmarshal(rendered.Raw, &fields); err != nil {
		return nil, nil, err
	}
	var toc, refs []pageBookmark
	if fields.TOC != nil {
		toc = fields.TOC.Entries
	}
	if fields.References != nil {
		refs = fields.References.Anchors
	}
	if len(toc) == 0 && len(refs) == 0 {
		return full, nil, nil
	}
	fullPath := filepath.Join(root, "full.docx")
	if err := os.WriteFile(fullPath, full, 0o600); err != nil {
		return nil, nil, err
	}

	measureCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	offset := pageNumberOffset(format)
	pageNumbers, anchorPages, err := s.measurePageFields(measureCtx, root, fullPath, tocPath, offset, toc, refs)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		s.log.Warn("无法测量 Word 页码", "error", err)
		pageNumbers = pagesFor(toc, nil, 0, 0)
		anchorPages = pagesFor(refs, nil, 0, 0)
	}

	filled, fillErr := s.writePageFields(ctx, root, fullPath, "filled", map[string]any{"page_numbers": pageNumbers, "page_refs": anchorPages})
	if fillErr != nil {
		return nil, nil, fmt.Errorf("回填 Word 页码失败: %w", fillErr)
	}
	var warnings []string
	if len(toc) > 0 && len(pageNumbers) < len(toc) {
		warnings = append(warnings, "部分目录页码未能测量，已留空。请在 Word 中更新目录域。")
	} else if len(toc) > 0 {
		warnings = append(warnings, "目录页码已按服务器排版回填，排版有变动时可在 Word 中更新。")
	}
	if len(refs) > 0 && len(anchorPages) < len(refs) {
		warnings = append(warnings, "部分页码引用未能测量，已留空。请在 Word 中更新页码域。")
	}
	data, err := os.ReadFile(filled)
	return data, warnings, err
}

func (s *Service) measurePageFields(ctx context.Context, root, fullPath, tocPath string, offset int, toc, refs []pageBookmark) (map[string]string, map[string]string, error) {
	var fullPDF string
	var err error
	if len(refs) == 0 {
		fullPDF, err = measurePDF(ctx, root, fullPath)
	} else {
		fullPDF, err = s.renderPDFWithCachedReferences(ctx, root, fullPath)
	}
	if err != nil {
		return nil, nil, err
	}
	output, err := exec.CommandContext(ctx, "pdfinfo", "-dests", fullPDF).Output()
	if err != nil {
		return nil, nil, err
	}
	destinations := readPDFDestinations(string(output))
	delta := 0
	if len(toc) > 0 && tocPath != "" && len(destinations) != 0 {
		startPages, err := measurePDFPageCount(ctx, root, tocPath)
		if err != nil {
			return nil, nil, err
		}
		for round := 1; round <= 3; round++ {
			current := pagesFor(toc, destinations, offset, delta)
			shortPath, err := s.writePageFields(ctx, root, tocPath, fmt.Sprintf("toc-filled-%d", round), map[string]any{"page_numbers": current})
			if err != nil {
				return nil, nil, err
			}
			finalPages, err := measurePDFPageCount(ctx, root, shortPath)
			if err != nil {
				return nil, nil, err
			}
			if delta == startPages-finalPages {
				break
			}
			delta = startPages - finalPages
		}
	}
	return pagesFor(toc, destinations, offset, delta), pagesFor(refs, destinations, offset, delta), nil
}

func pagesFor(items []pageBookmark, pages map[string]int, offset, delta int) map[string]string {
	if len(items) == 0 {
		return nil
	}
	result := make(map[string]string)
	for _, item := range items {
		if page, found := pages[item.Name]; found {
			if item.AfterTOC {
				page -= delta
			}
			if page += offset; page > 0 {
				result[item.Name] = strconv.Itoa(page)
			}
		}
	}
	return result
}

func readPDFDestinations(output string) map[string]int {
	destinations := make(map[string]int)
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		page, err := strconv.Atoi(fields[0])
		if err != nil || page <= 0 {
			continue
		}
		name := strings.Trim(fields[len(fields)-1], `"`)
		// LibreOffice's PDF filter encodes the leading underscore as 5F.
		if strings.HasPrefix(name, "5F") || strings.HasPrefix(name, "5f") {
			name = "_" + name[2:]
		}
		if strings.HasPrefix(name, "_Toc") || strings.HasPrefix(name, "_YbP") {
			destinations[name] = page
		}
	}
	return destinations
}

func pageNumberOffset(format json.RawMessage) int {
	var config struct {
		Page struct {
			Enabled bool `json:"page_number_enabled"`
			Start   int  `json:"page_number_start"`
		} `json:"page"`
	}
	if json.Unmarshal(format, &config) == nil && config.Page.Enabled {
		return max(config.Page.Start-1, 0)
	}
	return 0
}

func (s *Service) writePageFields(ctx context.Context, root, input, output string, request map[string]any) (string, error) {
	const sourceName = "source.docx"
	output += ".docx"
	path := filepath.Join(root, output)
	request["action"] = "fill-toc-page-numbers"
	request["input"] = sourceName
	request["output"] = output
	_, err := s.openxml.ExecuteWithFiles(ctx, request, openxml.ExecuteOptions{
		JobFiles:        map[string]string{sourceName: input},
		CollectJobFiles: map[string]string{output: path},
	})
	return path, err
}

func (s *Service) renderPDFWithCachedReferences(ctx context.Context, root, source string) (string, error) {
	// LibreOffice expands nested Word IF/PAGEREF fields incorrectly. Use their
	// cached results in a disposable copy so the saved Word stays editable.
	copy, err := s.writePageFields(ctx, root, source, "pdf-source", map[string]any{"flatten_page_refs": true})
	if err != nil {
		return "", err
	}
	return measurePDF(ctx, root, copy)
}

func measurePDF(ctx context.Context, root, source string) (string, error) {
	office, err := docparse.FindLibreOffice()
	if err != nil {
		return "", err
	}
	profile := (&url.URL{Scheme: "file", Path: filepath.Join(root, "profile")}).String()
	args := []string{"-env:UserInstallation=" + profile, "--headless", "--norestore",
		"--convert-to", `pdf:writer_pdf_Export:{"ExportBookmarks":{"type":"boolean","value":"true"},"ExportBookmarksToPDFDestination":{"type":"boolean","value":"true"}}`,
		"--outdir", root, source}
	if err := exec.CommandContext(ctx, office, args...).Run(); err != nil {
		return "", fmt.Errorf("LibreOffice 排版失败: %w", err)
	}
	return strings.TrimSuffix(source, ".docx") + ".pdf", nil
}

func measurePDFPageCount(ctx context.Context, root, source string) (int, error) {
	path, err := measurePDF(ctx, root, source)
	if err != nil {
		return 0, err
	}
	data, err := exec.CommandContext(ctx, "pdfinfo", path).Output()
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if value, found := strings.CutPrefix(line, "Pages:"); found {
			return strconv.Atoi(strings.TrimSpace(value))
		}
	}
	return 0, fmt.Errorf("PDF 缺少页数")
}
