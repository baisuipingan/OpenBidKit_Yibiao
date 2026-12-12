package render

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
)

// TrimHTMLFrame processes only the 2x document canvases produced by renderHTMLFrame.
// A nil result leaves the source bytes and dimensions untouched.
func TrimHTMLFrame(data []byte, checkLayout bool) (*Image, error) {
	const scale = 2
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 1240*scale {
		return nil, nil
	}
	switch cfg.Height {
	case 698 * scale, 827 * scale, 1240 * scale, 1653 * scale:
	default:
		return nil, nil
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	// Chromium normally emits opaque RGB. Composite transparency onto the
	// same white background as Word before testing for unpainted margins.
	rgb, ok := src.(*image.RGBA)
	if !ok {
		rgb = image.NewRGBA(src.Bounds())
		draw.Draw(rgb, rgb.Bounds(), image.White, image.Point{}, draw.Src)
		draw.Draw(rgb, rgb.Bounds(), src, image.Point{}, draw.Over)
	}
	bounds := rgb.Bounds()
	ink := paintedBounds(rgb)
	if ink.Empty() {
		if checkLayout {
			return nil, &LayoutIssues{Issues: []string{"截图画布没有可见内容，请检查文字和图形颜色"}}
		}
		return nil, nil
	}
	if checkLayout && (ink.Dy()*100 < bounds.Dy()*45 || ink.Dx()*2 < bounds.Dx()) {
		msg := fmt.Sprintf("画布留白过多，图文宽度占 %d%%、高度占 %d%%。请放大文字和节点、调整分行或改用更合适的画幅，勿添加空框或无关内容。",
			ink.Dx()*100/bounds.Dx(), ink.Dy()*100/bounds.Dy())
		return nil, &LayoutIssues{Issues: []string{msg}}
	}
	// Normal 40px frame padding is intentional. Only compact sparse figures,
	// leaving a 16 CSS pixel safety margin and whole CSS pixel dimensions.
	if ink.Dx()*100 >= bounds.Dx()*80 && ink.Dy()*100 >= bounds.Dy()*80 {
		return nil, nil
	}
	crop := ink.Inset(-16 * scale).Intersect(bounds)
	crop.Min.X &^= 1
	crop.Min.Y &^= 1
	crop.Max.X = (crop.Max.X + 1) &^ 1
	crop.Max.Y = (crop.Max.Y + 1) &^ 1
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, rgb.SubImage(crop)); err != nil {
		return nil, err
	}
	return &Image{
		Data: buf.Bytes(), Width: crop.Dx() / scale, Height: crop.Dy() / scale,
		AspectRatio: float64(crop.Dx()) / float64(crop.Dy()), MimeType: "image/png",
	}, nil
}

// Preserve even faint lines, isolated labels and thin arrows. Only pure white
// outside the union of all painted pixels may be removed.
func paintedBounds(img *image.RGBA) image.Rectangle {
	b := img.Bounds()
	box := image.Rectangle{Min: b.Max, Max: b.Min}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := img.Pix[(y-b.Min.Y)*img.Stride:][:b.Dx()*4]
		for i := 0; i < len(row); i += 4 {
			if row[i] == 255 && row[i+1] == 255 && row[i+2] == 255 {
				continue
			}
			x := b.Min.X + i/4
			box.Min.X = min(box.Min.X, x)
			box.Min.Y = min(box.Min.Y, y)
			box.Max.X = max(box.Max.X, x+1)
			box.Max.Y = y + 1
		}
	}
	return box
}
