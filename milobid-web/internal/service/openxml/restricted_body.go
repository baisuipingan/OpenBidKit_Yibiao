package openxml

import (
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"milobid-web/internal/service/textutil"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// RestrictedBodyPrefix explicitly identifies a generated HTML section stored in
// the existing node content field. Unmarked content retains Markdown semantics.
const RestrictedBodyPrefix = "<!-- milobid:section-html-v1 -->\n"
const legacyRestrictedBodyPrefix = "<!-- yibiao:section-html-v1 -->\n"

type RestrictedBody struct {
	HTML       string
	Text       string
	AssetRefs  []string
	Paragraphs int
	Tables     int
	Figures    int
	Chars      int
}

// DecodeRestrictedBody recognizes and validates marked section text.
func DecodeRestrictedBody(content string) (RestrictedBody, bool, error) {
	raw, marked := strings.CutPrefix(content, RestrictedBodyPrefix)
	if !marked {
		raw, marked = strings.CutPrefix(content, legacyRestrictedBodyPrefix)
	}
	if !marked {
		return RestrictedBody{}, false, nil
	}
	body, err := ParseRestrictedBody(raw)
	return body, true, err
}

// EncodeRestrictedBody validates a generated fragment for storage without
// changing its paragraph, table, figure, or inline content order.
func EncodeRestrictedBody(source string) (string, error) {
	body, err := ParseRestrictedBody(source)
	if err != nil {
		return "", err
	}
	return RestrictedBodyPrefix + body.HTML, nil
}

// ParseRestrictedBody validates and normalizes the fragment shared by Word
// preview and export. Raw URLs and document-level controls are disallowed.
func ParseRestrictedBody(source string) (RestrictedBody, error) {
	source = textutil.StripCodeFence(source)
	context := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(source), context)
	if err != nil {
		return RestrictedBody{}, fmt.Errorf("解析正文 HTML：%w", err)
	}
	var body RestrictedBody
	var output, plain strings.Builder
	for _, node := range nodes {
		if node.Type == html.CommentNode || (node.Type == html.TextNode && strings.TrimSpace(node.Data) == "") {
			continue
		}
		switch node.DataAtom {
		case atom.P, atom.Ol, atom.Ul, atom.Table, atom.Figure:
		default:
			return RestrictedBody{}, errors.New("正文每块须为段落、列表、表格或配图")
		}
		if err := normalizeBodyNode(node, &body, &plain); err != nil {
			return RestrictedBody{}, err
		}
		output.WriteString("<!-- milobid:block -->\n")
		if err := html.Render(&output, node); err != nil {
			return RestrictedBody{}, err
		}
		output.WriteByte('\n')
	}
	body.Text = strings.TrimSpace(plain.String())
	if body.Text == "" && body.Figures == 0 {
		return RestrictedBody{}, errors.New("正文 HTML 为空")
	}
	body.HTML = output.String()
	body.Chars = utf8.RuneCountInString(body.Text)
	return body, nil
}

func normalizeBodyNode(node *html.Node, body *RestrictedBody, plain *strings.Builder) error {
	if node.Type == html.TextNode {
		plain.WriteString(node.Data)
		return nil
	}
	if node.Type != html.ElementNode || node.Namespace != "" {
		return errors.New("正文包含不受支持的 HTML 节点")
	}
	switch node.DataAtom {
	case atom.P:
		body.Paragraphs++
	case atom.Table:
		body.Tables++
	case atom.Figure:
		body.Figures++
		if err := validateBodyFigure(node); err != nil {
			return err
		}
	case atom.Img:
		if node.Parent == nil || node.Parent.DataAtom != atom.Figure {
			return errors.New("正文 img 必须位于 figure 中")
		}
		ref := attrValue(node, "data-yb-asset-ref")
		if !localFigureReference(ref) {
			return errors.New("正文配图须使用有效的项目图片资源引用")
		}
		body.AssetRefs = append(body.AssetRefs, ref)
	case atom.Ol, atom.Ul, atom.Li, atom.Caption, atom.Thead, atom.Tbody, atom.Tfoot,
		atom.Tr, atom.Th, atom.Td, atom.Figcaption, atom.Strong, atom.B, atom.Em, atom.I, atom.U, atom.Br, atom.Sub, atom.Sup:
	default:
		return fmt.Errorf("正文包含不受支持的 HTML 元素 %s", node.Data)
	}
	if err := normalizeBodyAttributes(node); err != nil {
		return err
	}
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		if child.Type == html.CommentNode {
			node.RemoveChild(child)
		} else if err := normalizeBodyNode(child, body, plain); err != nil {
			return err
		}
		child = next
	}
	switch node.DataAtom {
	case atom.P, atom.Li, atom.Caption, atom.Th, atom.Td, atom.Figcaption, atom.Br:
		plain.WriteByte('\n')
	}
	return nil
}

func normalizeBodyAttributes(node *html.Node) error {
	attributes := node.Attr[:0]
	for _, attr := range node.Attr {
		switch {
		case attr.Namespace != "":
			return errors.New("正文不支持带命名空间的 HTML 属性")
		case attr.Key == "id":
			// Section block IDs are not part of the generated body contract.
			continue
		case node.DataAtom == atom.Img && (attr.Key == "alt" || attr.Key == "data-yb-asset-ref"):
		case node.DataAtom == atom.Figure && attr.Key == "data-yb-size":
		case node.DataAtom == atom.Figure && attr.Key == "data-yb-fit" && (attr.Val == "cover" || attr.Val == "contain"):
		case node.DataAtom == atom.Table && attr.Key == "data-yb-preset":
			switch attr.Val {
			case "plain", "headerRow", "headerColumn", "headerRowAndColumn", "imageText", "threeImages", "fourImages", "twoImages":
			default:
				return errors.New("正文表格样式不受支持")
			}
		case (node.DataAtom == atom.Th || node.DataAtom == atom.Td) && (attr.Key == "colspan" || attr.Key == "rowspan"):
			span, err := strconv.Atoi(attr.Val)
			if err != nil || span < 1 || span > 100 {
				return errors.New("正文表格单元格合并范围无效")
			}
		case node.DataAtom == atom.Th && attr.Key == "scope" && (attr.Val == "col" || attr.Val == "row"):
		default:
			return fmt.Errorf("正文元素 %s 不支持属性 %s", node.Data, attr.Key)
		}
		attributes = append(attributes, attr)
	}
	node.Attr = attributes
	return nil
}

func validateBodyFigure(figure *html.Node) error {
	switch attrValue(figure, "data-yb-size") {
	case "square", "wide", "tall", "panorama":
	default:
		return errors.New("正文配图缺少有效的 data-yb-size")
	}
	images, captions := 0, 0
	for child := figure.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.CommentNode || (child.Type == html.TextNode && strings.TrimSpace(child.Data) == "") {
			continue
		}
		switch child.DataAtom {
		case atom.Img:
			images++
		case atom.Figcaption:
			captions++
		default:
			return errors.New("正文 figure 只支持直接的图片和图注")
		}
	}
	if images != 1 || captions > 1 {
		return errors.New("正文 figure 须包含一张图片及至多一条图注")
	}
	return nil
}

// RenameRestrictedBodyAssets updates only parsed image references in normalized section HTML.
func RenameRestrictedBodyAssets(stored string, names map[string]string) (string, error) {
	body, marked, err := DecodeRestrictedBody(stored)
	if err != nil || !marked {
		return stored, err
	}
	context := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(body.HTML), context)
	if err != nil {
		return "", err
	}
	var rename func(*html.Node)
	rename = func(node *html.Node) {
		if node.DataAtom == atom.Img {
			for index, attr := range node.Attr {
				if name := names[attr.Val]; attr.Key == "data-yb-asset-ref" && name != "" {
					node.Attr[index].Val = name
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			rename(child)
		}
	}
	var output strings.Builder
	output.WriteString(RestrictedBodyPrefix)
	for _, node := range nodes {
		rename(node)
		if err := html.Render(&output, node); err != nil {
			return "", err
		}
	}
	return output.String(), nil
}

func attrValue(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

func localFigureReference(reference string) bool {
	if reference == "" || strings.TrimSpace(reference) != reference || strings.ContainsAny(reference, "\x00\\:?#") ||
		path.IsAbs(reference) || path.Clean(reference) != reference || strings.HasPrefix(reference, "../") ||
		strings.Contains(reference, "..") || strings.ContainsFunc(reference, unicode.IsControl) {
		return false
	}
	switch strings.ToLower(path.Ext(reference)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".tiff", ".tif":
		return true
	default:
		return false
	}
}
