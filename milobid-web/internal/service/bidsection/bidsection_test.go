package bidsection

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestDetectModeUsesPositiveJevResult(t *testing.T) {
	const markdown = "本项目分为一标段和二标段。"
	probability := func(_ context.Context, state, instructions string) (float64, error) {
		if !strings.Contains(state, markdown) || !strings.Contains(instructions, "独立") {
			t.Fatalf("unexpected Jev inputs: %q, %q", state, instructions)
		}
		return 0.5, nil
	}
	text := func(context.Context, string, string) (string, error) {
		t.Fatal("text callback called after a positive Jev result")
		return "", nil
	}
	mode, err := DetectMode(context.Background(), markdown, 2048, probability, text)
	if err != nil || mode != "multiple" {
		t.Fatalf("DetectMode() = %q, %v; want multiple", mode, err)
	}
}

func TestDetectModeFallsBackWhenJevFails(t *testing.T) {
	const markdown = "本项目只有一个投标范围。"
	probability := func(context.Context, string, string) (float64, error) {
		return 0, errors.New("Jev fixture unavailable")
	}
	calls := 0
	text := func(_ context.Context, system, user string) (string, error) {
		calls++
		if !strings.Contains(system, "has_multiple") || !strings.Contains(user, markdown) {
			t.Fatalf("unexpected text inputs: %q, %q", system, user)
		}
		return "{\"has_multiple\":false}", nil
	}
	mode, err := DetectMode(context.Background(), markdown, 2048, probability, text)
	if err != nil || mode != "single" || calls != 1 {
		t.Fatalf("DetectMode() = %q, %v after %d text calls; want single after one text call", mode, err, calls)
	}
}

func TestDetectModeReadsLaterTextChunks(t *testing.T) {
	const conclusion = "本次确有两个独立标段"
	markdown := strings.Repeat("通用规定。\n", 500) + conclusion
	calls := 0
	text := func(_ context.Context, _, user string) (string, error) {
		calls++
		if strings.Contains(user, conclusion) {
			return "{\"has_multiple\":true}", nil
		}
		return "{\"has_multiple\":false}", nil
	}
	mode, err := DetectMode(context.Background(), markdown, 2048, nil, text)
	if err != nil || mode != "multiple" || calls < 2 {
		t.Fatalf("DetectMode() = %q, %v after %d text calls; want multiple after reading later chunks", mode, err, calls)
	}
}

func TestDetectModeRejectsMissingOrInvalidBoolean(t *testing.T) {
	for _, response := range []string{"{}", "{\"has_multiple\":null}", "{\"has_multiple\":\"true\"}"} {
		t.Run(response, func(t *testing.T) {
			text := func(context.Context, string, string) (string, error) { return response, nil }
			_, err := DetectMode(context.Background(), "招标文件正文。", 2048, nil, text)
			if err == nil {
				t.Fatalf("DetectMode() accepted %s", response)
			}
		})
	}
}

func TestDetectModeStopsAfterContextIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	probability := func(ctx context.Context, _, _ string) (float64, error) {
		cancel()
		return 0, ctx.Err()
	}
	text := func(context.Context, string, string) (string, error) {
		t.Fatal("text callback called after cancellation")
		return "", nil
	}
	_, err := DetectMode(ctx, "招标文件正文。", 2048, probability, text)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("DetectMode() error = %v; want context.Canceled", err)
	}
}

func TestExtractPreservesAbsoluteLineNumbersAndValidatesChunkRanges(t *testing.T) {
	longLine := strings.Repeat("😀招标", 1200)
	markdown := strings.Join([]string{"通用条款", "第一标段：设备", longLine, "一标段：服务", "二标段：工程"}, "\r\n")
	lineFragments := regexp.MustCompile("(?m)^L0*3\\[(\\d+)/\\d+\\] \\| (.*)$")
	fragments := map[int]string{}
	callback := func(_ context.Context, _, prompt string) (string, error) {
		if strings.ContainsRune(prompt, '\r') {
			t.Fatal("extraction prompt contains CR after line numbering")
		}
		for _, match := range lineFragments.FindAllStringSubmatch(prompt, -1) {
			index, err := strconv.Atoi(match[1])
			if err != nil {
				t.Fatal(err)
			}
			fragments[index] = match[2]
		}
		sections := []Section{}
		if strings.Contains(prompt, "L000002 | 第一标段：设备") {
			sections = append(sections, Section{Unit: "标段", Title: "第一标段", IncludeRanges: []LineRange{{StartLine: 2, EndLine: 2}}})
		}
		if strings.Contains(prompt, "L000004 | 一标段：服务") {
			sections = append(sections, Section{Unit: "标段", Title: "一 标段", IncludeRanges: []LineRange{{StartLine: 4, EndLine: 4}}})
		}
		if strings.Contains(prompt, "L000005 | 二标段：工程") {
			if strings.Contains(prompt, "L000001 | 通用条款") {
				t.Fatal("the last extraction chunk unexpectedly includes the start of the document")
			}
			sections = append(sections,
				Section{Unit: "标段", Title: "二标段", IncludeRanges: []LineRange{{StartLine: 5, EndLine: 5}}},
				Section{Unit: "标段", Title: "越界标段", IncludeRanges: []LineRange{{StartLine: 1, EndLine: 1}, {StartLine: 5, EndLine: 6}}},
			)
		}
		raw, err := json.Marshal(struct {
			Sections []Section `json:"sections"`
		}{Sections: sections})
		return string(raw), err
	}

	sections, err := Extract(context.Background(), markdown, 2048, callback)
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 2 {
		t.Fatalf("extracted sections = %#v; want two merged sections", sections)
	}
	wantFirst := []LineRange{{StartLine: 2, EndLine: 2}, {StartLine: 4, EndLine: 4}}
	wantSecond := []LineRange{{StartLine: 5, EndLine: 5}}
	if !slices.Equal(sections[0].IncludeRanges, wantFirst) || !slices.Equal(sections[1].IncludeRanges, wantSecond) {
		t.Fatalf("unexpected ranges after merge: %#v, %#v", sections[0].IncludeRanges, sections[1].IncludeRanges)
	}
	if len(fragments) < 2 {
		t.Fatalf("expected repeated physical line 3 across long-line fragments, got %d fragments", len(fragments))
	}
	var reconstructed strings.Builder
	for index := 1; index <= len(fragments); index++ {
		reconstructed.WriteString(fragments[index])
	}
	if reconstructed.String() != longLine {
		t.Fatal("long-line fragments do not reconstruct the original Unicode text")
	}
}

func TestExtractRetriesInvalidJSONFormat(t *testing.T) {
	const markdown = "一标段：设备\n二标段：工程"
	const valid = `{"sections":[{"title":"一标段","includeRanges":[{"startLine":1,"endLine":1}]},{"title":"二标段","includeRanges":[{"startLine":2,"endLine":2}]}]}`
	for _, retry := range []struct {
		name, response string
		wantError      bool
	}{
		{name: "recovers", response: valid},
		{name: "rejects malformed retry", response: `{"sections":null}`, wantError: true},
	} {
		t.Run(retry.name, func(t *testing.T) {
			calls := 0
			var originalPrompt string
			callback := func(_ context.Context, system, prompt string) (string, error) {
				calls++
				if calls == 1 {
					originalPrompt = prompt
					return `{"sections":{}}`, nil
				}
				if system != extractionRetrySystem || prompt != originalPrompt {
					t.Fatal("retry should request the format again for the same chunk")
				}
				return retry.response, nil
			}
			sections, err := Extract(context.Background(), markdown, 4096, callback)
			if calls != 2 || (err != nil) != retry.wantError || (!retry.wantError && len(sections) != 2) {
				t.Fatalf("Extract() after %d calls = %#v, %v", calls, sections, err)
			}
		})
	}
}

func TestExtractRequiresTwoSectionsAfterValidation(t *testing.T) {
	callback := func(context.Context, string, string) (string, error) {
		return "{\"sections\":[{\"title\":\"第一标段\",\"includeRanges\":[{\"startLine\":1,\"endLine\":1}]},{\"title\":\"二标段\",\"includeRanges\":[{\"startLine\":0,\"endLine\":1}]}]}", nil
	}
	sections, err := Extract(context.Background(), "第一标段\n二标段", 2048, callback)
	if err == nil {
		t.Fatalf("Extract() returned %#v after rejecting the second range; want an error", sections)
	}
}

func TestScopeMarkdownKeepsGeneralAndSharedLines(t *testing.T) {
	markdown := "  招标概述\r\n\r\n第一标段专属\r\n两标段共同要求\r\n第二标段专属\r\n\r\n通用附件  \r\n"
	sections := []Section{
		{ID: "section-1", Title: "第一标段", IncludeRanges: []LineRange{{StartLine: 3, EndLine: 4}}},
		{ID: "section-2", Title: "第二标段", IncludeRanges: []LineRange{{StartLine: 4, EndLine: 5}}},
	}
	scoped, err := ScopeMarkdown(markdown, sections, "section-1")
	if err != nil {
		t.Fatal(err)
	}
	want := "  招标概述\n\n第一标段专属\n两标段共同要求\n\n通用附件  \n"
	if scoped != want {
		t.Fatalf("ScopeMarkdown() = %q; want %q", scoped, want)
	}
}

func TestScopeMarkdownRejectsInvalidSelectionOrRanges(t *testing.T) {
	first := Section{ID: "section-1", Title: "第一标段", IncludeRanges: []LineRange{{StartLine: 2, EndLine: 2}}}
	second := Section{ID: "section-2", Title: "第二标段", IncludeRanges: []LineRange{{StartLine: 3, EndLine: 3}}}
	for _, test := range []struct {
		name     string
		sections []Section
		selected string
	}{
		{name: "missing selection", sections: []Section{first, second}, selected: "unknown"},
		{name: "duplicate IDs", sections: []Section{first, first, second}, selected: first.ID},
		{
			name:     "missing selected range",
			sections: []Section{{ID: first.ID, Title: first.Title}, second},
			selected: first.ID,
		},
		{
			name: "bad range on another section",
			sections: []Section{
				first, {ID: second.ID, Title: second.Title, IncludeRanges: []LineRange{{StartLine: 3, EndLine: 4}}},
			},
			selected: first.ID,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if scoped, err := ScopeMarkdown("前言\n第一标段\n第二标段", test.sections, test.selected); err == nil {
				t.Fatalf("ScopeMarkdown() = %q after invalid input; want an error", scoped)
			}
		})
	}
}

func TestSourceLineMasksFollowMergedMarkdownRanges(t *testing.T) {
	parts := []string{"共同条款", "一标段\n商务模板甲", "二标段\n商务模板乙", "同份文件\n一标段追加条款\n二标段追加条款"}
	lots := []Section{
		{ID: "alpha", IncludeRanges: []LineRange{{StartLine: 3, EndLine: 4}, {StartLine: 10, EndLine: 10}}},
		{ID: "beta", IncludeRanges: []LineRange{{StartLine: 6, EndLine: 7}, {StartLine: 11, EndLine: 11}}},
	}
	got, err := SourceLineMasks(parts, lots, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	want := [][]bool{{true}, {true, true}, {false, false}, {true, true, false}}
	if !slices.EqualFunc(got, want, slices.Equal[[]bool]) {
		t.Fatalf("selected source eligibility = %v, want %v", got, want)
	}
}
