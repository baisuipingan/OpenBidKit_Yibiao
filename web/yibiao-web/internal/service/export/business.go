package export

import (
	"context"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

type BusinessTemplate struct {
	AssetID           string
	Document          []byte
	Chapters          []businesstemplate.Chapter
	SignatureFieldIDs []string
	IdleListFieldIDs  []string
}

func (s *Service) buildBusinessHTML(sections []Section, chapters []businesstemplate.Chapter) (string, HTMLStats, error) {
	return s.buildBusinessSections(sections, chapters, nil)
}

func (s *Service) buildBusinessSections(sections []Section, chapters []businesstemplate.Chapter, layout *layoutSources) (string, HTMLStats, error) {
	appendices := make(map[string][]businesstemplate.Chapter)
	bodies := make(map[string][]businesstemplate.Chapter)
	for _, chapter := range chapters {
		if chapter.Generated != nil {
			after := chapter.Generated.After
			if chapter.Generated.Mode == "body" {
				bodies[after] = append(bodies[after], chapter)
			} else {
				appendices[after] = append(appendices[after], chapter)
			}
		}
	}
	for host, chapters := range bodies {
		appendices[host] = append(chapters, appendices[host]...)
	}
	pages := make([]string, len(sections))
	for i := len(sections) - 1; i >= 0; i-- {
		section := sections[i]
		pages[i] = fmt.Sprint(!section.BasePage)
		// Keep a parent heading on the same page range as its first child.
		if section.Business || (i+1 < len(sections) && sections[i+1].Level > section.Level && pages[i+1] == "business") {
			pages[i] = "business"
		}
	}

	var document strings.Builder
	var totals HTMLStats
	var issues []SectionBodyIssue
	for i := 0; i < len(sections); {
		section := sections[i]
		end := i + 1
		for end < len(sections) && len(appendices[sections[end-1].NodeID]) == 0 &&
			!section.Business && !sections[end].Business && pages[end] == pages[i] && sections[end].BaseStyle == section.BaseStyle {
			end++
		}
		last := sections[end-1]
		generated := appendices[last.NodeID]
		generatedBodies := len(bodies[last.NodeID])
		group := sections[i:end]
		if generatedBodies != 0 && len(last.PageEnds) != 0 {
			group = append([]Section(nil), group...)
			group[len(group)-1].PageEnds = nil
		}
		if section.Business {
			writeBusinessRange(&document, pages[i], group[0], "")
		}
		var stats HTMLStats
		if !section.Business {
			body, sectionStats, err := s.buildSectionHTML(group, layout, false)
			var invalid *InvalidSectionBodyError
			if errors.As(err, &invalid) {
				issues = append(issues, invalid.Issues...)
				i = end
				continue
			}
			if err != nil {
				return "", totals, err
			}
			stats = sectionStats
			fmt.Fprintf(&document, `<section data-yb-export-template="%t" data-yb-export-page-template="%s">%s</section>`+"\n", !section.BaseStyle, pages[i], body)
		}
		for index, chapter := range generated {
			level := last.Level
			if chapter.Generated.Mode == "attach" {
				level++
			}
			part := Section{NodeID: chapter.ID, Title: chapter.Title, Level: level, BaseStyle: last.BaseStyle, Front: last.Front}
			if index == generatedBodies-1 {
				part.PageEnds = last.PageEnds
			}
			writeBusinessRange(&document, pages[i], part, chapter.Generated.Mode)
		}
		totals.Paragraphs += stats.Paragraphs
		totals.Tables += stats.Tables
		totals.Figures += stats.Figures
		totals.Chars += stats.Chars
		totals.AssetRefs = append(totals.AssetRefs, stats.AssetRefs...)
		i = end
	}
	if len(issues) != 0 {
		return "", HTMLStats{}, &InvalidSectionBodyError{Issues: issues}
	}
	return document.String(), totals, nil
}

func writeBusinessRange(document *strings.Builder, page string, section Section, generated string) {
	attributes := ""
	if generated != "" {
		attributes = ` data-yb-generated="` + html.EscapeString(generated) + `"`
	}
	if section.Front {
		attributes += ` data-yb-front-page="true"`
	}
	fmt.Fprintf(document, `<section data-yb-export-template="%t" data-yb-export-page-template="%s" data-yb-business-chapter="%s" data-yb-business-level="%d" data-yb-business-title="%s" data-yb-outline-number="%s" data-yb-anchor-start="%s" data-yb-anchor-end="%s"%s></section>`+"\n",
		!section.BaseStyle, page, html.EscapeString(section.NodeID), max(1, min(section.Level, 6)), html.EscapeString(section.Title), html.EscapeString(section.Number),
		html.EscapeString(strings.Join(section.PageStarts, " ")), html.EscapeString(strings.Join(section.PageEnds, " ")), attributes)
}

type businessRenderInput struct {
	Input             string                     `json:"input"`
	Chapters          []businesstemplate.Chapter `json:"chapters"`
	SignatureFieldIDs []string                   `json:"signature_field_ids,omitempty"`
	IdleListFieldIDs  []string                   `json:"idle_list_field_ids,omitempty"`
}

// stageBusinessDocument stages a project-owned filled template in an isolated
// OpenXML workspace directory. The associated chapter ranges refer to this copy.
func (s *Service) stageBusinessDocument(ctx context.Context, req Request, folder string, opts *openxml.ExecuteOptions) (businessRenderInput, error) {
	local := filepath.Join(folder, "business-template.docx")
	if len(req.BusinessTemplate.Document) > 0 {
		if err := os.WriteFile(local, req.BusinessTemplate.Document, 0o600); err != nil {
			return businessRenderInput{}, fmt.Errorf("准备商务模版失败：%w", err)
		}
	} else {
		scope := storage.Scope{TenantID: req.TenantID, ProjectID: req.ProjectID}
		reader, doc, err := s.artifacts.GetByID(ctx, scope.TenantID, req.BusinessTemplate.AssetID)
		if err != nil {
			return businessRenderInput{}, fmt.Errorf("读取商务模版失败：%w", err)
		}
		if doc.Scope != scope || doc.Kind != artifact.KindTemplate || !strings.HasPrefix(doc.Name, "business-template/") {
			reader.Close()
			return businessRenderInput{}, fmt.Errorf("商务模版不属于当前项目")
		}
		if err := copyProjectFigure(local, reader); err != nil {
			return businessRenderInput{}, fmt.Errorf("读取商务模版失败：%w", err)
		}
	}
	subdir := "business-export-" + uuid.NewString()
	remote := subdir + "/template.docx"
	opts.WorkspaceSubdir = subdir
	opts.Files = map[string]string{remote: local}
	return businessRenderInput{
		Input: remote, Chapters: req.BusinessTemplate.Chapters,
		SignatureFieldIDs: req.BusinessTemplate.SignatureFieldIDs, IdleListFieldIDs: req.BusinessTemplate.IdleListFieldIDs,
	}, nil
}
