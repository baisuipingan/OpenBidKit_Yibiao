package export

import (
	"strings"
	"testing"

	"milobid-web/internal/service/artifact"
)

func TestHTMLFiguresOnly(t *testing.T) {
	a := &artifact.Asset{Source: "agent", Kind: artifact.KindImage, MimeType: "image/png"}
	for _, tc := range []struct {
		meta               string
		diagram, processed bool
	}{
		{`{"generation":"htmlImage"}`, true, false},
		{`{"generation":"htmlImage","htmlFrameProcessed":true}`, true, true},
		{`{"generation":"mermaid"}`, false, false},
		{`{"generation":"aiImage"}`, false, false},
		{`{}`, false, false},
	} {
		a.Metadata = []byte(tc.meta)
		if diagram, processed := htmlFigureStatus(a); diagram != tc.diagram || processed != tc.processed {
			t.Errorf("unexpected handling of %s", tc.meta)
		}
	}
	const photo = `<figure data-yb-size="wide" data-yb-fit="cover"><img data-yb-asset-ref="photo.png"/></figure>`
	const prefix = `<!-- milobid:block --><table><tbody><tr><td>图示 &amp; 说明`
	const suffix = `<img data-yb-asset-ref="flow.png"/><figcaption>流程图</figcaption></figure></td></tr></tbody></table>`
	for _, fit := range []string{"", ` data-yb-fit="cover"`, ` data-yb-fit="contain"`} {
		in := prefix + `<figure data-yb-size="wide"` + fit + `>` + suffix + photo
		got := containHTMLFigures(in, map[string]bool{"flow.png": true})
		if !strings.HasPrefix(got, prefix) || !strings.HasSuffix(got, suffix+photo) || strings.Count(got, `data-yb-fit="contain"`) != 1 || strings.Count(got, "data-yb-fit") != 2 {
			t.Errorf("wrong figure fit: %s", got)
		}
	}
}
