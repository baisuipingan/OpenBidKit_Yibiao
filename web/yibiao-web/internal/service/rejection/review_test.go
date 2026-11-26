package rejection

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/patrick/yibiao-web/internal/service/agent"
)

func TestReviewShortBidRunsThreeRoundsAndRepairsJSON(t *testing.T) {
	var prompts []string
	service := &Service{complete: func(_ context.Context, request agent.TextTaskSpec) (*agent.TextTaskResult, error) {
		prompts = append(prompts, request.Prompt)
		answers := []string{"核对交付时间", "工期不符，承诺九十天", "结果无效", `[{"bidFileName":"投标.docx","title":"工期超限","bidEvidence":"承诺九十天"},{"bidFileName":"另一投标.docx","title":"不存在的文件"}]`}
		return &agent.TextTaskResult{Text: answers[len(prompts)-1]}, nil
	}}
	input := CheckInput{InvalidItems: "不超过六十天", BidDocuments: []BidDocument{{FileName: "投标.docx", Content: "承诺九十天"}}}
	var stages []string
	findings, err := service.checkDocuments(t.Context(), RunOptions{}, input, KindRejection, func(_ int, msg string) { stages = append(stages, msg) })
	if err != nil || len(findings) != 1 || findings[0].Title != "工期超限" {
		t.Fatalf("findings = %+v, error = %v", findings, err)
	}
	if len(stages) != 3 || len(prompts) != 4 || !strings.Contains(prompts[1], "核对交付时间") ||
		!strings.Contains(prompts[2], "工期不符，承诺九十天") || !strings.Contains(prompts[3], "上次返回的格式无效") {
		t.Fatalf("review did not carry evidence forward and retry: %v", stages)
	}
}

func TestReviewLongBidRetainsCrossDocumentEvidence(t *testing.T) {
	const budget = 2100
	const first, second = "工期九十天", "工期一百二十天"
	input := CheckInput{BidDocuments: []BidDocument{
		{FileName: "技术.docx", Content: first + "\n" + strings.Repeat("技术方案需完整响应。\n", 125)},
		{FileName: "商务.docx", Content: strings.Repeat("商务承诺按要求交付。\n", 125) + second},
	}}
	var verified int
	model := func(_ context.Context, prompt string) (string, error) {
		if !utf8.ValidString(prompt) || reviewSize(prompt) > budget {
			return "", fmt.Errorf("request exceeds budget or splits a Unicode character")
		}
		if strings.HasPrefix(prompt, evidenceExtraction) {
			verified++
			items := []reviewEvidence{{Topic: "工期", Quote: "模型伪造的引文"}}
			source := strings.SplitN(prompt, "\n\n", 2)[1]
			for _, fact := range []string{first, second} {
				if strings.Contains(source, fact) {
					items = append(items, reviewEvidence{Topic: "工期", Quote: fact})
				}
			}
			raw, _ := json.Marshal(items)
			return string(raw), nil
		}
		if !strings.Contains(prompt, first) || !strings.Contains(prompt, second) || strings.Contains(prompt, "模型伪造的引文") {
			return "", fmt.Errorf("verified evidence is incomplete")
		}
		return `[{"bidFileName":"技术.docx","title":"工期矛盾","originalExcerpt":"工期九十天；工期一百二十天","reason":"承诺不一致"}]`, nil
	}
	findings, err := checkLogic(t.Context(), input, model, budget, func(int, string) {})
	if err != nil || verified <= 2 || len(findings) != 1 || findings[0].Title != "工期矛盾" {
		t.Fatalf("reviewed parts = %d, findings = %+v, error = %v", verified, findings, err)
	}
}

func TestReviewTyposRequiresSourceAndLocatesRepeatedText(t *testing.T) {
	doc := BidDocument{FileName: "甲.docx", Content: "😀首处维扩完成。\r\n随后再次维扩设备。"}
	part := reviewPart{Document: doc, Start: strings.Index(doc.Content, "随后"), End: len(doc.Content)}
	seen := make(map[typoPosition]bool)
	rows := []Finding{
		{BidFileName: doc.FileName, WrongText: "维扩", CorrectText: "维护", OriginalExcerpt: "随后再次维扩设备。", LocationHint: "模型的位置"},
		{BidFileName: doc.FileName, WrongText: "幻觉", CorrectText: "原文"},
		{BidFileName: "乙.docx", WrongText: "维扩", CorrectText: "维护"},
	}
	found := verifyTypos(rows, []BidDocument{doc}, seen, &part)
	if len(found) != 1 || found[0].LocationHint != "原文第 2 行附近" || !strings.Contains(found[0].OriginalExcerpt, "再次维扩设备") ||
		!utf8.ValidString(found[0].OriginalExcerpt) {
		t.Fatalf("incorrect typo source: %+v", found)
	}
	if replay := verifyTypos(rows, []BidDocument{doc}, seen, &part); len(replay) != 0 {
		t.Fatalf("overlap duplicated the typo: %+v", replay)
	}
}
