package qualityfield

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func TestPreciseFieldEditAndExclusions(t *testing.T) {
	body := "招标原文：项目名称：待填写\n> 姓名：___\n________\n按要求办理，待确认后实施。\n项目经理姓名：待填写，项目名称：待填写\n计划开工日期：\n|安全员证书编号|待补充| |\n<blockquote>待确认</blockquote><table><tr><td>联系人：</td><td>待确认</td><td></td></tr></table>"
	fields := Source("a", "概述", body, true)
	if len(fields) != 5 || fields[1].Name != "项目名称" || fields[3].Name != "安全员证书编号" || fields[4].Name != "联系人" {
		t.Fatalf("%+v", fields)
	}
	next, e := fields[1].Replace(body, "隔离项目")
	if e != nil || !strings.Contains(next, "项目经理姓名：待填写，项目名称：隔离项目") {
		t.Fatal(e, next)
	}
	if _, e = fields[0].Replace(next, "旧值"); e == nil {
		t.Fatal("stale edit accepted")
	}
	if _, e = fields[2].Replace(body, "2026年1月1日"); e != nil {
		t.Fatal(e)
	}
	for _, v := range []string{"<img>", "待确认", "|", ""} {
		if _, e := fields[0].Replace(body, v); e == nil {
			t.Fatal(v)
		}
	}
}
func TestWordRunsAndUnmapped(t *testing.T) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	f, _ := z.Create("word/document.xml")
	f.Write([]byte(`<document><tbl><tr><tc><p><r><t>项目名称</t></r></p></tc><tc><p><r><t>待填</t></r><r><t>写</t></r></p></tc></tr></tbl></document>`))
	h, _ := z.Create("word/header1.xml")
	h.Write([]byte(`<hdr><p><t>【待确认：日期】</t></p></hdr>`))
	z.Close()
	word, err := Word(buf.Bytes())
	if err != nil || len(word) != 2 || !strings.Contains(word[0].Location, "第 2 列") {
		t.Fatal(err, word)
	}
	merged := Merge(Source("a", "概述", "项目名称：待填写", true), word)
	if len(merged) != 2 || !merged[0].Editable || merged[0].WordLocation == "" || merged[1].Editable || !strings.Contains(merged[1].Location, "header1") {
		t.Fatal(merged)
	}
}
