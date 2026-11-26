package content

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/textutil"
)

type BodyFormat string

const (
	BodyFormatMarkdown BodyFormat = "markdown"
	BodyFormatHTML     BodyFormat = "restricted-html-v1"
)

func (f BodyFormat) extension() string {
	if f == BodyFormatHTML {
		return ".html"
	}
	return ".md"
}

// SectionBodyFormat returns the declared or inferred format of a saved workspace.
func (m Manifest) SectionBodyFormat() BodyFormat {
	return m.sectionBodyFormat(BodyFormatMarkdown)
}

func (m Manifest) sectionBodyFormat(fallback BodyFormat) BodyFormat {
	if m.BodyFormat != "" {
		return m.BodyFormat
	}
	for _, section := range m.Generated {
		if strings.EqualFold(filepath.Ext(section.File), ".html") {
			return BodyFormatHTML
		}
	}
	return fallback
}

type NormalizedSectionBody struct {
	Content string
	Text    string
	Words   int
}

// NormalizeSectionBody prepares raw workspace text for persistence.
func NormalizeSectionBody(format BodyFormat, source string) (NormalizedSectionBody, error) {
	switch format {
	case "", BodyFormatMarkdown:
		return NormalizedSectionBody{Content: source, Text: source, Words: textutil.CountReadableWords(source)}, nil
	case BodyFormatHTML:
		body, err := openxml.ParseRestrictedBody(source)
		if err != nil {
			return NormalizedSectionBody{}, err
		}
		return NormalizedSectionBody{
			Content: openxml.RestrictedBodyPrefix + body.HTML,
			Text:    body.Text,
			Words:   textutil.CountReadableWords(body.Text),
		}, nil
	default:
		return NormalizedSectionBody{}, fmt.Errorf("正文格式不受支持：%s", format)
	}
}

// SectionPreview keeps complete fragments intact and uses readable text for long snippets.
func SectionPreview(full, plain string) string {
	if utf8.RuneCountInString(full) <= 4000 {
		return full
	}
	if plain == "" && !strings.HasPrefix(full, openxml.RestrictedBodyPrefix) {
		plain = full
	}
	runes := []rune(plain)
	if len(runes) > 4000 {
		runes = runes[:4000]
	}
	return string(runes)
}
