package duplicate

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
)

const wordMainNamespace = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
const wordStrictNamespace = "http://purl.oclc.org/ooxml/wordprocessingml/main"

var coreMetadata = map[string]string{
	"title": "title", "subject": "subject", "creator": "author", "lastModifiedBy": "last_modified_by",
	"revision": "revision", "created": "created", "modified": "modified", "lastPrinted": "last_printed",
	"keywords": "keywords", "category": "category", "description": "description", "contentStatus": "content_status",
	"contentType": "content_type", "identifier": "identifier", "language": "language", "version": "document_version",
}

var appMetadata = map[string]string{
	"Application": "application", "AppVersion": "app_version", "Company": "company", "Manager": "manager",
	"Template": "template", "Pages": "pages", "Words": "words", "Characters": "characters",
	"CharactersWithSpaces": "characters_with_spaces", "Lines": "lines", "Paragraphs": "paragraphs", "TotalTime": "total_time",
	"PresentationFormat": "presentation_format", "Slides": "slides", "Notes": "notes", "HiddenSlides": "hidden_slides",
	"MMClips": "multimedia_clips", "DocSecurity": "doc_security", "SharedDoc": "shared_doc", "LinksUpToDate": "links_up_to_date",
	"HyperlinksChanged": "hlinks_changed", "ScaleCrop": "scale_crop", "HeadingPairs": "heading_pairs", "TitlesOfParts": "titles_of_parts",
}

func readWordMetadata(ctx context.Context, filename string) (map[string]string, error) {
	doc, err := zip.OpenReader(filename)
	if err != nil {
		return nil, err
	}
	defer doc.Close()
	fields := make(map[string]string)
	for _, part := range []struct {
		name string
		keys map[string]string
	}{
		{"docProps/core.xml", coreMetadata}, {"docProps/app.xml", appMetadata}, {"docProps/custom.xml", nil},
	} {
		source, err := doc.Open(part.name)
		if os.IsNotExist(err) {
			continue
		}
		if err == nil {
			err = readWordProperties(source, fields, part.keys)
			_ = source.Close()
		}
		if err != nil {
			appendMetadataError(fields, fmt.Sprintf("%s：%v", part.name, err))
		}
	}
	if err := recordWordRSIDs(ctx, doc, fields); err != nil {
		appendMetadataError(fields, err.Error())
	}
	return fields, nil
}

func readWordProperties(source io.Reader, fields map[string]string, keys map[string]string) error {
	const maxPropertyPart = 8 << 20
	decoder := xml.NewDecoder(io.LimitReader(source, maxPropertyPart))
	depth := 0
	var key string
	var value strings.Builder
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch node := token.(type) {
		case xml.StartElement:
			depth++
			if depth == 2 {
				key = keys[node.Name.Local]
				if keys == nil && node.Name.Local == "property" {
					if name := strings.TrimSpace(imageAttr(node.Attr, "name")); name != "" {
						key = "custom:" + name
					}
				}
				value.Reset()
			}
		case xml.CharData:
			if key != "" {
				value.Write(node)
			}
		case xml.EndElement:
			if depth == 2 && key != "" {
				text := strings.TrimSpace(value.String())
				if key == "total_time" {
					if _, err := strconv.ParseUint(text, 10, 64); err == nil {
						text += " 分钟"
					}
				}
				putMetadata(fields, key, text)
				key = ""
			}
			if depth > 2 && key != "" && strings.TrimSpace(value.String()) != "" {
				value.WriteString(" ")
			}
			depth--
		}
	}
}

func recordWordRSIDs(ctx context.Context, doc *zip.ReadCloser, fields map[string]string) error {
	all := make(map[string]bool)
	root := ""
	for _, entry := range doc.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		part := strings.ToLower(entry.Name)
		if strings.HasPrefix(part, "word/") && strings.HasSuffix(part, ".xml") {
			value, err := readWordPartRSIDs(entry, all)
			if err != nil {
				appendMetadataError(fields, fmt.Sprintf("%s：%v", entry.Name, err))
			}
			if root == "" || (value != "" && part == "word/settings.xml") {
				root = value
			}
		}
	}
	values := make([]string, 0, len(all))
	for value := range all {
		values = append(values, value)
	}
	slices.Sort(values)
	putMetadata(fields, "word_rsid_root", root)
	fields["word_rsid_count"] = strconv.Itoa(len(values))
	if len(values) > 0 {
		fields["word_rsid_values"] = strings.Join(values[:min(len(values), 80)], "；")
		if len(values) > 80 {
			fields["word_rsid_values"] += fmt.Sprintf("；另有 %d 项", len(values)-80)
		}
		hash := sha256.Sum256([]byte(strings.Join(values, "\n")))
		fields["word_rsid_fingerprint"] = hex.EncodeToString(hash[:])
	}
	return nil
}

func readWordPartRSIDs(entry *zip.File, found map[string]bool) (string, error) {
	const maxWordPart = 64 << 20
	if entry.UncompressedSize64 > maxWordPart {
		return "", fmt.Errorf("文件部分过大，无法检查编辑会话 ID")
	}
	body, err := entry.Open()
	if err != nil {
		return "", err
	}
	defer body.Close()
	d := xml.NewDecoder(body)
	root := ""
	for {
		token, err := d.Token()
		if err == io.EOF {
			return root, nil
		}
		if err != nil {
			return root, err
		}
		element, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		wordElement := isWordMetadataName(element.Name)
		elementName := strings.ToLower(element.Name.Local)
		for _, attr := range element.Attr {
			if !isWordMetadataName(attr.Name) && !(wordElement && attr.Name.Space == "") {
				continue
			}
			attrName := strings.ToLower(attr.Name.Local)
			isRoot := attrName == "rsidroot" || (wordElement && elementName == "rsidroot" && attrName == "val")
			isRSID := strings.HasPrefix(attrName, "rsid") || (wordElement && elementName == "rsid" && attrName == "val") || isRoot
			if isRSID && len(attr.Value) <= 16 {
				if _, err := strconv.ParseUint(attr.Value, 16, 64); err == nil {
					id := strings.ToUpper(attr.Value)
					found[id] = true
					if isRoot && root == "" {
						root = id
					}
				}
			}
		}
	}
}

func isWordMetadataName(name xml.Name) bool {
	return name.Space == wordMainNamespace || name.Space == wordStrictNamespace
}

func hasZipHeader(file *os.File) bool {
	var header [4]byte
	_, err := file.ReadAt(header[:], 0)
	return err == nil && header == [4]byte{'P', 'K', 3, 4}
}
