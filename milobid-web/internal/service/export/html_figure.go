package export

import (
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/render"
)

func htmlFigureStatus(asset *artifact.Asset) (diagram, processed bool) {
	if asset == nil || asset.Kind != artifact.KindImage || asset.Source != "agent" || asset.MimeType != "image/png" {
		return false, false
	}
	var meta struct {
		Generation string `json:"generation"`
		Processed  bool   `json:"htmlFrameProcessed"`
	}
	if json.Unmarshal(asset.Metadata, &meta) != nil || meta.Generation != "htmlImage" {
		return false, false
	}
	return true, meta.Processed
}

// Old documents keep their original assets. Only the disposable Word job
// receives a compact copy, including during section preview and pagination.
func stageLegacyHTMLFigure(path string, reader io.ReadCloser) error {
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	if compact, err := render.TrimHTMLFrame(data, false); err == nil && compact != nil {
		data = compact.Data
	}
	return os.WriteFile(path, data, 0600)
}

// The Word helper defaults to cover, which would cut off the sides of
// auto-height diagrams. Change only the matching figure's opening tag.
func containHTMLFigures(source string, diagrams map[string]bool) string {
	if len(diagrams) == 0 {
		return source
	}
	z := html.NewTokenizer(strings.NewReader(source))
	var out strings.Builder
	var figure html.Token
	var start, end, pos, written int
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			if written == 0 {
				return source
			}
			out.WriteString(source[written:])
			return out.String()
		}
		n := len(z.Raw())
		pos += n
		if kind == html.EndTagToken && end != 0 {
			if name, _ := z.TagName(); string(name) == "figure" {
				end = 0
			}
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		tag := z.Token()
		switch tag.Data {
		case "figure":
			figure, start, end = tag, pos-n, pos
			if slices.Contains(tag.Attr, html.Attribute{Key: "data-yb-fit", Val: "contain"}) {
				end = 0
			}
		case "img":
			if end == 0 {
				continue
			}
			for _, attr := range tag.Attr {
				if attr.Key != "data-yb-asset-ref" || !diagrams[attr.Val] {
					continue
				}
				fit := html.Attribute{Key: "data-yb-fit", Val: "contain"}
				if i := slices.IndexFunc(figure.Attr, func(a html.Attribute) bool { return a.Key == fit.Key }); i >= 0 {
					figure.Attr[i] = fit
				} else {
					figure.Attr = append(figure.Attr, fit)
				}
				out.WriteString(source[written:start])
				out.WriteString(figure.String())
				written = end
				break
			}
			end = 0
		}
	}
}
