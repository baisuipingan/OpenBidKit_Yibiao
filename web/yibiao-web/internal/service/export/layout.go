package export

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/render"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type layoutSources struct {
	targets map[string]bool
	anchors []render.WordLayoutSource
}

// MeasureLayout creates a transient copy of the normal export with bookmarks
// that locate original top-level blocks in the rendered Word layout.
func (s *Service) MeasureLayout(ctx context.Context, req Request, renderer *render.Client, targets map[string]bool) ([]render.WordLayoutGap, error) {
	layout := &layoutSources{targets: targets}
	var markup string
	var stats HTMLStats
	var err error
	if req.BusinessTemplate != nil || req.AIOnlyFormat {
		var chapters []businesstemplate.Chapter
		if req.BusinessTemplate != nil {
			chapters = req.BusinessTemplate.Chapters
		}
		markup, stats, err = s.buildBusinessSections(req.Sections, chapters, layout)
	} else {
		markup, stats, err = s.buildSectionHTML(req.Sections, layout, req.Feasibility != nil)
	}
	if err != nil {
		return nil, err
	}
	hasImages := false
	for _, anchor := range layout.anchors {
		hasImages = hasImages || anchor.Image
	}
	if !hasImages {
		return nil, nil
	}

	data, _, _, err := s.exportFormatted(ctx, req, markup, stats, false)
	if err != nil {
		return nil, err
	}
	var format struct {
		Page struct {
			Orientation string `json:"orientation"`
			TwoColumn   bool   `json:"two_column"`
		} `json:"page"`
	}
	if len(req.Format) > 0 {
		if err := json.Unmarshal(req.Format, &format); err != nil {
			return nil, err
		}
	}
	return renderer.WordLayout(ctx, data, layout.anchors, format.Page.Orientation == "landscape" && format.Page.TwoColumn)
}

func (s *layoutSources) writeMarker(output *strings.Builder, source render.WordLayoutSource) {
	source.Name = fmt.Sprintf("yb_layout_%d", len(s.anchors)+1)
	s.anchors = append(s.anchors, source)
	fmt.Fprintf(output, "<p>YIBIAOLAYOUT:%s</p>\n", source.Name)
}

func (s *layoutSources) markHeading(output *strings.Builder, id string, heading int) {
	if s != nil {
		s.writeMarker(output, render.WordLayoutSource{SectionID: id, BlockIndex: -1, Heading: heading})
	}
}

func (s *layoutSources) writeBody(output *strings.Builder, id, body string) error {
	if !s.targets[id] {
		output.WriteString(body)
		return nil
	}
	blocks, err := LayoutBodyBlocks(body)
	if err != nil {
		return err
	}
	for index, block := range blocks {
		caption, image := LayoutImageBlock(block)
		s.writeMarker(output, render.WordLayoutSource{SectionID: id, BlockIndex: index, Image: image, Text: caption})
		output.WriteString("<!-- yibiao:block -->\n")
		if err := html.Render(output, block); err != nil {
			return err
		}
		output.WriteByte('\n')
	}
	return nil
}

// LayoutBodyBlocks returns the element blocks from validated section HTML.
func LayoutBodyBlocks(body string) ([]*html.Node, error) {
	context := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(body), context)
	if err != nil {
		return nil, err
	}
	blocks := make([]*html.Node, 0, len(nodes))
	for _, node := range nodes {
		if node.Type == html.ElementNode {
			blocks = append(blocks, node)
		}
	}
	return blocks, nil
}

func LayoutImageBlock(block *html.Node) (string, bool) {
	var captions []string
	image := false
	for node := range block.Descendants() {
		switch node.DataAtom {
		case atom.Img:
			image = true
		case atom.Figcaption:
			if caption := LayoutBlockText(node); caption != "" {
				captions = append(captions, caption)
			}
		}
	}
	return strings.Join(captions, "；"), image
}

func LayoutBlockText(block *html.Node) string {
	var text strings.Builder
	for node := range block.Descendants() {
		if node.Type == html.TextNode {
			text.WriteString(node.Data)
		}
	}
	return strings.TrimSpace(text.String())
}
