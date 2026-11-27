package content

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestCleanSectionDataTablesPreservesValuesHeadersAndFigures(t *testing.T) {
	source := mustTableCleanupBody(t, `
<p>前文保留。</p>
<table data-yb-preset="headerRowAndColumn">
  <caption>检测计划及备注</caption>
  <thead>
    <tr><th scope="col" rowspan="2">批次</th><th scope="col" colspan="2">要求</th></tr>
    <tr><th scope="col">温度（°C）</th><th scope="col">时限</th></tr>
  </thead>
  <tbody>
    <tr><th scope="row" rowspan="2">A区</th><td><p>−10 °C，误差 &lt; 2.5</p><p>保留 m<sup>2</sup></p></td><td>72 小时</td></tr>
    <tr><td><figure data-yb-size="wide" data-yb-fit="contain"><img alt="原图" data-yb-asset-ref="原图/a.png"><figcaption>测点位置</figcaption></figure></td>
      <td><ul><li>周五复核</li><li><strong>追加条件</strong>：夜间实施</li></ul></td></tr>
    <tr><th scope="row">B区</th><td colspan="2">停机时暂停</td></tr>
  </tbody>
  <tfoot><tr><td colspan="3">说明：签字后执行。</td></tr></tfoot>
</table>
<table data-yb-preset="imageText"><caption>设备图</caption><tbody><tr>
  <td><figure data-yb-size="wide"><img alt="设备" data-yb-asset-ref="图片/b.png"></figure></td><td>说明</td>
</tr></tbody></table>
<table data-yb-preset="plain"><tbody>
  <tr><th>设备</th><th>数量</th></tr><tr><td>巡检仪</td><td>8 台</td></tr>
</tbody></table>
<p>后文保留。</p>`)
	result, changed, err := cleanSectionDataTables(source)
	if err != nil || !changed {
		t.Fatalf("cleanSectionDataTables changed=%v, err=%v", changed, err)
	}
	for _, want := range []string{"<p>前文保留。</p>", "检测计划及备注", "第 3 至 4 行", "第 4 行 · A区",
		"要求 / 温度（°C）：</strong>−10 °C，误差 &lt; 2.5", "m<sup>2</sup>",
		"要求 / 时限：</strong>72 小时", "<ul><li>周五复核</li><li><strong>追加条件</strong>：夜间实施</li></ul>",
		"要求 / 温度（°C） / 时限：</strong>停机时暂停", "说明：签字后执行。",
		"设备：</strong>巡检仪", "数量：</strong>8 台", "<p>后文保留。</p>"} {
		if !strings.Contains(result, want) {
			t.Errorf("missing %q in %s", want, result)
		}
	}
	body, _, err := openxml.DecodeRestrictedBody(result)
	if err != nil || body.Tables != 1 || !slices.Equal(body.AssetRefs, []string{"原图/a.png", "图片/b.png"}) {
		t.Fatalf("converted body lost image table or references: %#v, err=%v", body, err)
	}
	start := strings.Index(source, `<table data-yb-preset="imageText">`)
	imageTable := source[start : start+strings.Index(source[start:], "</table>")+len("</table>")]
	if !strings.Contains(result, imageTable) {
		t.Fatal("the image layout table was changed")
	}
	if replay, changed, err := cleanSectionDataTables(result); err != nil || changed || replay != result {
		t.Fatalf("cleanup was not idempotent: changed=%v, err=%v", changed, err)
	}
}

func TestRunTableCleanupResumesAfterSectionWriteBeforeCheckpoint(t *testing.T) {
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, SectionsDir), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `<table><tbody><tr><td>42 公斤</td></tr></tbody></table>`
	completed := map[string]string{}
	manifest := Manifest{BodyFormat: BodyFormatHTML}
	for _, id := range []string{"a", "b"} {
		file := id + ".html"
		if err := os.WriteFile(filepath.Join(directory, SectionsDir, file), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		completed[id] = mustTableCleanupBody(t, raw)
		manifest.Generated = append(manifest.Generated, SectionState{NodeID: id, File: file, Status: "done"})
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, ManifestFile), data, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	err = RunTableCleanup(ctx, directory, completed, func(progress TableCleanupProgress) error {
		if progress.Completed == 1 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cleanup did not stop after cancellation: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, tableCleanupCheckpointFile), []byte(`{"sections":["a","b"],"completed":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		data, err := os.ReadFile(filepath.Join(directory, SectionsDir, id+".html"))
		if err != nil {
			t.Fatal(err)
		}
		completed[id] = mustTableCleanupBody(t, string(data))
	}
	if sectionHasDataTable(completed["a"]) || !sectionHasDataTable(completed["b"]) {
		t.Fatal("unexpected workspace state at interruption")
	}
	var progress TableCleanupProgress
	if err := RunTableCleanup(context.Background(), directory, completed, func(p TableCleanupProgress) error {
		progress = p
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if progress != (TableCleanupProgress{Total: 2, Completed: 2, Done: true}) {
		t.Fatalf("unexpected final cleanup progress: %#v", progress)
	}
	for _, id := range []string{"a", "b"} {
		data, err := os.ReadFile(filepath.Join(directory, SectionsDir, id+".html"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "<table") || strings.Count(string(data), "42 公斤") != 1 {
			t.Fatalf("workspace section %s has unexpected content: %s", id, data)
		}
	}
}

func mustTableCleanupBody(t *testing.T, raw string) string {
	t.Helper()
	result, err := openxml.EncodeRestrictedBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	return result
}
