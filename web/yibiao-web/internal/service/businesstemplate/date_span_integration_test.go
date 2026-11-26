package businesstemplate

import (
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestBusinessTemplateFillsCompleteDatesWithOneField(t *testing.T) {
	binary := os.Getenv("OPENXML_BINARY")
	if binary == "" {
		t.Skip("requires C# OpenXmlHelper")
	}
	ctx := t.Context()
	client, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	const xml = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>投标函</w:t></w:r></w:p>
<w:p><w:r><w:t>签署日期：</w:t></w:r><w:r><w:rPr><w:b/></w:rPr><w:t>____</w:t></w:r><w:r><w:t>年__月</w:t></w:r><w:r><w:t>__日</w:t></w:r><w:r><w:rPr><w:i/></w:rPr><w:t>，以此为准。</w:t></w:r></w:p>
<w:p><w:r><w:t>签署日期：　　年　月　日。</w:t></w:r></w:p>
<w:p><w:r><w:t>附件核准日期：＿＿年__月＿＿日；流水号：____。</w:t></w:r></w:p>
<w:p><w:r><w:t>仅补月日：2026年__月__日。</w:t></w:r></w:p>
<w:p><w:r><w:t>跨页日期：____年__月</w:t><w:br w:type="page"/><w:t>__日。</w:t></w:r></w:p>
<w:p><w:sdt><w:sdtPr><w:lock w:val="sdtLocked"/><w:id w:val="72"/><w:tag w:val="example:approval"/><w:text/></w:sdtPr><w:sdtContent><w:r><w:t>审批号</w:t></w:r></w:sdtContent></w:sdt></w:p>
<w:sectPr/></w:body></w:document>`
	original := packageCellEditFixture(t, xml)
	source := filepath.Join(t.TempDir(), "招标原件.docx")
	if err := os.WriteFile(source, original, 0o600); err != nil {
		t.Fatal(err)
	}
	extracted, chapters, err := Extract(ctx, client, source, []Chapter{{ID: "letter", Title: "投标函", EndBlock: 7}})
	if err != nil {
		t.Fatal(err)
	}
	base, fields, err := Prepare(ctx, client, extracted, chapters)
	if err != nil {
		t.Fatal(err)
	}
	values := make(map[string]string)
	names := make(map[string]int)
	for _, field := range fields.Fields {
		names[field.Name]++
		switch field.Name {
		case "签署日期", "附件核准日期":
			values[field.ID] = "2026年11月27日"
		case "流水号":
			values[field.ID] = "ZW-9"
		}
	}
	if names["签署日期"] != 2 || names["附件核准日期"] != 1 || names["流水号"] != 1 || names["跨页日期"] != 0 || len(fields.Fields) != 9 {
		t.Fatalf("unexpected date or adjacent fields: %+v", fields.Fields)
	}
	filled, err := Fill(ctx, client, base, fields, values)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := Preview(ctx, client, filled, fields.Chapters[0])
	if err != nil {
		t.Fatal(err)
	}
	body := readDocumentXML(t, preview)
	if strings.Count(body, "2026年11月27日") != 3 || !strings.Contains(body, `<w:br w:type="page"`) ||
		!strings.Contains(body, `example:approval`) || !strings.Contains(body, `<w:id w:val="72"`) || !strings.Contains(body, `sdtLocked`) {
		t.Fatalf("date, page break, or native content control lost: %s", body)
	}
	for _, pattern := range []string{
		`<w:rPr><w:b\s*/>(?:<w:color[^>]*/>)?</w:rPr>\s*<w:t[^>]*>2026年11月27日</w:t>`,
		`<w:rPr><w:i\s*/></w:rPr>\s*<w:t[^>]*>，以此为准。</w:t>`,
		`2026年11月27日</w:t>.*流水号：.*ZW-9`,
	} {
		if !regexp.MustCompile(`(?s)` + pattern).MatchString(body) {
			t.Fatalf("adjacent text or run styles changed: %s", body)
		}
	}
	identities := regexp.MustCompile(`<w:tag w:val="yibiao:field:[^"]+"\s*/>`)
	if before, after := identities.FindAllString(readDocumentXML(t, base), -1), identities.FindAllString(body, -1); strings.Join(before, "\n") != strings.Join(after, "\n") {
		t.Fatalf("field identities changed between preparation and filling: %v -> %v", before, after)
	}
}
