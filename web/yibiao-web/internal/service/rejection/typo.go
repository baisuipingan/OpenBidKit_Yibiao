package rejection

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const typoExcerptRadius = 8

type typoPosition struct {
	Document string
	Offset   int
	Wrong    string
	Correct  string
}

func checkTypos(ctx context.Context, input CheckInput, model checkModel, budget int, progress checkProgress) ([]Finding, error) {
	prompt := buildTypoPrompt(input)
	seen := make(map[typoPosition]bool)
	if reviewSize(prompt) <= budget*3/4 {
		progress(35, "正在识别错别字并核对原文位置")
		findings, err := requestFindings(ctx, model, prompt)
		return verifyTypos(findings, input.BidDocuments, seen, nil), err
	}

	size := budget*3/4 - reviewSize(buildTypoPrompt(CheckInput{})) - 320
	if size < 128 {
		return nil, errors.New("当前模型的上下文长度不足以进行错别字检查")
	}
	parts := splitReviewParts(input.BidDocuments, size)
	var results []Finding
	for i, part := range parts {
		progress(12+78*i/len(parts), fmt.Sprintf("正在识别第 %d/%d 段错别字 · %s", i+1, len(parts), part.Document.FileName))
		// A short overlap lets the model see a word divided by a hard split.
		start := moveReviewRunes(part.Document.Content, part.Start, -24)
		end := moveReviewRunes(part.Document.Content, part.End, 24)
		part.Start, part.End = start, end
		fragment := BidDocument{FileName: part.Document.FileName, Content: part.Document.Content[start:end]}
		findings, err := requestFindings(ctx, model, buildTypoPrompt(CheckInput{BidDocuments: []BidDocument{fragment}}))
		if err != nil {
			return nil, err
		}
		results = append(results, verifyTypos(findings, []BidDocument{part.Document}, seen, &part)...)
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
