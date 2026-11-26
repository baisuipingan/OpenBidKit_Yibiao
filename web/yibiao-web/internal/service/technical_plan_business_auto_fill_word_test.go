package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/service/agent/outline"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestBusinessAutoFillWritesGroupedRowsAndCredentialImage(t *testing.T) {
	dsn, binary := os.Getenv("YIBIAO_CONTENT_TEST_DATABASE_URL"), os.Getenv("OPENXML_BINARY")
	if dsn == "" || binary == "" {
		t.Skip("requires disposable PostgreSQL and OpenXmlHelper")
	}
	ctx := t.Context()
	if err := db.Migrate(ctx, config.DBConfig{URL: dsn}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	files, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, files, logger)
	plan := NewTechnicalPlanService(pool, assets, logger)
	word, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer word.Close()

	var tenant, project string
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug,name) VALUES ($1,'grouped business fields') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM tenants WHERE id=$1", tenant)
	if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id,name) VALUES ($1,'grouped business fields') RETURNING id", tenant).Scan(&project); err != nil {
		t.Fatal(err)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 38, 24))); err != nil {
		t.Fatal(err)
	}
	credential, err := assets.Put(ctx, artifact.PutRequest{
		Scope: storage.Scope{TenantID: tenant}, Name: "fixture-license.png", Kind: artifact.KindCredential,
		MimeType: "image/png", Content: bytes.NewReader(picture.Bytes()), Source: "upload",
	})
	if err != nil {
		t.Fatal(err)
	}
	var imageID string
	if err := pool.QueryRow(ctx, `
INSERT INTO credential_items(tenant_id,kind,data) VALUES ($1,'image',jsonb_build_object(
'assetId',$2::text,'ownerType','profile','ownerId','1','fieldKey','businessLicense','originalName','验收营业执照.png'))
RETURNING id`, tenant, credential.ID).Scan(&imageID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO credential_items(tenant_id,kind,data) VALUES
($1,'employee','{"name":"合成甲","professionalTitle":"测试工程师"}'),
($1,'employee','{"name":"合成乙","professionalTitle":"测试审核员"}')`, tenant); err != nil {
		t.Fatal(err)
	}

	source := filepath.Join(t.TempDir(), "人员与资信验收.docx")
	if err := os.WriteFile(source, businessAutoFillFixture(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.ImportTender(ctx, tenant, project, "", []string{source}); err != nil {
		t.Fatal(err)
	}
	autoChapter, manualChapter := uuid.NewString(), uuid.NewString()
	if err := plan.SaveOutline(ctx, tenant, project, []*outline.Node{
		{ID: autoChapter, Title: "人员及资格", ContentMode: "template-fill"},
		{ID: manualChapter, Title: "人工填写", ContentMode: "manual-fill"},
	}, "合成工作台", "验收专用"); err != nil {
		t.Fatal(err)
	}
	load := func() *PlanState {
		state, err := plan.LoadState(ctx, tenant, project)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	materials, err := plan.ListTenderWordBlocks(ctx, word, tenant, project, load())
	if err != nil || len(materials) != 1 {
		t.Fatalf("read tender block ranges: %v", err)
	}
	sourceRange := businesstemplate.SourceRange{SourceID: materials[0].SourceID, ContentHash: materials[0].ContentHash, StartBlock: 0, EndBlock: 5}
	manualRange := sourceRange
	manualRange.StartBlock, manualRange.EndBlock = 5, 7
	ranges, err := json.Marshal(map[string]any{"word_sources": map[string]businesstemplate.SourceRange{autoChapter: sourceRange, manualChapter: manualRange}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE technical_plan_meta SET extra=jsonb_set(extra,'{appliedOutline}',$3::jsonb) WHERE tenant_id=$1 AND project_id=$2", tenant, project, ranges); err != nil {
		t.Fatal(err)
	}
	if err := plan.ExtractBusinessTemplate(ctx, word, tenant, project, "", nil); err != nil {
		t.Fatal(err)
	}
	task := BusinessContentReview{TaskID: uuid.NewString(), BaseID: load().BusinessTemplateBaseID, Only: true, Status: "filling"}
	if err := plan.PersistContentGenerationStart(ctx, tenant, project, task.TaskID, nil, task); err != nil {
		t.Fatal(err)
	}
	prompt, err := plan.BusinessAutoFillInput(ctx, tenant, project, task.TaskID)
	if err != nil || !prompt.HasUnits {
		t.Fatalf("read business material: %+v %v", prompt, err)
	}
	for _, content := range []string{"合成甲", "合成乙", "验收营业执照.png", "人员及资格"} {
		if !strings.Contains(prompt.Prompt, content) {
			t.Fatalf("model material lacks %q", content)
		}
	}
	marshal := make([]map[string]any, 0, 4)
	var nameID, attachmentID string
	for _, unit := range prompt.units {
		field := unit.Field
		switch {
		case field.Kind == "attachment":
			attachmentID = field.ID
			marshal = append(marshal, map[string]any{"field_id": field.ID, "image_id": imageID})
		case field.Name == "项目名称":
			if len(unit.IDs) != 2 {
				t.Fatalf("two same-name positions in the automatic section should share one field, got %+v", unit)
			}
			nameID = field.ID
			marshal = append(marshal, map[string]any{"field_id": field.ID, "value": "合成工作台"})
		case field.Name == "姓名" && (field.Row == 2 || field.Row == 3):
			names := map[int]string{2: "合成甲", 3: "合成乙"}
			marshal = append(marshal, map[string]any{"field_id": field.ID, "value": names[field.Row]})
		default:
			t.Fatalf("unexpected auto-fill field: %+v", field)
		}
	}
	if len(marshal) != 4 || attachmentID == "" || nameID == "" {
		t.Fatalf("expected one grouped name, two rows and an attachment: %+v", prompt.units)
	}
	result, err := json.Marshal(map[string]any{"values": marshal})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.CommitBusinessAutoFill(ctx, tenant, project, task.TaskID, prompt, string(result)); err != nil {
		t.Fatal(err)
	}
	review, err := plan.BusinessFillReview(ctx, tenant, project)
	if err != nil {
		t.Fatal(err)
	}
	var confirmed []BusinessReviewValue
	for _, unit := range review["units"].([]map[string]any) {
		key := unit["key"].(string)
		value := unit["value"].(string)
		image := unit["image_id"].(string)
		if unit["fill_by"] == "manual" && unit["name"] == "项目名称" && (key == nameID || value != "") {
			t.Fatalf("manual-only same-name field was accidentally prefilled: %+v", unit)
		}
		if value != "" || image != "" {
			confirmed = append(confirmed, BusinessReviewValue{Key: key, Value: value, ImageID: image})
		}
	}
	if len(confirmed) != 4 {
		t.Fatalf("unexpected confirmed form: %+v", confirmed)
	}
	if err := plan.ConfirmBusinessTemplateReview(ctx, word, tenant, project, "", task, confirmed); err != nil {
		t.Fatal(err)
	}
	export, err := plan.BusinessTemplateForExport(ctx, tenant, project, load())
	if err != nil {
		t.Fatal(err)
	}
	document, err := plan.readBusinessTemplateDoc(ctx, storage.Scope{TenantID: tenant, ProjectID: project}, export.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	verifyBusinessAutoFillWord(t, document, picture.Bytes())
}

func businessAutoFillFixture(t *testing.T) []byte {
	t.Helper()
	paragraph := func(value string) string { return "<w:p><w:r><w:t>" + value + "</w:t></w:r></w:p>" }
	headers := "<w:tr><w:trPr><w:tblHeader/></w:trPr><w:tc>" + paragraph("序号") + "</w:tc><w:tc>" + paragraph("姓名") + "</w:tc></w:tr>"
	row := func(index int) string {
		return fmt.Sprintf("<w:tr><w:tc>%s</w:tc><w:tc><w:p/></w:tc></w:tr>", paragraph(fmt.Sprint(index)))
	}
	table := `<w:tbl><w:tblGrid><w:gridCol w:w="2500"/><w:gridCol w:w="4000"/></w:tblGrid>` + headers + row(1) + row(2) + "</w:tbl>"
	return wordOutlineFixtureDocument(t, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`+
		paragraph("人员及资格")+paragraph("项目名称：________")+paragraph("项目名称：________")+table+
		paragraph("营业执照复印件")+paragraph("人工填写")+paragraph("项目名称：________")+"<w:sectPr/></w:body></w:document>")
}

func verifyBusinessAutoFillWord(t *testing.T, document, fixtureImage []byte) {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(document), int64(len(document)))
	if err != nil {
		t.Fatal(err)
	}
	parts := make(map[string][]byte)
	for _, part := range archive.File {
		file, err := part.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		parts[part.Name] = content
	}
	var relationships struct {
		Items []struct {
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := xml.Unmarshal(parts["word/_rels/document.xml.rels"], &relationships); err != nil {
		t.Fatal(err)
	}
	var embedded bool
	for _, item := range relationships.Items {
		if strings.HasSuffix(item.Type, "/image") {
			target := path.Join("word", item.Target)
			if strings.HasPrefix(item.Target, "/") {
				target = strings.TrimPrefix(item.Target, "/")
			}
			embedded = embedded || bytes.Equal(parts[target], fixtureImage)
		}
	}
	manifest := string(parts["word/document.xml"])
	if strings.Count(manifest, "合成工作台") != 2 || !strings.Contains(manifest, "【待填写：项目名称】") ||
		strings.Count(manifest, "<w:tr>") != 3 || strings.Index(manifest, "合成甲") < 0 || strings.Index(manifest, "合成甲") >= strings.Index(manifest, "合成乙") ||
		!strings.Contains(manifest, "<w:drawing>") || !embedded {
		t.Fatalf("Word is missing shared fields, a manual placeholder, rows in order or the original attachment bytes (embedded=%t): %s", embedded, manifest)
	}
}
