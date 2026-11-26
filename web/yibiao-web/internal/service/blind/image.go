package blind

import (
	"archive/zip"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path"
	"strings"
)

type imageFact struct {
	Part       string  `json:"part"`
	Color      bool    `json:"color"`
	ColorRatio float64 `json:"color_ratio"`
}

func imageFactsForProfile(ctx context.Context, filename string, profile map[string]any) ([]imageFact, error) {
	imageProfile, _ := profile["image"].(map[string]any)
	checkColor, _ := imageProfile["check_color"].(bool)
	if !checkColor {
		return []imageFact{}, nil
	}
	return inspectImages(ctx, filename)
}

func inspectImages(ctx context.Context, filename string) ([]imageFact, error) {
	doc, err := zip.OpenReader(filename)
	if err != nil {
		return nil, err
	}
	defer doc.Close()
	facts := make([]imageFact, 0)
	for _, entry := range doc.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		part := strings.TrimLeft(strings.ReplaceAll(entry.Name, "\\", "/"), "/")
		ext := strings.ToLower(path.Ext(part))
		if entry.FileInfo().IsDir() || strings.HasPrefix(part, "docProps/") || ext != ".png" && ext != ".jpg" && ext != ".jpeg" {
			continue
		}
		source := readWordImage(entry)
		if source == nil {
			continue
		}
		ratio := imageColorRatio(source)
		facts = append(facts, imageFact{Part: part, Color: ratio >= .01, ColorRatio: math.Round(ratio*10000) / 10000})
	}
	return facts, nil
}

func readWordImage(entry *zip.File) image.Image {
	reader, err := entry.Open()
	if err != nil {
		return nil
	}
	config, _, err := image.DecodeConfig(reader)
	_ = reader.Close()
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 40_000_000 {
		return nil
	}
	reader, err = entry.Open()
	if err != nil {
		return nil
	}
	defer reader.Close()
	source, _, err := image.Decode(reader)
	if err != nil {
		return nil
	}
	return source
}

func imageColorRatio(source image.Image) float64 {
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	scale := math.Min(1, 2048/float64(max(width, height)))
	sampleWidth := max(1, int(math.Round(float64(width)*scale)))
	sampleHeight := max(1, int(math.Round(float64(height)*scale)))
	var opaque, colorful int
	for row := range sampleHeight {
		for col := range sampleWidth {
			x := bounds.Min.X + col*width/sampleWidth
			y := bounds.Min.Y + row*height/sampleHeight
			r, g, b, a := source.At(x, y).RGBA()
			if a < 128*257 {
				continue
			}
			opaque++
			if max(r, g, b)-min(r, g, b) > 40*257 {
				colorful++
			}
		}
	}
	if opaque == 0 {
		return 0
	}
	return float64(colorful) / float64(opaque)
}

func grayscaleDocx(ctx context.Context, filename string, facts []imageFact) (string, int, error) {
	targets := map[string]int{}
	for i, fact := range facts {
		if fact.Color {
			targets[fact.Part] = i
		}
	}
	if len(targets) == 0 {
		return filename, 0, nil
	}
	doc, err := zip.OpenReader(filename)
	if err != nil {
		return "", 0, err
	}
	defer doc.Close()
	output, err := os.CreateTemp("", "blind-grayscale-*.docx")
	if err != nil {
		return "", 0, err
	}
	defer output.Close()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(output.Name())
		}
	}()
	writer := zip.NewWriter(output)
	count := 0
	for _, entry := range doc.File {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		part := strings.TrimLeft(strings.ReplaceAll(entry.Name, "\\", "/"), "/")
		index, selected := targets[part]
		if !selected {
			if err := writer.Copy(entry); err != nil {
				return "", 0, err
			}
			continue
		}
		original := readWordImage(entry)
		if original == nil {
			if err := writer.Copy(entry); err != nil {
				return "", 0, err
			}
			continue
		}
		bounds := original.Bounds()
		grayscale := image.NewNRGBA(bounds)
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			if err := ctx.Err(); err != nil {
				return "", 0, err
			}
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				pixel := color.NRGBAModel.Convert(original.At(x, y)).(color.NRGBA)
				gray := uint8((299*int(pixel.R) + 587*int(pixel.G) + 114*int(pixel.B) + 500) / 1000)
				grayscale.SetNRGBA(x, y, color.NRGBA{R: gray, G: gray, B: gray, A: pixel.A})
			}
		}
		target, err := writer.Create(entry.Name)
		if err != nil {
			return "", 0, err
		}
		if strings.EqualFold(path.Ext(entry.Name), ".png") {
			err = png.Encode(target, grayscale)
		} else {
			err = jpeg.Encode(target, grayscale, &jpeg.Options{Quality: 90})
		}
		if err != nil {
			return "", 0, err
		}
		facts[index].Color, facts[index].ColorRatio = false, 0
		count++
	}
	if err := writer.Close(); err != nil {
		return "", 0, err
	}
	if err := output.Close(); err != nil {
		return "", 0, err
	}
	keep = true
	return output.Name(), count, nil
}
