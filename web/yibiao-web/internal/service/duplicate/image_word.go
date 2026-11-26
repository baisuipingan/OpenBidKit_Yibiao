package duplicate

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/textutil"
)

func docxImages(ctx context.Context, filename string) ([]imageOccurrence, error) {
	doc, err := zip.OpenReader(filename)
	if err != nil {
		return nil, err
	}
	defer doc.Close()
	targets, err := listWordImageTargets(doc)
	if err != nil || len(targets) == 0 {
		return nil, err
	}
	source, err := doc.Open("word/document.xml")
	if err != nil {
		return nil, err
	}
	defer source.Close()

	decoder := xml.NewDecoder(source)
	images := []imageOccurrence{}
	var paragraph strings.Builder
	var headings []outlineCandidate
	var previous, style string
	depth, paragraphDepth, textDepth, fallbackDepth := 0, 0, 0, 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		token, err := decoder.Token()
		if err == io.EOF {
			return images, nil
		}
		if err != nil {
			return nil, err
		}
		switch node := token.(type) {
		case xml.StartElement:
			depth++
			if fallbackDepth > 0 {
				continue
			}
			switch node.Name.Local {
			case "Fallback":
				fallbackDepth = depth
			case "p":
				if paragraphDepth == 0 {
					paragraphDepth = depth
					style = ""
					paragraph.Reset()
				}
			case "t":
				if paragraphDepth > 0 {
					textDepth = depth
				}
			case "tab", "br":
				if paragraphDepth > 0 {
					paragraph.WriteByte(' ')
				}
			case "pStyle":
				if paragraphDepth > 0 {
					style = imageAttr(node.Attr, "val")
				}
			case "blip", "imagedata":
				relationship := imageAttr(node.Attr, "embed")
				if node.Name.Local == "imagedata" {
					relationship = imageAttr(node.Attr, "id")
				}
				target := targets[relationship]
				if target == "" {
					continue
				}
				location := ImageLocation{Index: len(images) + 1, Directory: imageDirectory(headings), PreviousSentence: previousImageText(previous, paragraph.String())}
				entry, err := doc.Open(target)
				if err != nil {
					images = append(images, imageOccurrence{location: location})
					continue
				}
				images = append(images, newImageOccurrence(entry, location))
				entry.Close()
			}
		case xml.CharData:
			if textDepth > 0 && fallbackDepth == 0 {
				paragraph.Write(node)
			}
		case xml.EndElement:
			if fallbackDepth > 0 {
				if fallbackDepth == depth {
					fallbackDepth = 0
				}
				depth--
				continue
			}
			if textDepth == depth {
				textDepth = 0
			}
			if paragraphDepth == depth {
				if value := strings.TrimSpace(paragraph.String()); value != "" {
					previous = value
					if heading := imageHeading(style, value); heading.level > 0 {
						for len(headings) > 0 && headings[len(headings)-1].level >= heading.level {
							headings = headings[:len(headings)-1]
						}
						headings = append(headings, heading)
					}
				}
				paragraphDepth = 0
				paragraph.Reset()
			}
			depth--
		}
	}
}

func listWordImageTargets(doc *zip.ReadCloser) (map[string]string, error) {
	rels, err := doc.Open("word/_rels/document.xml.rels")
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rels.Close()
	var relationships struct {
		Entries []struct {
			ID         string `xml:"Id,attr"`
			Target     string `xml:"Target,attr"`
			Type       string `xml:"Type,attr"`
			TargetMode string `xml:"TargetMode,attr"`
		} `xml:"Relationship"`
	}
	if err := xml.NewDecoder(rels).Decode(&relationships); err != nil {
		return nil, err
	}
	targets := make(map[string]string)
	for _, rel := range relationships.Entries {
		if strings.EqualFold(rel.TargetMode, "external") || !strings.HasSuffix(rel.Type, "/image") || rel.Target == "" {
			continue
		}
		if strings.HasPrefix(rel.Target, "/") {
			targets[rel.ID] = path.Clean(strings.TrimLeft(rel.Target, "/"))
		} else {
			targets[rel.ID] = path.Join("word", rel.Target)
		}
	}
	return targets, nil
}

func imageAttr(attrs []xml.Attr, name string) string {
	for _, attr := range attrs {
		if attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}

func imageHeading(style, text string) outlineCandidate {
	key := strings.ToLower(strings.ReplaceAll(style, " ", ""))
	if strings.HasPrefix(key, "heading") || strings.HasPrefix(key, "标题") {
		key = strings.TrimPrefix(strings.TrimPrefix(key, "heading"), "标题")
		if level, err := strconv.Atoi(key); err == nil && level >= 1 && level <= 6 {
			_, title, _ := splitOutlineNumber(text)
			return outlineCandidate{title: title, level: level}
		}
	}
	runes := []rune(text)
	if len(runes) > 0 && len(runes) <= 90 && !strings.ContainsRune("。！？；;", runes[len(runes)-1]) {
		if number, title, level := splitOutlineNumber(text); number != "" {
			return outlineCandidate{title: title, level: level}
		}
	}
	return outlineCandidate{}
}

func imageDirectory(headings []outlineCandidate) string {
	titles := make([]string, 0, len(headings))
	for _, heading := range headings {
		titles = append(titles, heading.title)
	}
	return strings.Join(titles, " > ")
}

func previousImageText(previous, prefix string) string {
	parts := outlineTenderBreak.Split(strings.TrimSpace(previous+"\n"+prefix), -1)
	for i := len(parts) - 1; i >= 0; i-- {
		if value := strings.TrimSpace(parts[i]); value != "" {
			return textutil.Truncate(value, 500)
		}
	}
	return ""
}
