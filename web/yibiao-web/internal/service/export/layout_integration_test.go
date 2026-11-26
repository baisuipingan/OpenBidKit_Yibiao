package export

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/render"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestWordLayoutMeasuresFigureAndRecheck(t *testing.T) {
	ctx := t.Context()
	dsn, binary, renderer := os.Getenv("YIBIAO_CONTENT_TEST_DATABASE_URL"), os.Getenv("OPENXML_BINARY"), os.Getenv("YIBIAO_LAYOUT_TEST_RENDERER_URL")
	if dsn == "" || binary == "" || renderer == "" {
		t.Skip("requires disposable PostgreSQL, C# OpenXmlHelper, and a render sidecar")
	}
	if err := db.Migrate(ctx, config.DBConfig{URL: dsn}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tenant, project string
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (slug, name) VALUES ($1, 'layout test') RETURNING id", uuid.NewString()).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM tenants WHERE id=$1", tenant)
	if err := pool.QueryRow(ctx, "INSERT INTO projects (tenant_id, name) VALUES ($1,'layout test') RETURNING id", tenant).Scan(&project); err != nil {
		t.Fatal(err)
	}
	log := slog.Default()
	fs, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, fs, log)
	word, err := openxml.NewClient(ctx, openxml.Config{Binary: binary, PoolSize: 1}, log)
	if err != nil {
		t.Fatal(err)
	}
	defer word.Close()
	service := NewService(word, assets, t.TempDir(), log)
	client := render.NewClient(renderer, os.Getenv("AGENT_INTERNAL_TOKEN"))
	picture := image.NewRGBA(image.Rect(0, 0, 600, 1000))
	for y := 0; y < 1000; y++ {
		for x := 0; x < 600; x++ {
			picture.SetRGBA(x, y, color.RGBA{R: uint8(x % 125), G: uint8(y % 125), B: 190, A: 255})
		}
	}
	var figure bytes.Buffer
	if err := png.Encode(&figure, picture); err != nil {
		t.Fatal(err)
	}
	const ref = "assets/layout-probe.png"
	if _, err := assets.Put(ctx, artifact.PutRequest{
		Scope: storage.Scope{TenantID: tenant, ProjectID: project},
		Name:  ref, Kind: artifact.KindImage, MimeType: "image/png", Content: &figure, Size: int64(figure.Len()),
	}); err != nil {
		t.Fatal(err)
	}

	const paragraph = "施工组织按工作面划分并核对作业条件。班组根据任务清单逐项检查材料和工序，现场发现的异常记录在交接表中。进场复核结束后，项目组汇总现场情况并更新作业顺序。完工前按部位检查并归档交接记录。"
	const id = "technical-chapter"
	const image = `<figure data-yb-size="tall"><img data-yb-asset-ref="` + ref + `" alt="流程图"/><figcaption>现场作业流程</figcaption></figure>`
	req := Request{TenantID: tenant, ProjectID: project, Sections: []Section{{NodeID: id, Title: "现场管理", Level: 1}},
		Format: []byte(`{"page":{"paper":"A4","margin_top_cm":2.5,"margin_bottom_cm":2.5,"margin_left_cm":2.5,"margin_right_cm":2.5},"body":{"font_cn":"PingFang SC","size_pt":14,"line_rule":"exact","line_pt":25}}`)}
	var initial []render.WordLayoutGap
	var original string
	for count := 1; count <= 10; count++ {
		original = strings.Repeat("<p>"+paragraph+"</p>", count)
		req.Sections[0].Content = openxml.RestrictedBodyPrefix + original + image
		initial, err = service.MeasureLayout(ctx, req, client, map[string]bool{id: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(initial) > 0 {
			if initial[0].SectionID != id || initial[0].BlockIndex != count ||
				initial[0].SuggestedWords <= 0 || initial[0].GapCM < 3 {
				t.Fatalf("unexpected gap %+v", initial)
			}
			t.Logf("measured after %d paragraphs: %+v", count, initial)
			break
		}
	}
	if len(initial) == 0 {
		t.Fatal("fixture did not produce a figure that moves to the next page")
	}
	words := initial[0].SuggestedWords
	fill := []rune(strings.Repeat(paragraph, words/len([]rune(paragraph))+2))[:words]
	req.Sections[0].Content = openxml.RestrictedBodyPrefix + original + fmt.Sprintf("<p>%s</p>", string(fill)) + image
	rechecked, err := service.MeasureLayout(ctx, req, client, map[string]bool{id: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rechecked) > 0 && rechecked[0].GapCM >= initial[0].GapCM {
		t.Fatalf("layout recheck did not reduce gap: before %+v after %+v", initial, rechecked)
	}
	t.Logf("recheck: %+v", rechecked)
}
