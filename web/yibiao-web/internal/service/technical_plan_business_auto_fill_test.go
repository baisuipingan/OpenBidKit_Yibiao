package service

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
)

func TestBusinessFillUnitsGroupNamesAndKeepListRows(t *testing.T) {
	snapshot := businessTemplateSnapshot{
		Fields: businesstemplate.FieldSet{
			Chapters: []businesstemplate.Chapter{
				{ID: "manual", StartBlock: 0, EndBlock: 1},
				{ID: "auto", StartBlock: 1, EndBlock: 3, AutoFill: true},
				{ID: "generated", StartBlock: 3, EndBlock: 4, AutoFill: true, Generated: &businesstemplate.GeneratedPlacement{Mode: "attach"}},
			},
			Fields: []businesstemplate.Field{
				{ID: "f1", Name: "项目名称", Kind: "text", FillBy: "manual"},
				{ID: "f2", Name: "项目名称", Kind: "text", FillBy: "manual", Context: "项目名称：【待填写】"},
				{ID: "f3", Name: "签字", Kind: "text", FillBy: "manual", Signature: true},
				{ID: "f4", Name: "规则", Kind: "text", FillBy: "rule"},
				{ID: "f5", Name: "姓名", Kind: "text", FillBy: "manual", TableID: "t1", Row: 2},
				{ID: "f6", Name: "姓名", Kind: "text", FillBy: "manual", TableID: "t1", Row: 3},
				{ID: "f7", Name: "资质", Kind: "attachment", FillBy: "manual"},
				{ID: "f8", Name: "名称", Kind: "text", FillBy: "manual", TableID: "entry-1", Row: 1, Entry: true},
				{ID: "f9", Name: "项目名称", Kind: "text", FillBy: "manual"},
			},
		},
		Layout: json.RawMessage(`{"blocks":[
			{"index":0,"segments":[{"field_id":"f1"}]},
			{"index":1,"segments":[{"field_id":"f2"},{"field_id":"f3"},{"field_id":"f4"},{"field_id":"f8"},{"field_id":"f9"}]},
			{"index":2,"type":"table","rows":[
				{"cells":[{"blocks":[{"segments":[{"field_id":"f5"}]}]}]},
				{"cells":[{"blocks":[{"segments":[{"field_id":"f6"}]}]}]}
			]},
			{"index":3,"type":"field","field_id":"f7"}
		]}`),
	}
	units := businessFillUnits(&snapshot)
	if len(units) != 7 {
		t.Fatalf("unexpected unit count: %+v", units)
	}
	if manual, automatic := units[0], units[1]; !reflect.DeepEqual(manual.IDs, []string{"f1"}) ||
		manual.Field.FillBy != "manual" || !reflect.DeepEqual(automatic.IDs, []string{"f2", "f9"}) ||
		automatic.Field.FillBy != "ai" || automatic.Field.Context == "" {
		t.Fatalf("same-name manual position was not separated from the two automatic positions: %+v", units)
	}
	if units[2].Field.FillBy != "manual" || !units[2].Field.Signature ||
		units[3].Field.Row != 2 || units[4].Field.Row != 3 ||
		units[3].Field.FillBy != "ai" || units[5].Field.FillBy != "manual" ||
		units[6].Field.TableID == "" || !units[6].Field.Entry {
		t.Fatalf("signature, table rows, or explicitly manual appendix was lost: %+v", units)
	}
	values, err := expandBusinessReviewValues([]BusinessReviewValue{{Key: "f2", Value: "示例项目"}}, units, nil)
	if err != nil || len(values) != 2 || values[1].Key != "f9" || values[1].Value != "示例项目" {
		t.Fatalf("group did not expand to both Word positions: %+v %v", values, err)
	}
}

func TestBusinessAutoFillResultValidation(t *testing.T) {
	input := BusinessAutoFillInput{
		taskID: "task", baseID: "template",
		outline: []businesstemplate.RuleOutlineNode{{ID: "b1af3f61-6b7f-4ae0-a9b3-31ab46fa679c", Number: "2", Mode: "agent-generate"}},
		units: []businessFillUnit{
			{Field: businesstemplate.Field{ID: "project", Kind: "text"}},
			{Field: businesstemplate.Field{ID: "selection", Kind: "select", Options: []string{"适用", "不适用"}}},
			{Field: businesstemplate.Field{ID: "license", Kind: "attachment"}},
			{Field: businesstemplate.Field{ID: "unknown", Kind: "text"}},
			{Field: businesstemplate.Field{ID: "unusedRow", Kind: "text", TableID: "t1", Row: 2}},
		},
		images: map[string]bool{"image": true},
	}
	draft, err := input.parse(`{"values":[{"field_id":"project","value":"见{{页码:2}}"},
		{"field_id":"selection","selected":["适用"]},{"field_id":"license","image_id":"image"}],
		"unresolved":[{"field_id":"unknown","reason":"缺少原始材料"}]}`)
	if err != nil || len(draft.Values) != 3 || len(draft.Unresolved) != 1 || draft.Unresolved["unknown"] == "" {
		t.Fatalf("valid proposal did not remain reviewable: %+v %v", draft, err)
	}
	for _, reply := range []string{
		`{"values":[],"additional":"unknown property"}`,
		`{"values":null}`,
		`{"values":[]} trailing`,
		`{"values":[{"field_id":"foreign","value":"bad"}]}`,
		`{"values":[{"field_id":"project","value":"{{页码:99}}"}]}`,
		`{"values":[{"field_id":"project","value":"正常值","selected":["适用"]}]}`,
		`{"values":[{"field_id":"selection","selected":["第三项"]}]}`,
		`{"values":[{"field_id":"selection","selected":["适用","不适用"]}]}`,
		`{"values":[{"field_id":"license","image_id":"unowned"}]}`,
		`{"values":[{"field_id":"project","value":"同一字段"}],"unresolved":[{"field_id":"project","reason":"重复"}]}`,
	} {
		if _, err := input.parse(reply); !errors.Is(err, ErrBusinessAutoFillOutput) {
			t.Errorf("accepted invalid reply %q: %v", reply, err)
		}
	}
}
