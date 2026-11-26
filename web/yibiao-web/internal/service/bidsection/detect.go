// Package bidsection classifies tenders and constructs the working Markdown for a selected bid section.
package bidsection

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/patrick/yibiao-web/internal/service/textutil"
)

const (
	ModeSingle   = "single"
	ModeMultiple = "multiple"

	jevSegmentLimit = 200000
	detectQuestion  = "本次招标项目是否实际划分为两个或以上独立的投标范围？"
	detectCriteria  = "是：原文明确划分出至少两个可分别投标或分别评审、授标的标段、标包、采购包、包件或标的。\n否：本次只有一个或未划分独立投标范围。章节、采购明细、同一标段的重复提及，以及仅在通用条款或模板中提到多个标段，均不算实际划分。"
	detectPrompt    = detectQuestion + "\n" + detectCriteria + "\n只返回 JSON 对象，字段 has_multiple 必须为布尔值。"
)

// ProbabilityFunc returns the Jev probability that the state contains multiple bid sections.
type ProbabilityFunc func(ctx context.Context, state, instructions string) (float64, error)

// JSONFunc asks a text model to return a JSON object for the supplied messages.
type JSONFunc func(ctx context.Context, system, user string) (string, error)

// DetectMode returns multiple if any segment gives a positive classification.
// Sections Jev cannot classify are classified by the text model.
func DetectMode(ctx context.Context, markdown string, contextLimit int, probability ProbabilityFunc, text JSONFunc) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	markdown = normalizeNewlines(markdown)
	if strings.TrimSpace(markdown) == "" {
		return "", errors.New("请先上传招标文件，再识别投标范围")
	}

	textInputs := []string{markdown}
	var firstJevErr error
	if probability != nil {
		textInputs = nil
		for _, segment := range splitText(markdown, jevSegmentLimit) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			p, err := probability(ctx, segment, detectQuestion+"\n"+detectCriteria)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if err == nil && (math.IsNaN(p) || p < 0 || p > 1) {
				err = errors.New("Jev 返回了无效的标段判定概率")
			}
			if err != nil {
				if firstJevErr == nil {
					firstJevErr = err
				}
				textInputs = append(textInputs, segment)
				continue
			}
			if p >= 0.5 {
				return ModeMultiple, nil
			}
		}
	}
	if len(textInputs) == 0 {
		return ModeSingle, nil
	}
	if text == nil {
		if firstJevErr != nil {
			return "", firstJevErr
		}
		return "", errors.New("尚未配置标段识别文本模型")
	}

	budget := textBudget(contextLimit) - utf8.RuneCountInString(detectPrompt)
	if budget < 1 {
		return "", errors.New("文本模型上下文不足以识别标段")
	}
	var firstTextErr error
	for _, input := range textInputs {
		for _, segment := range splitText(input, budget) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			multiple, err := classifyText(ctx, segment, text)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if multiple {
				return ModeMultiple, nil
			}
			if err != nil && firstTextErr == nil {
				firstTextErr = err
			}
		}
	}
	if firstTextErr != nil {
		return "", firstTextErr
	}
	return ModeSingle, nil
}

func classifyText(ctx context.Context, segment string, text JSONFunc) (bool, error) {
	raw, err := text(ctx, detectPrompt, segment)
	if err != nil {
		return false, err
	}
	var answer struct {
		HasMultiple *bool `json:"has_multiple"`
	}
	if err := json.Unmarshal([]byte(textutil.StripCodeFence(raw)), &answer); err != nil || answer.HasMultiple == nil {
		return false, errors.New("标段识别结果的 has_multiple 必须为布尔值")
	}
	return *answer.HasMultiple, nil
}

// textBudget reserves room for model output and caps unusually large requests.
func textBudget(contextLimit int) int {
	if contextLimit <= 0 {
		contextLimit = 400000
	}
	return min(contextLimit, 200000) * 4 / 5
}
