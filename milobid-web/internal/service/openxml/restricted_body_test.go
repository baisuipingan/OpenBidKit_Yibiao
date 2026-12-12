package openxml

import (
	"strings"
	"testing"
)

func TestRestrictedBodyRetainsBlockOrder(t *testing.T) {
	raw := `<p>图表之前</p>
<table data-yb-preset="headerRow"><tr><th>计划</th></tr></table>
<figure data-yb-size="wide" data-yb-fit="contain"><img data-yb-asset-ref="figures/task/image.png" alt="流程图"><figcaption>分项流程</figcaption></figure>
<p>图表之后</p>`
	stored, err := EncodeRestrictedBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	body, marked, err := DecodeRestrictedBody(stored)
	if err != nil || !marked || body.Paragraphs != 2 || body.Tables != 1 || body.Figures != 1 ||
		len(body.AssetRefs) != 1 || body.AssetRefs[0] != "figures/task/image.png" {
		t.Fatalf("unexpected parsed body: %+v marked=%v err=%v", body, marked, err)
	}
	content := body.HTML
	for _, block := range []string{"<p>图表之前", "<table", "<figure", "<p>图表之后"} {
		var found bool
		_, content, found = strings.Cut(content, block)
		if !found {
			t.Fatalf("block %s missing or reordered in %s", block, body.HTML)
		}
	}
	encodedAgain, err := EncodeRestrictedBody(stored)
	if err != nil || stored != encodedAgain {
		t.Fatalf("normalization changed stored body: %v", err)
	}
	if _, marked, err := DecodeRestrictedBody("旧正文\n\n## 小标题"); marked || err != nil {
		t.Fatalf("legacy Markdown marked=%v err=%v", marked, err)
	}
}

func TestRestrictedBodyRejectsUnusableFragments(t *testing.T) {
	for name, raw := range map[string]string{
		"missing body":                "<!-- marker -->",
		"empty block":                 "<p> </p>",
		"executable element":          "<script></script>",
		"attribute outside allowlist": `<p onclick="invalid">正文</p>`,
		"remote image":                `<figure data-yb-size="wide"><img data-yb-asset-ref="https://example.com/chart.png"></figure>`,
		"escaping image path":         `<figure data-yb-size="wide"><img data-yb-asset-ref="../chart.png"></figure>`,
		"invalid figure size":         `<figure><img data-yb-asset-ref="figures/chart.png"></figure>`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := EncodeRestrictedBody(raw); err == nil {
				t.Fatalf("accepted unsupported fragment %q", raw)
			}
		})
	}
}
