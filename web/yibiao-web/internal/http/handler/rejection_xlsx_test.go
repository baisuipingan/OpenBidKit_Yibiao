package handler

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/patrick/yibiao-web/internal/service/rejection"
	"github.com/patrick/yibiao-web/internal/service/xlsx"
	"github.com/patrick/yibiao-web/internal/store"
)

func TestRejectionWorkbookIncludesAllCheckResults(t *testing.T) {
	updatedAt := time.Date(2026, time.November, 27, 12, 30, 0, 0, time.UTC)
	docs := []rejectionDocView{{ID: "bid-1", FileName: "技术标.docx"}, {ID: "bid-2", FileName: "商务标.docx"}}
	sheets, exportable := buildRejectionWorkbook(docs, map[string]rejectionWorkbookRun{
		rejection.KindRejection: {
			current: true,
			run: store.RejectionRun{Status: rejection.StatusError, UpdatedAt: updatedAt, Message: "检查失败",
				Error: pgtype.Text{String: "模型输出格式错误", Valid: true}},
		},
		rejection.KindTypo: {
			current: true,
			run:     store.RejectionRun{Status: rejection.StatusSuccess, UpdatedAt: updatedAt, Message: "发现 1 项"},
			findings: []rejectionFindingView{{BidDocumentID: "bid-2", WrongText: "检察", CorrectText: "检查",
				OriginalExcerpt: "人员检察", LocationHint: "第一章", Reason: "词语用错"}},
		},
	})
	if !exportable {
		t.Fatal("one current successful check should allow export")
	}
	var workbook bytes.Buffer
	if err := xlsx.Write(&workbook, sheets); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(workbook.Bytes()), int64(workbook.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var book struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
		} `xml:"sheets>sheet"`
	}
	readRejectionWorkbookPart(t, archive, "xl/workbook.xml", &book)
	var names []string
	for _, sheet := range book.Sheets {
		names = append(names, sheet.Name)
	}
	if want := []string{"检查概览", "废标项", "错别字", "逻辑问题"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("worksheet names = %v, want %v", names, want)
	}
	checkObject := "技术标.docx；商务标.docx"
	timestamp := updatedAt.Format(time.RFC3339)
	want := [][]string{
		{"检查类型", "状态", "问题数量", "更新时间", "检查对象", "说明"},
		{"废标项检查", "失败", "0", timestamp, checkObject, "模型输出格式错误"},
		{"错别字检查", "已完成", "1", timestamp, checkObject, "发现 1 项"},
		{"逻辑问题检查", "未执行", "0", "", checkObject, ""},
	}
	if got := rejectionWorkbookRows(t, archive, "xl/worksheets/sheet1.xml"); !reflect.DeepEqual(got, want) {
		t.Fatalf("overview rows = %v, want %v", got, want)
	}
	for _, name := range []string{"xl/worksheets/sheet2.xml", "xl/worksheets/sheet4.xml"} {
		if got := rejectionWorkbookRows(t, archive, name); len(got) != 1 {
			t.Fatalf("%s should contain only its headers, got %v", name, got)
		}
	}
	want = [][]string{
		{"序号", "投标文件序号", "投标文件名", "错误文本", "建议改正", "位置", "原文摘录", "判断原因"},
		{"1", "2", "商务标.docx", "检察", "检查", "第一章", "人员检察", "词语用错"},
	}
	if got := rejectionWorkbookRows(t, archive, "xl/worksheets/sheet3.xml"); !reflect.DeepEqual(got, want) {
		t.Fatalf("typo rows = %v, want %v", got, want)
	}
}

func TestRejectionWorkbookExcludesStaleFindings(t *testing.T) {
	runs := map[string]rejectionWorkbookRun{
		rejection.KindRejection: {
			run:      store.RejectionRun{Status: rejection.StatusSuccess},
			findings: []rejectionFindingView{{Title: "过期问题"}},
		},
		rejection.KindTypo: {
			current: true,
			run:     store.RejectionRun{Status: rejection.StatusError},
		},
		rejection.KindLogic: {
			current: true,
			run:     store.RejectionRun{Status: rejection.StatusRunning},
		},
	}
	sheets, exportable := buildRejectionWorkbook(nil, runs)
	if exportable {
		t.Fatal("stale findings and current failed checks with no findings should not allow export")
	}
	if got := sheets[0].Rows[0]; got[1] != "结果已失效" || got[2] != 0 || got[5] != "结果签名与当前检查输入不一致" {
		t.Fatalf("stale check overview = %v", got)
	}
	if len(sheets[1].Rows) != 0 {
		t.Fatalf("stale details should be empty, got %v", sheets[1].Rows)
	}
	if got := sheets[0].Rows[2]; got[1] != "失败" || got[5] != "检查任务已中断，请重新开始" {
		t.Fatalf("interrupted check overview = %v", got)
	}
}

func rejectionWorkbookRows(t *testing.T, archive *zip.Reader, name string) [][]string {
	t.Helper()
	var sheet struct {
		Rows []struct {
			Cells []struct {
				Type   string `xml:"t,attr"`
				Text   string `xml:"is>t"`
				Number string `xml:"v"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	readRejectionWorkbookPart(t, archive, name, &sheet)
	rows := make([][]string, 0, len(sheet.Rows))
	for _, row := range sheet.Rows {
		values := make([]string, 0, len(row.Cells))
		for _, cell := range row.Cells {
			if cell.Type == "inlineStr" {
				values = append(values, cell.Text)
			} else {
				values = append(values, cell.Number)
			}
		}
		rows = append(rows, values)
	}
	return rows
}

func readRejectionWorkbookPart(t *testing.T, archive *zip.Reader, name string, dst any) {
	t.Helper()
	entry, err := archive.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	if err := xml.NewDecoder(entry).Decode(dst); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
}
