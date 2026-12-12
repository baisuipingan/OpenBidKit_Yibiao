package outline

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateFormatOutline(t *testing.T) {
	sources := FormatSources{
		"word-one": {
			Start: 0, End: 12,
			Entries: []FormatSourceEntry{
				{0, "第六章　投标文件格式"},
				{1, "一、商务响应"},
				{2, ""},
				{3, "（一）资质"},
				{4, "声明"},
				{6, "（二）服务承诺"},
				{7, "承诺正文"},
				{8, "独立附录"},
				{9, "附录正文"},
			},
		},
		"word-two": {
			Start: 0, End: 5,
			Entries: []FormatSourceEntry{{0, "补充格式"}, {1, "条款响应表"}},
		},
		"招标原文.md": {
			Start: 1, End: 5,
			Entries: []FormatSourceEntry{{1, "补充说明"}, {2, "## 联系信息"}, {3, "按要求填写"}},
		},
	}

	const valid = `{
		"basis":"format-template",
		"format_scope":[{"source":"word-one","start":0,"end":8},{"source":"word-two","start":0,"end":5},{"source":"招标原文.md","start":1,"end":5}],
		"outline":[
			{"title":"商务响应","source":{"source":"word-one","start":1,"end":8},"children":[
				{"title":"资质声明","source":{"source":"word-one","start":2,"end":6}},
				{"title":"服务承诺","source":{"source":"word-one","start":6,"end":8},"post_award":true}
			]},
			{"title":"条款响应表","source":{"source":"word-two","start":1,"end":5}},
			{"title":"联系信息","source":{"source":"招标原文.md","start":2,"end":5}}
		]
	}`
	tests := []struct {
		name, before, after, errorSubstring string
	}{
		{name: "multiple sources and split title"},
		{"unknown source", `"source":"word-two","start":1`, `"source":"missing","start":1`, "找不到来源"},
		{"missing source in a mixed set", `"source":"word-two","start":1`, `"start":1`, "填写 source"},
		{"missing zero-valued start", `"source":"word-one","start":0,`, `"source":"word-one",`, "整数 start 和 end"},
		{"fractional position", `"start":2,"end":6`, `"start":2.5,"end":6`, "读取一级目录定位失败"},
		{"Word end out of bounds", `"word-two","start":0,"end":5`, `"word-two","start":0,"end":6`, "超出来源"},
		{"Markdown starts at one", `"招标原文.md","start":1`, `"招标原文.md","start":0`, "超出来源"},
		{"empty range", `"start":2,"end":6`, `"start":2,"end":2`, "start 必须小于 end"},
		{"overlapping scopes", `"source":"word-two","start":0,"end":5`, `"source":"word-one","start":7,"end":12`, "原文范围重叠"},
		{"child outside parent", `"start":6,"end":8},"post_award"`, `"start":6,"end":9},"post_award"`, "同一来源的上级范围内"},
		{"child in another file", `"word-one","start":2,"end":6`, `"word-two","start":1,"end":3`, "同一来源的上级范围内"},
		{"sibling ranges overlap", `"start":2,"end":6`, `"start":2,"end":7`, "同级目录重叠"},
		{"siblings out of order", `"start":6,"end":8},"post_award"`, `"start":1,"end":2},"post_award"`, "顺序颠倒"},
		{"title does not match", `"title":"资质声明"`, `"title":"资质保证"`, "标题 \"资质保证\""},
		{"empty title", `"title":"资质声明"`, `"title":""`, "缺少目录标题"},
		{"unknown basis", `"basis":"format-template"`, `"basis":"guess"`, "/basis"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			raw := valid
			if test.before != "" {
				raw = strings.Replace(valid, test.before, test.after, 1)
				if raw == valid {
					t.Fatal("test input was not changed")
				}
			}
			err := ValidateFormatOutline([]byte(raw), sources)
			if test.errorSubstring == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.errorSubstring) {
				t.Fatalf("expected %q, got %v", test.errorSubstring, err)
			}
		})
	}

	t.Run("root order follows format scopes", func(t *testing.T) {
		var payload FormatOutline
		if err := json.Unmarshal([]byte(valid), &payload); err != nil {
			t.Fatal(err)
		}
		payload.Outline[1], payload.Outline[2] = payload.Outline[2], payload.Outline[1]
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateFormatOutline(raw, sources); err == nil || !strings.Contains(err.Error(), "format_scope 的段落顺序") {
			t.Fatalf("expected scope order error, got %v", err)
		}
	})
}

func TestValidateFormatOutlineSingleSourceAndFallback(t *testing.T) {
	source := FormatSources{"word": {
		Start: 0, End: 5,
		Entries: []FormatSourceEntry{{0, "引言"}, {1, "第一章：商务说明"}, {2, "甲"}, {3, "乙"}, {4, "迟到的标题"}},
	}}
	tests := []struct {
		name, raw, errorSubstring string
	}{
		{"single source may omit its ID", `{"basis":"format-template","format_scope":[{"start":0,"end":5}],"outline":[{"title":"商务说明","source":{"start":1,"end":5}}]}`, ""},
		{"title must be near start", `{"basis":"format-template","format_scope":[{"start":0,"end":5}],"outline":[{"title":"迟到的标题","source":{"start":1,"end":5}}]}`, "与位置 1 起的原文不符"},
		{"title check respects exclusive end", `{"basis":"format-template","format_scope":[{"start":0,"end":5}],"outline":[{"title":"商务说明","source":{"start":0,"end":1}}]}`, "与位置 0 起的原文不符"},
		{"response requirements", `{"basis":"response-requirements","format_scope":null,"outline":[{"title":"商务说明"}]}`, ""},
		{"response must state null scope", `{"basis":"response-requirements","outline":[{"title":"商务说明"}]}`, "设为 null"},
		{"response must be flat", `{"basis":"response-requirements","format_scope":null,"outline":[{"title":"商务说明","children":[{"title":"具体事项"}]}]}`, "平铺的一级目录"},
		{"response cannot have a source", `{"basis":"response-requirements","format_scope":null,"outline":[{"title":"商务说明","source":{"start":1,"end":5}}]}`, "平铺的一级目录"},
		{"response cannot mark post-award", `{"basis":"response-requirements","format_scope":null,"outline":[{"title":"商务说明","post_award":false}]}`, "平铺的一级目录"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateFormatOutline([]byte(test.raw), source)
			if test.errorSubstring == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.errorSubstring) {
				t.Fatalf("expected %q, got %v", test.errorSubstring, err)
			}
		})
	}
}
