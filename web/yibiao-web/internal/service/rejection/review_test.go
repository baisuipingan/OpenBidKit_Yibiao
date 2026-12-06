package rejection

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

func TestReviewTyposBoundsLongDocumentPrompts(t *testing.T) {
	const line = "按规定检查设备，并提交巡查记录。\n"
	doc := BidDocument{FileName: "投标.docx", Content: "负责维扩设备。\n" + strings.Repeat(line, 3000) + "完成设倍核验。"}
	input := CheckInput{BidDocuments: []BidDocument{doc}}
	var requests, active, peak atomic.Int32
	started := make(chan struct{})
	model := func(ctx context.Context, prompt string) (string, error) {
		request := requests.Add(1)
		count := active.Add(1)
		defer active.Add(-1)
		for previous := peak.Load(); count > previous && !peak.CompareAndSwap(previous, count); previous = peak.Load() {
		}
		if request == 1 {
			select {
			case <-started:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		} else if request == 2 {
			close(started)
		}
		if reviewSize(prompt) > 8000 || !utf8.ValidString(prompt) {
			return "", fmt.Errorf("invalid or oversized proofreading prompt")
		}
		switch {
		case strings.Contains(prompt, "负责维扩设备。"):
			return `[{"wrongText":"维扩","correctText":"维护"}]`, nil
		case strings.Contains(prompt, "完成设倍核验。"):
			return `[{"wrongText":"设倍","correctText":"设备"}]`, nil
		default:
			return "[]", nil
		}
	}
	findings, err := checkTypos(t.Context(), input, model, 120000, 2, func(int, string) {})
	if err != nil || requests.Load() < 4 || peak.Load() != 2 || len(findings) != 2 {
		t.Fatalf("requests = %d, peak = %d, findings = %+v, error = %v", requests.Load(), peak.Load(), findings, err)
	}
	if findings[0].LocationHint != "原文第 1 行附近" || findings[1].LocationHint != "原文第 3002 行附近" {
		t.Fatalf("incorrect original document locations: %+v", findings)
	}
}

func TestReviewTyposRecoversFromInterruptedModelStream(t *testing.T) {
	type completionRequest struct {
		Stream   bool            `json:"stream"`
		Messages json.RawMessage `json:"messages"`
	}
	requests := make(chan completionRequest, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request completionRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode model request: %v", err)
			return
		}
		select {
		case requests <- request:
		default:
			t.Error("unexpected extra model request")
		}
		if request.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Length", "1048576")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"[\"}}]}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		const result = `[{"bidFileName":"投标.docx","wrongText":"维扩","correctText":"维护"},{"bidFileName":"投标.docx","wrongText":"幻觉","correctText":"检查"}]`
		if err := json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": result}}},
		}); err != nil {
			t.Errorf("write model reply: %v", err)
		}
	}))
	defer server.Close()

	service := &Service{complete: new(agent.Service).RunTextTask}
	opts := RunOptions{
		Provider: agent.Provider{BaseURL: server.URL, APIKey: "fixture-key", Model: "fixture"},
		Model:    agent.ModelConfig{RequestMode: "stream"},
	}
	input := CheckInput{BidDocuments: []BidDocument{{FileName: "投标.docx", Content: "巡检要求\n维扩设备。"}}}
	findings, err := service.checkDocuments(t.Context(), opts, input, KindTypo, func(int, string) {})
	if err != nil || len(findings) != 1 || findings[0].WrongText != "维扩" ||
		findings[0].CorrectText != "维护" || findings[0].LocationHint != "原文第 2 行附近" {
		t.Fatalf("findings = %+v, error = %v", findings, err)
	}
	if len(requests) != 2 {
		t.Fatalf("expected stream and one normal request, got %d", len(requests))
	}
	stream, fallback := <-requests, <-requests
	if !stream.Stream || fallback.Stream || !bytes.Equal(stream.Messages, fallback.Messages) {
		t.Fatal("fallback should repeat the current check with an unchanged prompt")
	}
}
