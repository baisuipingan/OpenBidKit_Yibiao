package duplicate

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

const pdfMetadataOverlap = 8 << 10

var pdfMetadataInfoKeys = map[string]string{
	"title": "Title", "author": "Author", "subject": "Subject", "keywords": "Keywords",
	"creator": "Creator", "producer": "Producer", "created": "CreationDate", "modified": "ModDate",
}

var pdfMetadataKeySeparators = regexp.MustCompile("[^a-z0-9一-龥]+")
var pdfMetadataWPS = regexp.MustCompile(`(?i)kingsoft|\bwps\b|\bkso\b|account|e-mail|email|userid|user[_ ]id|\buid\b|账号|金山`)

func readPDFMetadata(ctx context.Context, source string) (map[string]string, error) {
	path, err := filepath.Abs(source)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	structure, err := readPDFMetadataStructure(ctx, file)
	if err != nil {
		return nil, err
	}
	fields := make(map[string]string)
	if version := pdfMetadataVersion.FindSubmatch(structure.header); version != nil {
		fields["pdf_header_version"] = string(version[1])
	}
	if fields["pdf_header_version"] == "" {
		return nil, errors.New("文件没有有效的 PDF 文件头")
	}
	structure.put(fields)

	info, err := runPDFMetadataTool(ctx, "pdfinfo", "-enc", "UTF-8", "-rawdates", path)
	if err != nil {
		return fields, pdfMetadataToolError(ctx, "读取 PDF 属性失败", err)
	}
	infoFields := pdfMetadataLines(info)
	putMetadata(fields, "pages", infoFields["Pages"])
	putMetadata(fields, "pdf_version", infoFields["PDF version"])
	putMetadata(fields, "pdf_info:pdfformatversion", infoFields["PDF version"])
	if strings.HasPrefix(infoFields["Encrypted"], "yes") && structure.permissions != 0 {
		var flags []string
		for _, bit := range []int64{4, 8, 16, 32, 256, 512, 1024, 2048} {
			if structure.permissions&bit != 0 {
				flags = append(flags, strconv.FormatInt(bit, 10))
			}
		}
		putMetadata(fields, "pdf_permissions", strings.Join(flags, "；"))
	}
	if form := infoFields["Form"]; form == "AcroForm" || form == "XFA" {
		fields["pdf_has_acroform"] = "是"
		if form == "XFA" {
			fields["pdf_has_xfa"] = "是"
		}
	}

	custom, err := runPDFMetadataTool(ctx, "pdfinfo", "-enc", "UTF-8", "-rawdates", "-custom", path)
	if err != nil {
		custom = nil
	}
	customFields := pdfMetadataLines(custom)
	for _, key := range sortedPDFMetadataKeys(customFields) {
		putMetadata(fields, "pdf_info:"+pdfMetadataKey(key), customFields[key])
	}
	for canonical, name := range pdfMetadataInfoKeys {
		putMetadata(fields, canonical, infoFields[name])
		putMetadata(fields, "pdf_info:"+pdfMetadataKey(name), infoFields[name])
	}
	if !strings.HasPrefix(infoFields["Encrypted"], "yes") {
		for _, name := range pdfMetadataInfoKeys {
			values := structure.rawInfo[name]
			if len(values) > 0 {
				putMetadata(fields, "pdf_raw:"+pdfMetadataKey(name), strings.Join(values, "；"))
			}
		}
	}
	if infoFields["Metadata Stream"] == "yes" {
		data, err := runPDFMetadataTool(ctx, "pdfinfo", "-meta", path)
		if err != nil {
			appendMetadataError(fields, pdfMetadataToolError(ctx, "读取 PDF XMP 失败", err).Error())
		} else if err := putPDFMetadataXMP(fields, data); err != nil {
			appendMetadataError(fields, "PDF XMP 格式无效，已保留其他文件属性")
		}
	}
	if err := putPDFMetadataAttachments(ctx, fields, path, structure); err != nil && ctx.Err() != nil {
		return fields, err
	}
	signals := make(map[string]string)
	for _, key := range sortedPDFMetadataKeys(fields) {
		value := fields[key]
		if (strings.HasPrefix(key, "pdf_info:") || strings.HasPrefix(key, "pdf_xmp:")) &&
			pdfMetadataWPS.MatchString(key+" "+value) {
			signals["wps:"+pdfMetadataKey(key)] = value
		}
	}
	for key, value := range signals {
		putMetadata(fields, key, value)
	}
	return fields, ctx.Err()
}

func sortedPDFMetadataKeys(fields map[string]string) []string {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Limit extraction output before buffering it. Diagnostics deliberately omit
// command stderr, which may include paths or document content.
func runPDFMetadataTool(ctx context.Context, tool string, arguments ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, tool, arguments...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	stream, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	const limit = 4 << 20
	data, readErr := io.ReadAll(io.LimitReader(stream, limit+1))
	if len(data) > limit || readErr != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errors.New("PDF 属性输出超出读取限额")
	}
	if err = cmd.Wait(); err != nil {
		return nil, err
	}
	return data, nil
}

func pdfMetadataToolError(ctx context.Context, message string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, exec.ErrNotFound) {
		return errors.New("服务器缺少 Poppler 的 pdfinfo")
	}
	return fmt.Errorf("%s，请确认文件可以打开且无需密码", message)
}

func pdfMetadataKey(key string) string {
	key = strings.Trim(pdfMetadataKeySeparators.ReplaceAllString(strings.ToLower(key), "_"), "_")
	runes := []rune(key)
	if len(runes) > 80 {
		key = string(runes[:80])
	}
	if key == "" {
		return "field"
	}
	return key
}

func pdfMetadataLines(data []byte) map[string]string {
	fields := make(map[string]string)
	var name string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if name != "" {
				fields[name] += " " + strings.TrimSpace(line)
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if ok {
			name = strings.TrimSpace(key)
			fields[name] = strings.TrimSpace(value)
		}
	}
	return fields
}

const rdfPDFMetadataNamespace = "http://www.w3.org/1999/02/22-rdf-syntax-ns#"

var pdfMetadataXMPNamespaces = map[string]string{
	"http://purl.org/dc/elements/1.1/": "dc", "http://ns.adobe.com/xap/1.0/": "xmp",
	"http://ns.adobe.com/pdf/1.3/": "pdf", "http://ns.adobe.com/xap/1.0/mm/": "xmpmm",
}

type pdfXMPProperty struct {
	text  strings.Builder
	items []string
}

func putPDFMetadataXMP(fields map[string]string, data []byte) error {
	data = bytes.TrimSpace(bytes.Trim(data, "\x00"))
	if len(data) == 0 {
		return nil
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var depth, descriptionDepth, propertyDepth, itemDepth int
	var property, propertyItem pdfXMPProperty
	var key string
	namespaces := make(map[string]string)
	order := make([]string, 0)
	values := make(map[string]string)
	add := func(key, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		if _, ok := values[key]; !ok {
			order = append(order, key)
		}
		values[key] = value
	}
	name := func(name xml.Name) string {
		prefix := pdfMetadataXMPNamespaces[name.Space]
		if prefix == "" {
			prefix = namespaces[name.Space]
		}
		if prefix != "" {
			return prefix + ":" + strings.ToLower(name.Local)
		}
		return strings.ToLower(name.Local)
	}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			depth++
			if depth > 128 {
				return errors.New("PDF XMP 嵌套过深")
			}
			for _, attr := range token.Attr {
				if attr.Name.Space == "xmlns" {
					namespaces[attr.Value] = attr.Name.Local
				}
			}
			if descriptionDepth == 0 && token.Name.Space == rdfPDFMetadataNamespace && token.Name.Local == "Description" {
				descriptionDepth = depth
				for _, attr := range token.Attr {
					if attr.Name.Space != "" && attr.Name.Space != "xmlns" && attr.Name.Space != rdfPDFMetadataNamespace {
						add(name(attr.Name), attr.Value)
					}
				}
			} else if descriptionDepth > 0 && depth == descriptionDepth+1 {
				propertyDepth = depth
				key, property = name(token.Name), pdfXMPProperty{}
				for _, attr := range token.Attr {
					if attr.Name.Space == rdfPDFMetadataNamespace && attr.Name.Local == "resource" {
						property.text.WriteString(attr.Value)
					}
				}
			} else if propertyDepth > 0 && itemDepth == 0 && token.Name.Space == rdfPDFMetadataNamespace && token.Name.Local == "li" {
				itemDepth, propertyItem = depth, pdfXMPProperty{}
			}
		case xml.CharData:
			if itemDepth > 0 {
				propertyItem.text.Write(token)
			} else if propertyDepth > 0 {
				property.text.Write(token)
			}
		case xml.EndElement:
			switch depth {
			case itemDepth:
				property.items = append(property.items, strings.TrimSpace(propertyItem.text.String()))
				itemDepth = 0
			case propertyDepth:
				value := property.text.String()
				if len(property.items) > 0 {
					value = strings.Join(property.items, "；")
				}
				add(key, value)
				propertyDepth = 0
			case descriptionDepth:
				descriptionDepth = 0
			}
			depth--
		}
	}
	for _, key := range order {
		value := values[key]
		putMetadata(fields, "pdf_xmp:"+pdfMetadataKey(key), value)
		canonical := pdfMetadataXMPCanonical(key)
		if canonical != "" && fields[canonical] == "" {
			putMetadata(fields, canonical, value)
		}
	}
	return nil
}

func pdfMetadataXMPCanonical(key string) string {
	switch key {
	case "dc:title", "dc:subject", "dc:description":
		return strings.TrimPrefix(key, "dc:")
	case "dc:creator":
		return "author"
	case "pdf:keywords", "pdf:producer":
		return strings.TrimPrefix(key, "pdf:")
	case "xmp:creatortool":
		return "creator"
	case "xmp:createdate":
		return "created"
	case "xmp:modifydate", "xmp:metadatadate":
		return "modified"
	}
	return ""
}

var pdfMetadataVersion = regexp.MustCompile(`%PDF-(\d\.\d)`)
var pdfMetadataObject = regexp.MustCompile(`(?m)^[\t ]*[0-9]+\s+[0-9]+\s+obj\b`)
var pdfMetadataStartxref = regexp.MustCompile(`(?m)^startxref\b`)
var pdfMetadataClassicXref = regexp.MustCompile(`(?m)^xref\s`)
var pdfMetadataLinearized = regexp.MustCompile(`/Linearized\s+[0-9]`)
var pdfMetadataXrefStream = regexp.MustCompile(`/Type\s*/XRef\b`)
var pdfMetadataByteRange = regexp.MustCompile(`/ByteRange\s*\[`)
var pdfMetadataSignatureField = regexp.MustCompile(`/FT\s*/Sig\b`)
var pdfMetadataSignatureObject = regexp.MustCompile(`/Type\s*/Sig\b`)
var pdfMetadataEmbeddedFile = regexp.MustCompile(`/Type\s*/EmbeddedFile\b`)
var pdfMetadataAcroForm = regexp.MustCompile(`/AcroForm\b`)
var pdfMetadataXFA = regexp.MustCompile(`/XFA\b`)
var pdfMetadataPermission = regexp.MustCompile(`/Filter\s*/Standard\b[^<>]{0,900}/P\s+(-?[0-9]+)\b|/P\s+(-?[0-9]+)\b[^<>]{0,900}/Filter\s*/Standard\b`)
var pdfMetadataTrailer = regexp.MustCompile(`(?m)^trailer\s*<<[^>]*(?:>[^>]*)*?>>`)
var pdfMetadataXrefDictionary = regexp.MustCompile(`(?m)^[0-9]+\s+[0-9]+\s+obj\s*<<[^>]*(?:>[^>]*)*?>>`)
var pdfMetadataObjectID = regexp.MustCompile(`^[0-9]+\s+[0-9]+\b`)
var pdfMetadataInfoReference = regexp.MustCompile(`/Info\s+([0-9]+\s+[0-9]+)\s+R\b`)

const pdfMetadataString = `(?:<[0-9a-fA-F\x00\t\r\n\f ]{2,1000}>|\((?:\\[\s\S]|[^\\)]){0,500}\))`

var pdfMetadataID = regexp.MustCompile(`/ID\s*\[\s*(` + pdfMetadataString + `)\s*(` + pdfMetadataString + `)\s*\]`)
var pdfMetadataName = regexp.MustCompile(`/UF\s*(` + pdfMetadataString + `)|/F\s*(` + pdfMetadataString + `)`)
var pdfMetadataFileSpec = regexp.MustCompile(`/Type\s*/Filespec\b`)
var pdfMetadataEmbeddedDictionary = regexp.MustCompile(`/EF\s*<<`)
var pdfMetadataRawInfo = regexp.MustCompile(`/(Title|Author|Subject|Keywords|Creator|Producer|CreationDate|ModDate)\s*(` + pdfMetadataString + `)`)

type pdfMetadataStructure struct {
	header                                                                                        []byte
	objects, startxref, xref, xrefStream, byteRanges, sigFields, sigObjects, embedded, forms, xfa int
	permissions                                                                                   int64
	trailerIDs                                                                                    map[string]bool
	fingerprints                                                                                  []string
	attachments                                                                                   map[string]bool
	infoReferences                                                                                map[string]bool
	rawInfo                                                                                       map[string][]string
}

func readPDFMetadataStructure(ctx context.Context, file *os.File) (pdfMetadataStructure, error) {
	fields := pdfMetadataStructure{
		trailerIDs: make(map[string]bool), attachments: make(map[string]bool),
		infoReferences: make(map[string]bool), rawInfo: make(map[string][]string),
	}
	buf := make([]byte, 256<<10)
	remain := 0
	for {
		if err := ctx.Err(); err != nil {
			return fields, err
		}
		n, err := io.ReadFull(file, buf[remain:])
		if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
			return fields, err
		}
		data := buf[:remain+n]
		if fields.header == nil {
			fields.header = bytes.Clone(data[:min(len(data), 4096)])
		}
		advance := len(data)
		if err == nil {
			advance -= pdfMetadataOverlap
		}
		count := func(pattern *regexp.Regexp) int {
			matches := pattern.FindAllIndex(data, -1)
			return sort.Search(len(matches), func(i int) bool { return matches[i][0] >= advance })
		}
		fields.objects += count(pdfMetadataObject)
		fields.startxref += count(pdfMetadataStartxref)
		fields.xref += count(pdfMetadataClassicXref)
		streams := count(pdfMetadataXrefStream)
		fields.xrefStream += streams
		fields.byteRanges += count(pdfMetadataByteRange)
		fields.sigFields += count(pdfMetadataSignatureField)
		fields.sigObjects += count(pdfMetadataSignatureObject)
		fields.embedded += count(pdfMetadataEmbeddedFile)
		fields.forms += count(pdfMetadataAcroForm)
		fields.xfa += count(pdfMetadataXFA)
		for _, loc := range pdfMetadataTrailer.FindAllIndex(data, -1) {
			if loc[0] < advance {
				fields.putTrailerID(data[loc[0]:loc[1]])
			}
		}
		if streams > 0 {
			for _, loc := range pdfMetadataXrefDictionary.FindAllIndex(data, -1) {
				dictionary := data[loc[0]:loc[1]]
				if loc[0] < advance && pdfMetadataXrefStream.Match(dictionary) {
					fields.putTrailerID(dictionary)
				}
			}
		}
		for _, match := range pdfMetadataPermission.FindAllSubmatchIndex(data, -1) {
			if match[0] >= advance {
				break
			}
			start, end := match[2], match[3]
			if start < 0 {
				start, end = match[4], match[5]
			}
			fields.permissions, _ = strconv.ParseInt(string(data[start:end]), 10, 32)
		}
		fields.collectAttachments(data, advance)
		if err != nil {
			break
		}
		remain = copy(buf, data[advance:])
	}
	if len(fields.infoReferences) > 0 {
		if err := fields.readRawInfo(ctx, file); err != nil {
			return fields, err
		}
	}
	return fields, nil
}

func (s *pdfMetadataStructure) putTrailerID(data []byte) {
	if info := pdfMetadataInfoReference.FindSubmatch(data); info != nil {
		s.infoReferences[strings.Join(strings.Fields(string(info[1])), " ")] = true
	}
	match := pdfMetadataID.FindSubmatch(data)
	if match == nil {
		return
	}
	first, second := pdfMetadataStringBytes(match[1]), pdfMetadataStringBytes(match[2])
	prettify := func(token, raw []byte) string {
		if token[0] == '<' {
			return "<" + hex.EncodeToString(raw) + ">"
		}
		return pdfMetadataText(raw)
	}
	s.trailerIDs[prettify(match[1], first)+" / "+prettify(match[2], second)] = true
	s.fingerprints = nil
	if len(first) == 16 && !bytes.Equal(first, make([]byte, 16)) {
		s.fingerprints = append(s.fingerprints, hex.EncodeToString(first))
		if len(second) == 16 && !bytes.Equal(second, first) && !bytes.Equal(second, make([]byte, 16)) {
			s.fingerprints = append(s.fingerprints, hex.EncodeToString(second))
		}
	}
}

// Only read raw metadata from dictionaries identified by a trailer's /Info
// reference. A scan for arbitrary /Author tokens can expose page content.
func (s *pdfMetadataStructure) readRawInfo(ctx context.Context, file *os.File) error {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	buf := make([]byte, 256<<10)
	remain := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.ReadFull(file, buf[remain:])
		if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
			return err
		}
		data := buf[:remain+n]
		advance := len(data)
		if err == nil {
			advance -= pdfMetadataOverlap
		}
		for _, loc := range pdfMetadataXrefDictionary.FindAllIndex(data, -1) {
			if loc[0] >= advance {
				break
			}
			dictionary := data[loc[0]:loc[1]]
			objectID := strings.Join(strings.Fields(string(pdfMetadataObjectID.Find(dictionary))), " ")
			if !s.infoReferences[objectID] {
				continue
			}
			for _, entry := range pdfMetadataRawInfo.FindAllSubmatch(dictionary, -1) {
				key, value := string(entry[1]), normalizedMetadataValue(pdfMetadataText(pdfMetadataStringBytes(entry[2])))
				if value == "" {
					continue
				}
				if !slices.Contains(s.rawInfo[key], value) && len(s.rawInfo[key]) < 8 {
					s.rawInfo[key] = append(s.rawInfo[key], value)
				}
			}
		}
		if err != nil {
			return nil
		}
		remain = copy(buf, data[advance:])
	}
}

func (s *pdfMetadataStructure) collectAttachments(data []byte, advance int) {
	for _, loc := range pdfMetadataFileSpec.FindAllIndex(data, -1) {
		if loc[0] >= advance {
			break
		}
		start := bytes.LastIndex(data[max(0, loc[0]-2200):loc[0]], []byte("<<"))
		if start < 0 {
			continue
		}
		start += max(0, loc[0]-2200)
		end := bytes.Index(data[loc[1]:min(len(data), loc[1]+2200)], []byte(">>"))
		if end < 0 {
			continue
		}
		dictionary := data[start : loc[1]+end]
		// Filespec also represents external links. Only expose embedded attachments.
		if !pdfMetadataEmbeddedDictionary.Match(dictionary) {
			continue
		}
		var name, fallback string
		for _, match := range pdfMetadataName.FindAllSubmatch(dictionary, -1) {
			if len(match[1]) != 0 {
				name = pdfMetadataText(pdfMetadataStringBytes(match[1]))
			} else if len(match[2]) != 0 {
				fallback = pdfMetadataText(pdfMetadataStringBytes(match[2]))
			}
		}
		if name == "" {
			name = fallback
		}
		if name = pdfMetadataAttachmentName(name); name != "" {
			s.attachments[name] = true
		}
	}
}

func (s pdfMetadataStructure) put(fields map[string]string) {
	boolean := func(value bool) string {
		if value {
			return "是"
		}
		return "否"
	}
	fields["pdf_object_count"] = strconv.Itoa(s.objects)
	fields["pdf_startxref_count"] = strconv.Itoa(s.startxref)
	fields["pdf_incremental_update_count"] = strconv.Itoa(max(0, s.startxref-1))
	fields["pdf_linearized"] = boolean(pdfMetadataLinearized.Match(s.header))
	fields["pdf_has_acroform"] = boolean(s.forms > 0)
	fields["pdf_has_xfa"] = boolean(s.xfa > 0)
	fields["pdf_signature_count"] = strconv.Itoa(max(s.sigFields, s.sigObjects, s.byteRanges))
	fields["pdf_byterange_signature_count"] = strconv.Itoa(s.byteRanges)
	fields["pdf_embedded_file_count"] = strconv.Itoa(max(s.embedded, len(s.attachments)))
	putMetadata(fields, "pdf_embedded_file_names", summarizePDFMetadataValues(s.attachments, 40))
	putMetadata(fields, "pdf_trailer_id", summarizePDFMetadataValues(s.trailerIDs, 8))
	xrefs := []string{}
	if s.xref > 0 {
		xrefs = append(xrefs, "传统 xref 表")
	}
	if s.xrefStream > 0 {
		xrefs = append(xrefs, "XRef 对象流")
	}
	if len(xrefs) == 0 {
		xrefs = append(xrefs, "未识别")
	}
	fields["pdf_xref_type"] = strings.Join(xrefs, "；")
	if len(s.fingerprints) > 0 {
		fields["fingerprints"] = strings.Join(s.fingerprints, "；")
	} else {
		fingerprint := md5.Sum(s.header[:min(len(s.header), 1024)]) // Same document identifier as PDF.js.
		fields["fingerprints"] = hex.EncodeToString(fingerprint[:])
	}
}

func pdfMetadataAttachmentName(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	if value == "" {
		return ""
	}
	return filepath.Base(value)
}

var pdfMetadataAttachmentLine = regexp.MustCompile(`^\s*[0-9]+:\s+(.*)$`)

func putPDFMetadataAttachments(ctx context.Context, fields map[string]string, path string, structure pdfMetadataStructure) error {
	output, err := runPDFMetadataTool(ctx, "pdfdetach", "-enc", "UTF-8", "-list", path)
	if err != nil {
		return err
	}
	count := 0
	for _, line := range strings.Split(string(output), "\n") {
		match := pdfMetadataAttachmentLine.FindStringSubmatch(line)
		if match != nil {
			count++
			if name := pdfMetadataAttachmentName(match[1]); name != "" {
				structure.attachments[name] = true
			}
		}
	}
	fields["pdf_embedded_file_count"] = strconv.Itoa(max(structure.embedded, count, len(structure.attachments)))
	putMetadata(fields, "pdf_embedded_file_names", summarizePDFMetadataValues(structure.attachments, 40))
	return nil
}

func summarizePDFMetadataValues(values map[string]bool, limit int) string {
	list := make([]string, 0, len(values))
	for value := range values {
		list = append(list, value)
	}
	sort.Strings(list)
	if len(list) > limit {
		return fmt.Sprintf("%s；...共%d项", strings.Join(list[:limit], "；"), len(list))
	}
	return strings.Join(list, "；")
}

func pdfMetadataStringBytes(token []byte) []byte {
	inner := token[1 : len(token)-1]
	if token[0] == '<' {
		digits := bytes.Join(bytes.Fields(inner), nil)
		if len(digits)%2 == 1 {
			digits = append(digits, '0')
		}
		raw := make([]byte, hex.DecodedLen(len(digits)))
		length, _ := hex.Decode(raw, digits)
		return raw[:length]
	}
	raw := make([]byte, 0, len(inner))
	for i := 0; i < len(inner); i++ {
		b := inner[i]
		if b != '\\' || i+1 == len(inner) {
			raw = append(raw, b)
			continue
		}
		i++
		switch b = inner[i]; b {
		case '\n':
			continue
		case '\r':
			if i+1 < len(inner) && inner[i+1] == '\n' {
				i++
			}
			continue
		case 'n':
			b = '\n'
		case 'r':
			b = '\r'
		case 't':
			b = '\t'
		case 'f':
			b = '\f'
		case 'b':
			b = '\b'
		default:
			if b >= '0' && b <= '7' {
				end := min(i+3, len(inner))
				value := int(b - '0')
				for i+1 < end && inner[i+1] >= '0' && inner[i+1] <= '7' {
					i++
					value = value*8 + int(inner[i]-'0')
				}
				b = byte(value)
			}
		}
		raw = append(raw, b)
	}
	return raw
}

func pdfMetadataText(data []byte) string {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		order = binary.BigEndian
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		order = binary.LittleEndian
	}
	if order != nil {
		units := make([]uint16, 0, len(data)/2-1)
		for i := 2; i+1 < len(data); i += 2 {
			units = append(units, order.Uint16(data[i:i+2]))
		}
		return string(utf16.Decode(units))
	}
	if utf8.Valid(data) {
		return string(data)
	}
	runes := make([]rune, len(data))
	for index, b := range data {
		runes[index] = rune(b)
	}
	return string(runes)
}
