package agent

import "testing"

func TestQuestionOptionsWithOptionalCustomInput(t *testing.T) {
	labels := []string{"接受当前结果", "允许 Agent 自行调整"}
	options, recommended := QuestionOptions(labels, labels[0], "自定义需求")
	if len(options) != 3 || recommended != labels[0] || options[2]["id"] != "custom" ||
		options[2]["label"] != "自定义需求" || options[2]["custom"] != true {
		t.Fatalf("unexpected structured question: %v, %q", options, recommended)
	}
	legacy, recommended := QuestionOptions(labels, labels[1], "")
	if len(legacy) != 2 || recommended != labels[1] || legacy[1]["custom"] != false {
		t.Fatalf("unexpected legacy question: %v, %q", legacy, recommended)
	}
	freeText, _ := QuestionOptions(nil, "", "")
	if len(freeText) != 1 || freeText[0]["custom"] != true {
		t.Fatalf("unexpected free-text question: %v", freeText)
	}
}
