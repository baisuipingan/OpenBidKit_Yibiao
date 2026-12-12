package rejection

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"
)

const typoExcerptRadius = 8

type typoPosition struct {
	Document string
	Offset   int
	Wrong    string
	Correct  string
}

func checkTypos(ctx context.Context, input CheckInput, model checkModel, budget, concurrency int, progress checkProgress) ([]Finding, error) {
	// Keep proofreading requests short even when the model has a large context window.
	const maxPromptSize = 8000
	promptLimit := min(budget*3/4, maxPromptSize)
	prompt := buildTypoPrompt(input)
	seen := make(map[typoPosition]bool)
	if reviewSize(prompt) <= promptLimit {
		progress(35, "正在识别错别字并核对原文位置")
		findings, err := requestFindings(ctx, model, prompt)
		return verifyTypos(findings, input.BidDocuments, seen, nil), err
	}

	size := promptLimit - reviewSize(buildTypoPrompt(CheckInput{})) - 320
	if size < 128 {
		return nil, errors.New("当前模型的上下文长度不足以进行错别字检查")
	}
	parts := splitReviewParts(input.BidDocuments, size)
	g, checkCtx := errgroup.WithContext(ctx)
	g.SetLimit(max(1, min(3, concurrency)))
	var completed atomic.Int32
	partFindings := make([][]Finding, len(parts))
	for i := range parts {
		// A short overlap lets the model see a word divided by a hard split.
		part := &parts[i]
		part.Start = moveReviewRunes(part.Document.Content, part.Start, -24)
		part.End = moveReviewRunes(part.Document.Content, part.End, 24)
		g.Go(func() error {
			if err := checkCtx.Err(); err != nil {
				return err
			}
			fragment := BidDocument{FileName: part.Document.FileName, Content: part.Document.Content[part.Start:part.End]}
			findings, err := requestFindings(checkCtx, model, buildTypoPrompt(CheckInput{BidDocuments: []BidDocument{fragment}}))
			if err != nil {
				return fmt.Errorf("第 %d/%d 段错别字检查失败：%w", i+1, len(parts), err)
			}
			partFindings[i] = findings
			completed.Add(1)
			return nil
		})
		if checkCtx.Err() != nil {
			break
		}
		done := int(completed.Load())
		progress(12+78*done/len(parts), fmt.Sprintf("已核对 %d/%d 段错别字", done, len(parts)))
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	progress(90, fmt.Sprintf("已核对 %d/%d 段错别字", len(parts), len(parts)))
	var results []Finding
	for i, part := range parts {
		results = append(results, verifyTypos(partFindings[i], []BidDocument{part.Document}, seen, &part)...)
	}
	return results, nil
}

func verifyTypos(findings []Finding, documents []BidDocument, seen map[typoPosition]bool, fragment *reviewPart) []Finding {
	byFile := make(map[string]string, len(documents))
	for _, doc := range documents {
		byFile[doc.FileName] = doc.Content
	}
	result := make([]Finding, 0, len(findings))
	for _, finding := range findings {
		name := strings.TrimSpace(finding.BidFileName)
		if name == "" && len(documents) == 1 {
			name = documents[0].FileName
		}
		text, known := byFile[name]
		wrong, correct := strings.TrimSpace(finding.WrongText), strings.TrimSpace(finding.CorrectText)
		if !known || wrong == "" || correct == "" || wrong == correct || utf8.RuneCountInString(wrong) > 60 || utf8.RuneCountInString(correct) > 60 {
			continue
		}
		start, end := 0, len(text)
		if fragment != nil {
			start, end = fragment.Start, fragment.End
		}
		offset := findTypo(text[start:end], wrong, strings.TrimSpace(finding.OriginalExcerpt))
		if offset < 0 {
			continue
		}
		offset += start
		key := typoPosition{Document: name, Offset: offset, Wrong: wrong, Correct: correct}
		if seen[key] {
			continue
		}
		seen[key] = true
		finding.BidFileName, finding.WrongText, finding.CorrectText = name, wrong, correct
		finding.OriginalExcerpt = strings.TrimSpace(text[moveReviewRunes(text, offset, -typoExcerptRadius):moveReviewRunes(text, offset+len(wrong), typoExcerptRadius)])
		finding.BidEvidence, finding.Summary = "", ""
		finding.LocationHint = fmt.Sprintf("原文第 %d 行附近", 1+strings.Count(text[:offset], "\n")+strings.Count(text[:offset], "\r")-strings.Count(text[:offset], "\r\n"))
		result = append(result, finding)
	}
	return result
}

func findTypo(source, wrong, excerpt string) int {
	if excerpt != "" {
		if position := strings.Index(source, excerpt); position >= 0 {
			if within := strings.Index(excerpt, wrong); within >= 0 {
				return position + within
			}
		}
	}
	return strings.Index(source, wrong)
}

func moveReviewRunes(text string, offset, delta int) int {
	for delta < 0 && offset > 0 {
		_, width := utf8.DecodeLastRuneInString(text[:offset])
		offset -= width
		delta++
	}
	for delta > 0 && offset < len(text) {
		_, width := utf8.DecodeRuneInString(text[offset:])
		offset += width
		delta--
	}
	return offset
}
