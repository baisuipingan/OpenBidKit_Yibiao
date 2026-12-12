package export

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// TechnicalCheck applies only to the technical volume, never to business originals.
type TechnicalCheck struct {
	Blind      bool
	Monochrome bool
	PageLimit  int
}

var (
	wordColor     = regexp.MustCompile(`(?:w:color w:val|w:color|w:fill|a:srgbClr val)="[A-Fa-f0-9]{6}"`)
	themeAttrs    = regexp.MustCompile(`\s+w:theme(?:Color|Fill|Shade|Tint|FillShade|FillTint)="[^"]*"`)
	personalProps = regexp.MustCompile(`(?s)<(dc:creator|cp:lastModifiedBy|dc:subject|dc:description|dc:title|cp:keywords|Company|Manager)>[^<]*</[^>]+>`)
	identityHint  = regexp.MustCompile(`(?:投标人(?:名称)?|编制单位|联系人|联系电话|法定代表人)[：:]\s*[^，。；\s_]{2,}|(?:有限责任公司|股份有限公司|有限公司)|1[3-9]\d{9}\b|[\w.+-]+@[\w.-]+\.[a-zA-Z]{2,}`)
)

func grayColor(attr []byte) []byte {
	i := len(attr) - 7
	rgb, _ := strconv.ParseUint(string(attr[i:i+6]), 16, 32)
	v := ((rgb>>16)*299 + ((rgb>>8)&255)*587 + (rgb&255)*114) / 1000
	return []byte(fmt.Sprintf("%s%02X%02X%02X\"", attr[:i], v, v, v))
}

func grayImage(data []byte) ([]byte, error) {
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 36000000 || (kind != "png" && kind != "jpeg") {
		return nil, fmt.Errorf("无法可靠灰度转换")
	}
	im, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	out := image.NewNRGBA(im.Bounds())
	for y := im.Bounds().Min.Y; y < im.Bounds().Max.Y; y++ {
		for x := im.Bounds().Min.X; x < im.Bounds().Max.X; x++ {
			c := color.NRGBAModel.Convert(im.At(x, y)).(color.NRGBA)
			v := uint8((299*int(c.R) + 587*int(c.G) + 114*int(c.B)) / 1000)
			out.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: v, A: c.A})
		}
	}
	var b bytes.Buffer
	if kind == "jpeg" {
		err = jpeg.Encode(&b, out, &jpeg.Options{Quality: 95})
	} else {
		err = png.Encode(&b, out)
	}
	return b.Bytes(), err
}

// Inspect text across run boundaries, preserving paragraph boundaries for matching.
func inspectPart(part string, data []byte) ([]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var text strings.Builder
	var findings []string
	var revision, hidden bool
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch v := token.(type) {
		case xml.StartElement:
			switch v.Name.Local {
			case "ins", "del", "comment", "moveFrom", "moveTo":
				revision = true
			case "vanish", "webHidden":
				hidden = true
			}
		case xml.EndElement:
			if v.Name.Local == "p" {
				text.WriteByte('\n')
			}
		case xml.CharData:
			text.Write(v)
		}
	}
	if revision {
		findings = append(findings, part+" 存在批注或修订，请清理后重新生成")
	}
	if hidden {
		findings = append(findings, part+" 含隐藏文字设置，需人工核实")
	}
	if identityHint.MatchString(text.String()) {
		findings = append(findings, part+" 检出疑似单位名称或联系方式，请核实身份信息")
	}
	return findings, nil
}

func checkTechnicalDOCX(ctx context.Context, data []byte, policy TechnicalCheck) ([]byte, []string, int, error) {
	var warnings []string
	if policy.Blind || policy.Monochrome {
		zr, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if e != nil {
			return nil, nil, 0, e
		}
		var output bytes.Buffer
		zw := zip.NewWriter(&output)
		for _, part := range zr.File {
			if err := ctx.Err(); err != nil {
				return nil, nil, 0, err
			}
			name := part.Name
			props := strings.HasPrefix(name, "docProps/") || strings.HasPrefix(name, "package/services/metadata/")
			isXML := strings.HasSuffix(name, ".xml") && (strings.HasPrefix(name, "word/") || props)
			media := strings.HasPrefix(name, "media/") || strings.HasPrefix(name, "word/media/") || strings.HasPrefix(name, "docProps/thumbnail.")
			if !isXML && !media {
				if err := zw.Copy(part); err != nil {
					return nil, nil, 0, err
				}
				continue
			}
			if part.UncompressedSize64 > 128<<20 {
				return nil, nil, 0, fmt.Errorf("文档部件过大，无法检查 %s", name)
			}
			reader, err := part.Open()
			if err != nil {
				return nil, nil, 0, err
			}
			body, err := io.ReadAll(reader)
			reader.Close()
			if err != nil {
				return nil, nil, 0, err
			}
			if isXML && policy.Monochrome {
				body = themeAttrs.ReplaceAll(body, nil)
				body = wordColor.ReplaceAllFunc(body, grayColor)
			}
			if media && (policy.Monochrome || policy.Blind) {
				// Grayscale conversion also strips raster metadata.
				if policy.Monochrome {
					gray, e := grayImage(body)
					if e != nil {
						warnings = append(warnings, name+" 需手工检查颜色及图片元数据")
					} else {
						body = gray
					}
				} else {
					warnings = append(warnings, name+" 需核实图片身份标识与元数据")
				}
			}
			if isXML && policy.Blind {
				if props {
					body = personalProps.ReplaceAll(body, nil)
				}
				findings, e := inspectPart(name, body)
				if e != nil {
					return nil, nil, 0, fmt.Errorf("检查 %s: %w", name, e)
				}
				warnings = append(warnings, findings...)
			}
			w, err := zw.Create(name)
			if err != nil {
				return nil, nil, 0, err
			}
			if _, err = w.Write(body); err != nil {
				return nil, nil, 0, err
			}
		}
		if err := zw.Close(); err != nil {
			return nil, nil, 0, err
		}
		data = output.Bytes()
	}
	pages := 0
	if policy.PageLimit > 0 {
		root, err := os.MkdirTemp("", "milobid-pages-*")
		if err == nil {
			defer os.RemoveAll(root)
			path := filepath.Join(root, "review.docx")
			if os.WriteFile(path, data, 0600) == nil {
				bounded, cancel := context.WithTimeout(ctx, 90*time.Second)
				pages, _ = measurePDFPageCount(bounded, root, path)
				cancel()
			}
		}
		if pages == 0 {
			warnings = append(warnings, "无法自动测量页数，请按规定的计页范围核对实际成品")
		}
		if pages > policy.PageLimit {
			warnings = append(warnings, fmt.Sprintf("整本测得 %d 页，超过 %d 页上限，请核对计页范围并调整", pages, policy.PageLimit))
		}
	}
	return data, warnings, pages, nil
}
