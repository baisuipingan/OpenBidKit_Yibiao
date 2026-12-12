package businesstemplate

import (
	"strings"
	"testing"
)

func TestReadRuleTableFillsRequiresValuesForWritableCells(t *testing.T) {
	tables := []RuleTable{{ID: "T1", Kind: "list", Rows: []RuleTableRow{
		{Cells: []RuleTableCellSpec{{Column: 0, Text: "招标要求"}, {Column: 1, Text: "含税单价（元）"}, {Column: 2, Text: "响应"}}},
		{Cells: []RuleTableCellSpec{{Column: 0, Text: "采购限价 50 元"},
			{Column: 1, Rule: []string{"价款"}, fieldIDs: []string{"price"}},
			{Column: 2, Rule: []string{"响应"}, fieldIDs: []string{"response"}}}},
	}}}
	result := func(cells string) string {
		return `{"tables":[{"id":"T1","rows":[{"from":1},{"from":2,"cells":[` + cells + `]}]}]}`
	}
	for _, missing := range []string{
		`{"column":1,"value":"991元"}`,
		`{"column":1,"value":"991元"},{"column":2,"value":" "}`,
		`{"column":1,"value":"991元"},{"column":2,"value":"【待填写： 】"}`,
	} {
		if _, err := ReadRuleTableFills(result(missing), tables, nil); err == nil || !strings.Contains(err.Error(), "待填写") {
			t.Fatalf("expected a missing-value error for %s, got %v", missing, err)
		}
	}
	fills, err := ReadRuleTableFills(result(`{"column":1,"value":"991元"},{"column":2,"value":"【待填写：须由投标人确认验收流程】"}`), tables, nil)
	if err != nil {
		t.Fatal(err)
	}
	if header, row := fills[0].Rows[0], fills[0].Rows[1]; len(header.Cells) != 0 ||
		row.Cells[0].Value != manualRulePrice || row.Cells[1].Value != "【待填写：须由投标人确认验收流程】" {
		t.Fatalf("expected header to remain intact and quotation to be manual, got %+v", fills)
	}
}

func TestReadRuleTableFillsKeepsQuoteManualInGeneratedTable(t *testing.T) {
	specs := []RuleTable{{ID: "T1", Kind: "new", slot: "new-table"}}
	result := `{"tables":[{"id":"T1","columns":["采购限价","投标总报价"],"rows":[{"values":{"采购限价":"52元","投标总报价":"991元"}}]}]}`
	fills, err := ReadRuleTableFills(result, specs, nil)
	if err != nil {
		t.Fatal(err)
	}
	values := fills[0].Rows[0].Values
	if values[0] != "52元" || values[1] != manualRulePrice {
		t.Fatalf("expected the tender's fixed limit and a manual quotation, got %+v", values)
	}
}
