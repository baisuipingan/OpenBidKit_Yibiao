package docparse

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// An EmbeddedImage is a unique image referenced by the Markdown.
type EmbeddedImage struct {
	Reference string
	MIME      string
	Data      []byte
}

// ToMarkdownWithImages preserves main-document image references in Word files.
func ToMarkdownWithImages(ctx context.Context, source string) (*Result, []EmbeddedImage, error) {
	switch strings.ToLower(filepath.Ext(source)) {
	case ".docx":
		return parseDocxDocument(ctx, source, true)
	case ".doc", ".wps":
		dir, err := os.MkdirTemp("", "milobid-original-word-*")
		if err != nil {
			return nil, nil, err
		}
		defer os.RemoveAll(dir)
		word, err := ConvertLegacyDocx(ctx, source, dir)
		if err != nil {
			return nil, nil, err
		}
		result, images, err := parseDocxDocument(ctx, word, true)
		if err == nil {
			result.ParserLabel = "libreoffice"
		}
		return result, images, err
	default:
		result, err := ToMarkdown(ctx, source)
		return result, nil, err
	}
}

const (
	wordDrawing             = "http://schemas.openxmlformats.org/drawingml/2006/main"
	strictWordDrawing       = "http://purl.oclc.org/ooxml/drawingml/main"
	wordVML                 = "urn:schemas-microsoft-com:vml"
	wordRelationships       = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	strictWordRelationships = "http://purl.oclc.org/ooxml/officeDocument/relationships"
	wordMarkupCompatibility = "http://schemas.openxmlformats.org/markup-compatibility/2006"
	wordImageByteLimit      = 20 << 20
	wordImageTotalLimit     = 64 << 20
)

type docxMedia struct {
	zip           *zip.ReadCloser
	byID          map[string]docxImageRelationship
	byPart        map[string]string
	byRef         map[string]bool
	images        []EmbeddedImage
	total         int
	fallbackDepth int
	choiceDepth   int
	choices       map[int]bool
}

type docxImageRelationship struct {
	ID     string `xml:"Id,attr"`
	Target string `xml:"Target,attr"`
	Type   string `xml:"Type,attr"`
	Mode   string `xml:"TargetMode,attr"`
}

func newDocxMedia(archive *zip.ReadCloser) (*docxMedia, error) {
	images := &docxMedia{
		zip: archive, byID: make(map[string]docxImageRelationship), byPart: make(map[string]string),
		byRef: make(map[string]bool), fallbackDepth: -1, choiceDepth: -1, choices: make(map[int]bool),
	}
	stream, err := archive.Open("word/_rels/document.xml.rels")
	if os.IsNotExist(err) {
		return images, nil
	}
	if err != nil {
		return nil, err
	}
	defer stream.Close()

	var list struct {
		XMLName       xml.Name                `xml:"http://schemas.openxmlformats.org/package/2006/relationships Relationships"`
		Relationships []docxImageRelationship `xml:"http://schemas.openxmlformats.org/package/2006/relationships Relationship"`
	}
	if err := xml.NewDecoder(io.LimitReader(stream, 4<<20)).Decode(&list); err != nil {
		return nil, fmt.Errorf("读取 Word 图片关系失败: %w", err)
	}
	for _, item := range list.Relationships {
		if item.ID != "" && (item.Type == wordRelationships+"/image" || item.Type == strictWordRelationships+"/image") {
			if _, duplicate := images.byID[item.ID]; duplicate {
				return nil, fmt.Errorf("Word 图片关系 ID 重复: %s", item.ID)
			}
			images.byID[item.ID] = item
		}
	}
	return images, nil
}

func (m *docxMedia) reference(element xml.StartElement, depth int) (string, error) {
	if m.fallbackDepth >= 0 {
		return "", nil
	}
	if element.Name.Space == wordMarkupCompatibility {
		switch element.Name.Local {
		case "AlternateContent":
			m.choices[depth] = false
		case "Choice":
			if m.choices[depth-1] {
				m.fallbackDepth = depth
			} else {
				m.choiceDepth = depth
			}
		case "Fallback":
			if m.choices[depth-1] {
				m.fallbackDepth = depth
			}
		}
		return "", nil
	}
	var name string
	switch element.Name.Space {
	case wordDrawing, strictWordDrawing:
		if element.Name.Local == "blip" {
			name = "embed"
		}
	case wordVML:
		if element.Name.Local == "imagedata" {
			name = "id"
		}
	}
	if name == "" {
		return "", nil
	}
	for _, attr := range element.Attr {
		if attr.Name.Local != name || (attr.Name.Space != wordRelationships && attr.Name.Space != strictWordRelationships) {
			continue
		}
		ref, err := m.imageRef(attr.Value)
		if err != nil || ref == "" {
			return "", err
		}
		if m.choiceDepth >= 0 {
			m.choices[m.choiceDepth-1] = true
		}
		return ref, nil
	}
	return "", nil
}

func (m *docxMedia) end(element xml.EndElement, depth int) {
	if m.fallbackDepth == depth {
		m.fallbackDepth = -1
	}
	if m.choiceDepth == depth {
		m.choiceDepth = -1
	}
	if element.Name == (xml.Name{Space: wordMarkupCompatibility, Local: "AlternateContent"}) {
		delete(m.choices, depth)
	}
}

func (m *docxMedia) imageRef(id string) (string, error) {
	relationship, ok := m.byID[id]
	if !ok {
		return "", fmt.Errorf("Word 中的图片引用 %s 缺少图片关系", id)
	}
	if strings.EqualFold(relationship.Mode, "External") {
		return "", nil
	}
	part, err := safeWordImagePart(relationship.Target)
	if err != nil {
		return "", err
	}
	if ref := m.byPart[part]; ref != "" {
		return ref, nil
	}
	stream, err := m.zip.Open(part)
	if err != nil {
		return "", fmt.Errorf("Word 内嵌图片 %s 缺失或无法读取", path.Base(part))
	}
	defer stream.Close()
	data, err := io.ReadAll(io.LimitReader(stream, wordImageByteLimit+1))
	if err != nil {
		return "", fmt.Errorf("读取 Word 内嵌图片失败: %w", err)
	}
	if len(data) > wordImageByteLimit {
		return "", fmt.Errorf("Word 内嵌图片 %s 超过 20 MB", path.Base(part))
	}
	mime, ext := identifyDocxImage(data)
	if ext == "" {
		return "", fmt.Errorf("Word 内嵌图片 %s 的格式不受支持或文件损坏", path.Base(part))
	}
	sum := sha256.Sum256(data)
	ref := fmt.Sprintf("original-images/%x%s", sum, ext)
	if !m.byRef[ref] {
		if m.total+len(data) > wordImageTotalLimit {
			return "", errors.New("Word 内嵌图片总量超过 64 MB")
		}
		m.byRef[ref] = true
		m.total += len(data)
		m.images = append(m.images, EmbeddedImage{Reference: ref, MIME: mime, Data: data})
	}
	m.byPart[part] = ref
	return ref, nil
}

func safeWordImagePart(raw string) (string, error) {
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "" || target.Host != "" || target.RawQuery != "" ||
		target.Fragment != "" || strings.ContainsAny(target.Path, "\\\x00") {
		return "", errors.New("Word 内嵌图片关系指向无效位置")
	}
	cleaned := path.Clean(strings.TrimPrefix(target.Path, "/"))
	if !strings.HasPrefix(target.Path, "/") {
		cleaned = path.Join("word", cleaned)
	}
	// OpenXmlHelper writes image parts under package-level media/. Office
	// documents also commonly store them relative to word/document.xml.
	if (!strings.HasPrefix(cleaned, "word/") && !strings.HasPrefix(cleaned, "media/")) || !filepath.IsLocal(cleaned) {
		return "", errors.New("Word 内嵌图片关系超出文档范围")
	}
	return cleaned, nil
}

func identifyDocxImage(data []byte) (string, string) {
	mime := http.DetectContentType(data)
	switch mime {
	case "image/png":
		return mime, ".png"
	case "image/jpeg":
		return mime, ".jpg"
	case "image/gif":
		return mime, ".gif"
	case "image/bmp":
		return mime, ".bmp"
	case "image/webp":
		return mime, ".webp"
	}
	if len(data) >= 8 && (string(data[:4]) == "II*\x00" || string(data[:4]) == "MM\x00*") {
		return "image/tiff", ".tiff"
	}
	return "", ""
}
