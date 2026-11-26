package openxml

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// RestrictedBodyAssetReferences reads existing project image names even if the
// old section has formatting errors. The repaired body still uses full validation.
func RestrictedBodyAssetReferences(stored string) []string {
	fragment, marked := strings.CutPrefix(stored, RestrictedBodyPrefix)
	if !marked {
		return nil
	}
	context := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(fragment), context)
	if err != nil {
		return nil
	}
	var refs []string
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Namespace == "" && node.DataAtom == atom.Img {
			if ref := attrValue(node, "data-yb-asset-ref"); localFigureReference(ref) {
				refs = append(refs, ref)
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	for _, node := range nodes {
		visit(node)
	}
	return refs
}
