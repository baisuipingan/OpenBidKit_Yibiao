package businesstemplate

import (
	"context"
	"testing"
)

func TestChineseAmountMatchesReview(t *testing.T) {
	cases := map[string]string{
		"￥0010，005.06 元":   "壹万零伍元零陆分",
		"123456":           "壹拾贰万叁仟肆佰伍拾陆元整",
		"1230000":          "壹佰贰拾叁万元整",
		"0.01":             "壹分",
		"0":                "零元整",
		"0900.9":           "玖佰元玖角整",
		"1000000000000001": "壹仟万亿零壹元整",
	}
	for input, expected := range cases {
		if got, ok := toChineseAmount(input); !ok || got != expected {
			t.Errorf("%q: got %q, %v; want %q", input, got, ok, expected)
		}
	}
	for _, input := range []string{"-1", "1e3", "9.999", "10000000000000000", "项目"} {
		if _, ok := toChineseAmount(input); ok {
			t.Errorf("%q unexpectedly accepted", input)
		}
	}
}

func TestFieldLinksUseConfirmedSource(t *testing.T) {
	fields := []Field{
		{ID: "source", Kind: "text"}, {ID: "copy", Kind: "text"},
		{ID: "upper", Kind: "text"}, {ID: "chain", Kind: "text"},
		{ID: "bad", Kind: "choice"}, {ID: "signature", Kind: "text", Signature: true},
	}
	links := SuggestFieldLinks(context.Background(), func(context.Context, string) (string, error) {
		return `{"links":[
			{"source":"source","target":"copy","form":"same"},
			{"source":"source","target":"upper","form":"uppercase"},
			{"source":"copy","target":"chain","form":"same"},
			{"source":"source","target":"bad","form":"same"},
			{"source":"source","target":"signature","form":"same"}
		]}`, nil
	}, fields)
	if len(links) != 2 {
		t.Fatalf("expected two eligible, independent links, got %#v", links)
	}
	values := map[string]string{"source": "￥5.07", "upper": "浏览器提供的值"}
	ApplyFieldLinks(values, links)
	if values["upper"] != "伍元零柒分" || values["copy"] != "￥5.07" {
		t.Fatalf("unexpected confirmed fill values: %#v", values)
	}
	delete(values, "source")
	ApplyFieldLinks(values, links)
	if len(values) != 0 {
		t.Fatalf("clearing source should clear both targets: %#v", values)
	}
}
