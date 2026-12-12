package charts

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
)

// ReadPNGDimensions 读取 PNG 文件头的真实像素宽高。
func ReadPNGDimensions(data []byte) (int, int) {
	if len(data) < 24 {
		return 0, 0
	}
	if data[0] != 0x89 || data[1] != 'P' || data[2] != 'N' || data[3] != 'G' {
		return 0, 0
	}
	w := int(binary.BigEndian.Uint32(data[16:20]))
	h := int(binary.BigEndian.Uint32(data[20:24]))
	return w, h
}

// ReadImageDimensions 解码常规光栅图片（PNG/JPEG/GIF）返回宽高。
func ReadImageDimensions(data []byte) (int, int) {
	if w, h := ReadPNGDimensions(data); w > 0 && h > 0 {
		return w, h
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// EnsureGrayscaleHighContrastPNG 将任意 PNG 转为纯灰度（R=G=B）高对比度 PNG，确保暗标严格合规。
func EnsureGrayscaleHighContrastPNG(data []byte) ([]byte, int, int, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("解码图片失败: %w", err)
	}
	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()
	grayImg := image.NewGray(image.Rect(0, 0, w, h))

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.At(bounds.Min.X+x, bounds.Min.Y+y)
			r, g, b, a := c.RGBA()
			// 将半透明底色合成为白底，避免 Word/PDF 暗背景问题
			alpha := float64(a) / 65535.0
			rf := (float64(r)/65535.0)*alpha + (1.0 - alpha)
			gf := (float64(g)/65535.0)*alpha + (1.0 - alpha)
			bf := (float64(b)/65535.0)*alpha + (1.0 - alpha)
			// ITU-R BT.601 亮度计算
			lum := 0.299*rf + 0.587*gf + 0.114*bf
			// 轻度高对比度 S 曲线，保持线条锐利、浅色仍清晰可辨
			lum = (lum-0.5)*1.18 + 0.5
			if lum < 0 {
				lum = 0
			} else if lum > 1 {
				lum = 1
			}
			v := uint8(math.Round(lum * 255.0))
			grayImg.SetGray(x, y, color.Gray{Y: v})
		}
	}

	var out bytes.Buffer
	if err := png.Encode(&out, grayImg); err != nil {
		return nil, 0, 0, fmt.Errorf("编码灰度 PNG 失败: %w", err)
	}
	return out.Bytes(), w, h, nil
}
