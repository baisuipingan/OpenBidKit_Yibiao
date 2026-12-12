package render

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
)

func TestTrimHTMLFrame(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 2480, 1654))
	draw.Draw(frame, frame.Bounds(), image.White, image.Point{}, draw.Src)
	encode := func() []byte {
		var buf bytes.Buffer
		if err := png.Encode(&buf, frame); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	if got, err := TrimHTMLFrame(encode(), false); got != nil || err != nil {
		t.Fatal("blank frame must not be cropped")
	}
	draw.Draw(frame, image.Rect(128, 133, 2192, 620), image.Black, image.Point{}, draw.Src)
	data := encode()
	var issues *LayoutIssues
	if _, err := TrimHTMLFrame(data, true); !errors.As(err, &issues) || !strings.Contains(err.Error(), "留白") {
		t.Fatalf("expected actionable whitespace feedback, got %v", err)
	}
	got, err := TrimHTMLFrame(data, false)
	if err != nil || got == nil || got.Width != 1064 || got.Height != 276 {
		t.Fatalf("wrong logical dimensions or error: %v", err)
	}
	dst, err := png.Decode(bytes.NewReader(got.Data))
	if err != nil || dst.Bounds() != image.Rect(0, 0, 2128, 552) || paintedBounds(dst.(*image.RGBA)) != image.Rect(32, 33, 2096, 520) {
		t.Fatal("lost 2x resolution, content or safety margin")
	}
	frame.SetRGBA(0, 0, color.RGBA{254, 254, 254, 255})
	frame.SetRGBA(2479, 1653, color.RGBA{254, 254, 254, 255})
	if got, err := TrimHTMLFrame(encode(), true); got != nil || err != nil {
		t.Fatal("isolated faint marks at both edges must be preserved")
	}
	draw.Draw(frame, frame.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(frame, image.Rect(80, 80, 2080, 1600), image.Black, image.Point{}, draw.Src)
	if got, err := TrimHTMLFrame(encode(), true); got != nil || err != nil {
		t.Fatal("normally spaced diagrams must keep the original canvas")
	}
}
