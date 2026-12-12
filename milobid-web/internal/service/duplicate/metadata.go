package duplicate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

type MetadataItem struct {
	Key            string `json:"key"`
	Label          string `json:"label"`
	Value          string `json:"value"`
	Normalized     string `json:"normalized,omitempty"`
	DateDay        string `json:"date_day,omitempty"`
	Comparable     bool   `json:"comparable"`
	DateComparable bool   `json:"date_comparable"`
}

type MetadataFile struct {
	ID       string         `json:"file_id"`
	Name     string         `json:"file_name"`
	Status   string         `json:"status"`
	Metadata []MetadataItem `json:"metadata"`
	Error    string         `json:"error,omitempty"`
}

type MetadataRow struct {
	Key        string            `json:"key"`
	Label      string            `json:"label"`
	Values     map[string]string `json:"values"`
	Duplicates []string          `json:"duplicate_file_ids"`
	SameDay    []string          `json:"same_day_file_ids"`
}

type MetadataContentFile struct {
	ID            string `json:"file_id"`
	Name          string `json:"file_name"`
	Status        string `json:"status"`
	ContentLength int    `json:"content_length"`
}

type MetadataReport struct {
	Files              []MetadataFile        `json:"files"`
	Rows               []MetadataRow         `json:"rows"`
	ContentFiles       []MetadataContentFile `json:"contentFiles"`
	ContentExtraction  extractionProgress    `json:"contentExtraction"`
	MetadataExtraction extractionProgress    `json:"metadataExtraction"`
}

var metadataLabels = map[string]string{
	"file_name": "文件名", "extension": "扩展名", "size": "文件大小", "file_sha256": "原始文件 SHA256", "modified_at": "文件修改时间",
	"title": "标题", "subject": "主题", "author": "作者", "last_modified_by": "最后修改人", "revision": "修订号", "created": "创建时间",
	"modified": "修改时间", "last_printed": "最后打印时间", "keywords": "关键词", "category": "类别", "description": "描述",
	"content_status": "内容状态", "content_type": "内容类型", "identifier": "标识符", "language": "语言", "application": "应用程序",
	"app_version": "应用程序版本", "company": "公司", "manager": "管理者", "template": "模板", "presentation_format": "演示格式", "pages": "页数",
	"words": "字数", "characters": "字符数", "characters_with_spaces": "含空格字符数", "bytes": "字节数", "lines": "行数", "paragraphs": "段落数",
	"slides": "幻灯片数", "notes": "备注数", "hidden_slides": "隐藏幻灯片数", "multimedia_clips": "多媒体剪辑数", "total_time": "编辑时长",
	"code_page": "代码页", "document_version": "文档版本", "doc_security": "文档安全状态", "shared_doc": "共享文档", "links_dirty": "链接已变更",
	"links_up_to_date": "链接为最新状态", "hlinks_changed": "超链接已变更", "scale_crop": "缩放裁剪", "heading_pairs": "标题分类",
	"titles_of_parts": "分部标题", "creator": "创建工具", "producer": "生成工具", "pdf_version": "PDF 版本", "pdf_permissions": "PDF 权限",
	"fingerprints": "PDF 指纹", "word_rsid_root": "Word 编辑会话根 ID", "word_rsid_count": "Word 编辑会话 ID 数量",
	"word_rsid_values": "Word 编辑会话 ID 列表", "word_rsid_fingerprint": "Word 编辑会话指纹",
	"ole_storage_count": "OLE 存储数量", "ole_stream_count": "OLE Stream 数量", "ole_stream_paths": "OLE Stream 路径摘要",
	"ole_stream_paths_fingerprint": "OLE Stream 路径指纹", "ole_stream_sizes_fingerprint": "OLE Stream 大小指纹",
	"ole_has_macro_storage": "OLE 宏存储", "ole_macro_paths": "OLE 宏存储路径",
	"pdf_header_version": "PDF 头版本", "pdf_object_count": "PDF 对象数量", "pdf_startxref_count": "PDF startxref 数量",
	"pdf_incremental_update_count": "PDF 增量保存次数", "pdf_linearized": "PDF 线性化", "pdf_xref_type": "PDF XRef 类型",
	"pdf_trailer_id": "PDF Trailer ID", "pdf_has_acroform": "PDF 表单", "pdf_has_xfa": "PDF XFA 表单", "pdf_signature_count": "PDF 签名字段数量",
	"pdf_byterange_signature_count": "PDF ByteRange 签名数量", "pdf_embedded_file_count": "PDF 附件数量", "pdf_embedded_file_names": "PDF 附件文件名",
	"metadata_error": "元数据读取说明", "legacy_metadata_source": "旧版 Word 属性来源",
}

var metadataFieldOrder = strings.Fields(`file_name extension size file_sha256 modified_at title subject author last_modified_by revision
    created modified last_printed keywords category description content_status content_type identifier language application app_version
    company manager template presentation_format pages words characters characters_with_spaces bytes lines paragraphs slides notes
    hidden_slides multimedia_clips total_time code_page document_version doc_security shared_doc links_dirty links_up_to_date hlinks_changed
    scale_crop heading_pairs titles_of_parts creator producer pdf_version pdf_permissions fingerprints word_rsid_root word_rsid_count
    word_rsid_values word_rsid_fingerprint ole_storage_count ole_stream_count ole_stream_paths ole_stream_paths_fingerprint
    ole_stream_sizes_fingerprint ole_has_macro_storage ole_macro_paths pdf_header_version pdf_object_count pdf_startxref_count
    pdf_incremental_update_count pdf_linearized pdf_xref_type pdf_trailer_id pdf_has_acroform pdf_has_xfa pdf_signature_count
    pdf_byterange_signature_count pdf_embedded_file_count pdf_embedded_file_names legacy_metadata_source metadata_error`)

func metadataLabel(key string) string {
	if value := metadataLabels[key]; value != "" {
		return value
	}
	if stem, ok := strings.CutSuffix(key, ":base64_decoded"); ok {
		return metadataLabel(stem) + "（Base64 解码）"
	}
	if stem, ok := strings.CutPrefix(key, "converted_docx:"); ok {
		return "转换 DOCX：" + metadataLabel(stem)
	}
	for _, prefix := range []struct{ key, label string }{
		{"custom:", "自定义："}, {"pdf_info:", "PDF Info："}, {"pdf_xmp:", "PDF XMP："},
		{"pdf_raw:", "PDF 原始记录："}, {"ole_signal:", "OLE 属性："}, {"wps:", "WPS 属性："},
	} {
		if stem, ok := strings.CutPrefix(key, prefix.key); ok {
			return prefix.label + stem
		}
	}
	return strings.ReplaceAll(key, "_", " ")
}

func buildMetadataReport(ctx context.Context, tender, bids []SourceFile) (MetadataReport, error) {
	report := MetadataReport{
		Files: []MetadataFile{}, Rows: []MetadataRow{}, ContentFiles: []MetadataContentFile{},
		ContentExtraction:  extractionProgress{StatusSuccess, len(tender) + len(bids), len(tender) + len(bids)},
		MetadataExtraction: extractionProgress{StatusSuccess, 0, len(bids)},
	}
	for _, file := range append(slices.Clone(tender), bids...) {
		report.ContentFiles = append(report.ContentFiles, MetadataContentFile{file.ID, file.Name, StatusSuccess, utf8.RuneCountInString(file.Markdown)})
	}
	for _, file := range bids {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		out := MetadataFile{ID: file.ID, Name: file.Name, Status: StatusSuccess, Metadata: []MetadataItem{}}
		fields, err := readFileMetadata(ctx, file)
		if err != nil {
			out.Status, out.Error = StatusError, err.Error()
			report.MetadataExtraction.Status = StatusError
		} else {
			out.Metadata = metadataItems(fields)
			if fields["metadata_error"] != "" {
				out.Status, out.Error = StatusError, fields["metadata_error"]
				report.MetadataExtraction.Status = StatusError
			}
		}
		report.Files = append(report.Files, out)
		report.MetadataExtraction.Completed++
	}
	report.Rows = compareMetadata(report.Files)
	return report, nil
}

func readFileMetadata(ctx context.Context, file SourceFile) (map[string]string, error) {
	input, err := os.Open(file.Path)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, input); err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(file.Path))
	values := map[string]string{
		"file_name": file.Name, "extension": ext, "size": strconv.FormatInt(info.Size(), 10), "file_sha256": hex.EncodeToString(hash.Sum(nil)),
	}
	putMetadata(values, "modified_at", file.ModifiedAt)
	merge := func(fields map[string]string, readErr error, converted bool) {
		if readErr != nil {
			appendMetadataError(values, readErr.Error())
		}
		for key, value := range fields {
			if key == "metadata_error" {
				appendMetadataError(values, value)
				continue
			}
			if converted {
				putMetadata(values, "converted_docx:"+key, value)
			}
			if values[key] == "" {
				putMetadata(values, key, value)
			}
		}
	}
	switch ext {
	case ".docx":
		fields, err := readWordMetadata(ctx, file.Path)
		merge(fields, err, false)
	case ".doc", ".wps":
		if hasZipHeader(input) {
			fields, err := readWordMetadata(ctx, file.Path)
			merge(fields, err, false)
		} else {
			fields, err := readOLEDirectoryMetadata(ctx, input, info.Size())
			merge(fields, err, false)
			if file.ImagePath != "" {
				converted, err := readWordMetadata(ctx, file.ImagePath)
				merge(converted, err, true)
				values["legacy_metadata_source"] = "文档属性来自 LibreOffice 转换的 DOCX"
			}
		}
	case ".pdf":
		fields, err := readPDFMetadata(ctx, file.Path)
		merge(fields, err, false)
	}
	addBase64Metadata(values)
	return values, nil
}

func putMetadata(fields map[string]string, key, value string) {
	value = normalizedMetadataValue(value)
	if value != "" {
		fields[key] = value
	}
}

func appendMetadataError(fields map[string]string, message string) {
	message = normalizedMetadataValue(message)
	if message == "" {
		return
	}
	if existing := fields["metadata_error"]; existing != "" {
		fields["metadata_error"] = existing + "；" + message
	} else {
		fields["metadata_error"] = message
	}
}

func normalizedMetadataValue(input string) string {
	input = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), r == '\ufeff', r >= 0x200b && r <= 0x200f, r >= 0x202a && r <= 0x202e:
			return -1
		}
		return r
	}, input)
	return strings.Join(strings.Fields(input), " ")
}

func addBase64Metadata(fields map[string]string) {
	decoded := make(map[string]string)
	for key, value := range fields {
		if len(value) < 12 || len(value) > 8192 || len(value)%4 != 0 || strings.ContainsAny(value, " \t\r\n") || key == "metadata_error" || strings.Contains(key, "hash") || strings.Contains(key, "sha") || strings.Contains(key, "fingerprint") || strings.HasSuffix(key, ":base64_decoded") {
			continue
		}
		if _, err := hex.DecodeString(value); err == nil && slices.Contains([]int{32, 40, 64, 128}, len(value)) {
			continue
		}
		payload, err := base64.StdEncoding.DecodeString(value)
		if err != nil || !utf8.Valid(payload) {
			continue
		}
		validText := true
		for _, r := range string(payload) {
			if unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t' {
				validText = false
				break
			}
		}
		if validText {
			var compact bytes.Buffer
			if json.Compact(&compact, payload) == nil {
				payload = compact.Bytes()
			}
			putMetadata(decoded, key+":base64_decoded", string(payload))
		}
	}
	for key, value := range decoded {
		fields[key] = value
	}
}

var metadataDayPattern = regexp.MustCompile(`(?i)(^|[:_])(created|modified|last_printed|creationdate|moddate|createdate|modifydate|metadatadate|lastsaved|lastprinted)([:_]|$)`)
var looseMetadataDate = regexp.MustCompile(`([0-9]{4})[-/.年]([0-9]{1,2})[-/.月]([0-9]{1,2})`)
var rawPDFDate = regexp.MustCompile(`(?i)^D:([0-9]{4})([0-9]{2})?([0-9]{2})?([0-9]{2})?([0-9]{2})?([0-9]{2})?(Z|[+-][0-9]{2}'?[0-9]{2}'?)?$`)

func metadataDate(value string) string {
	if match := rawPDFDate.FindStringSubmatch(value); len(match) > 0 {
		year, _ := strconv.Atoi(match[1])
		month, _ := strconv.Atoi(match[2])
		day, _ := strconv.Atoi(match[3])
		hour, _ := strconv.Atoi(match[4])
		minute, _ := strconv.Atoi(match[5])
		second, _ := strconv.Atoi(match[6])
		offset := strings.ReplaceAll(match[7], "'", "")
		var zone *time.Location
		zone = time.UTC
		if len(offset) == 5 {
			h, e1 := strconv.Atoi(offset[:3])
			m, e2 := strconv.Atoi(offset[3:])
			if e1 == nil && e2 == nil {
				sign := 1
				if offset[0] == '-' {
					sign = -1
				}
				zone = time.FixedZone("PDF time", h*3600+sign*m*60)
			}
		}
		return time.Date(year, time.Month(max(1, month)), max(1, day), hour, minute, second, 0, zone).UTC().Format(time.DateOnly)
	}
	for _, layout := range []string{time.RFC3339Nano, time.DateTime, time.DateOnly, time.UnixDate, time.ANSIC, "2006-01-02T15:04:05", "Mon Jan 2 15:04:05 2006 MST"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC().Format(time.DateOnly)
		}
	}
	if match := looseMetadataDate.FindStringSubmatch(value); len(match) > 0 {
		year, _ := strconv.Atoi(match[1])
		month, _ := strconv.Atoi(match[2])
		day, _ := strconv.Atoi(match[3])
		return fmt.Sprintf("%04d-%02d-%02d", year, month, day)
	}
	return ""
}

func metadataItems(values map[string]string) []MetadataItem {
	keys := make([]string, 0, len(values))
	seen := make(map[string]bool)
	for _, key := range metadataFieldOrder {
		if _, ok := values[key]; ok {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	var extra []string
	for key := range values {
		if !seen[key] {
			extra = append(extra, key)
		}
	}
	slices.Sort(extra)
	keys = append(keys, extra...)
	result := make([]MetadataItem, 0, len(keys))
	for _, key := range keys {
		value := values[key]
		normalized := strings.ToLower(strings.Join(strings.Fields(norm.NFKC.String(value)), ""))
		if slices.Contains([]string{"没有提及", "原文未提及", "-", "无", "null", "undefined"}, normalized) {
			normalized = ""
		}
		isDate := metadataDayPattern.MatchString(key) && !strings.Contains(strings.ToLower(key), "modified_by")
		comparable := key != "size" && key != "extension" && key != "file_name" && key != "metadata_error" && key != "legacy_metadata_source"
		item := MetadataItem{Key: key, Label: metadataLabel(key), Value: value, Normalized: normalized, Comparable: comparable, DateComparable: isDate}
		if isDate {
			item.DateDay = metadataDate(value)
		}
		result = append(result, item)
	}
	return result
}

func compareMetadata(files []MetadataFile) []MetadataRow {
	type comparison struct {
		row    MetadataRow
		normal map[string][]string
		days   map[string][]string
	}
	var rows []*comparison
	byKey := make(map[string]*comparison)
	for _, file := range files {
		for _, item := range file.Metadata {
			record := byKey[item.Key]
			if record == nil {
				record = &comparison{
					row:    MetadataRow{Key: item.Key, Label: item.Label, Values: map[string]string{}, Duplicates: []string{}, SameDay: []string{}},
					normal: map[string][]string{}, days: map[string][]string{},
				}
				byKey[item.Key] = record
				rows = append(rows, record)
			}
			record.row.Values[file.ID] = item.Value
			switch {
			case !item.Comparable:
			case item.DateComparable:
				if item.DateDay != "" {
					record.days[item.DateDay] = append(record.days[item.DateDay], file.ID)
				}
			case item.Normalized != "":
				record.normal[item.Normalized] = append(record.normal[item.Normalized], file.ID)
			}
		}
	}
	result := make([]MetadataRow, 0, len(rows))
	for _, record := range rows {
		duplicate, sameDay := metadataRepeated(record.normal), metadataRepeated(record.days)
		for _, file := range files {
			if duplicate[file.ID] {
				record.row.Duplicates = append(record.row.Duplicates, file.ID)
			}
			if sameDay[file.ID] {
				record.row.SameDay = append(record.row.SameDay, file.ID)
			}
		}
		result = append(result, record.row)
	}
	return result
}

func metadataRepeated(groups map[string][]string) map[string]bool {
	out := make(map[string]bool)
	for _, members := range groups {
		if len(members) > 1 {
			for _, id := range members {
				out[id] = true
			}
		}
	}
	return out
}
