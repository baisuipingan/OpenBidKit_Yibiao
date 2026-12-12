package docparse

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const maxDrawingImageBytes = 20 << 20 // 20 MB

// DrawingExtractionPrompt 是施工图纸与工程扫描件的固定多模态提取提示词。
const DrawingExtractionPrompt = `请作为资深建设工程技术与识图专家，仔细识别这张施工图纸或工程资料图片，并按以下结构化 Markdown 输出核心工程要点：

## 1. 图纸基本信息
- 图名 / 图号 / 专业类别（如总平面布置图、桥梁结构图、道路断面图、管网图等）
- 涉及工程部位、区段范围或施工分项

## 2. 主要尺寸、标高与里程桩号
- 列出图中可清晰辨认的关键几何尺寸、结构标高、里程桩号、坐标、坡度、管径/跨径等量化数据

## 3. 关键结构形式、材料规格与设计说明
- 结构类型、主要材料牌号/强度等级（如混凝土标号、钢筋型号、管材规格、防腐做法）
- 图中附注、技术要求、施工工艺控制指标或检验标准

## 4. 识别出的现场环境与周边限制要素
- 周边道路、交通导改通道、河道/水系、高压架空线、既有地下管线、邻近建（构）筑物、围挡或施工出入口条件
- 安全防护、环保或特殊工况施工注意事项

要求：
1. 仅陈述图像中能清晰读取或确认的客观内容，无法辨清的数值请标注“字迹不清/待核对”，严禁臆测编造。
2. 若图片实际为工程表格、清单扫描件或招标条文截图，请完整准确抄录其中的文字、指标和表格数据。`

// BuildDrawingDataURL 读取图片文件并生成 OpenAI 兼容的 data URL 与基础尺寸描述。
func BuildDrawingDataURL(path string) (dataURL string, dimensions string, mimeType string, err error) {
	file, err := os.Open(path)
	if err != nil {
		return "", "", "", fmt.Errorf("打开图纸文件失败: %w", err)
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxDrawingImageBytes+1))
	if err != nil {
		return "", "", "", fmt.Errorf("读取图纸文件失败: %w", err)
	}
	if len(data) == 0 {
		return "", "", "", errors.New("图纸文件为空")
	}
	if len(data) > maxDrawingImageBytes {
		return "", "", "", errors.New("施工图纸文件超过 20 MB，请压缩后重试")
	}

	mimeType = detectDrawingMIME(path, data)
	if mimeType == "image/bmp" {
		converted, convErr := convertBMPToPNG(data)
		if convErr == nil && len(converted) > 0 {
			data = converted
			mimeType = "image/png"
		}
	}
	switch mimeType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return "", "", "", fmt.Errorf("暂不支持的图片编码格式（%s），请使用 PNG、JPG 或 WebP", mimeType)
	}

	if cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data)); cfgErr == nil && cfg.Width > 0 && cfg.Height > 0 {
		dimensions = fmt.Sprintf("%dx%d", cfg.Width, cfg.Height)
	}
	dataURL = "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
	return dataURL, dimensions, mimeType, nil
}

func detectDrawingMIME(path string, data []byte) string {
	detected := http.DetectContentType(data)
	if strings.HasPrefix(detected, "image/") && detected != "image/x-icon" {
		return detected
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	default:
		return detected
	}
}

func convertBMPToPNG(data []byte) ([]byte, error) {
	python, err := exec.LookPath("python3")
	if err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp("", "milobid-bmp-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	inPath := filepath.Join(tmpDir, "in.bmp")
	outPath := filepath.Join(tmpDir, "out.png")
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		return nil, err
	}
	cmd := exec.Command(python, "-c", "from PIL import Image; import sys; Image.open(sys.argv[1]).save(sys.argv[2], 'PNG')", inPath, outPath)
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(outPath)
}

func parseDrawingImage(ctx context.Context, path string, analyzer VisionAnalyzer) (*Result, error) {
	dataURL, dims, _, err := BuildDrawingDataURL(path)
	if err != nil {
		return nil, err
	}
	fileName := filepath.Base(path)

	if analyzer != nil {
		extracted, err := analyzer(ctx, DrawingExtractionPrompt, dataURL)
		if err != nil {
			return nil, fmt.Errorf("多模态施工图纸识图失败: %w", err)
		}
		extracted = strings.TrimSpace(extracted)
		if extracted == "" {
			return nil, errors.New("多模态模型未返回有效的施工图纸解析内容")
		}
		return &Result{
			Markdown:    formatDrawingMarkdown(fileName, "多模态视觉识图", dims, extracted),
			ParserLabel: "vision-drawing",
		}, nil
	}

	// 未启用多模态时尝试本地 tesseract OCR 兜底提取图面文字。
	ocrText, ocrErr := ocrImageWithTesseract(ctx, path)
	if ocrErr == nil && utf8.RuneCountInString(strings.TrimSpace(ocrText)) >= 10 {
		return &Result{
			Markdown: formatDrawingMarkdown(fileName, "本地 OCR 文字提取（建议开启多模态以获得完整图纸结构分析）", dims,
				"### 图面识别文字\n\n"+strings.TrimSpace(ocrText)),
			ParserLabel: "tesseract-ocr",
		}, nil
	}

	return nil, errors.New("解析图片施工图纸需要开启文本模型多模态支持（请在「系统设置」开启多模态）")
}

func formatDrawingMarkdown(fileName, engine, dims, body string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# 施工图纸解析：%s\n\n", fileName)
	meta := fmt.Sprintf("> 来源文件：%s · 解析引擎：%s", fileName, engine)
	if dims != "" {
		meta += fmt.Sprintf(" · 图像尺寸：%s", dims)
	}
	sb.WriteString(meta)
	sb.WriteString("\n\n")
	sb.WriteString(strings.TrimSpace(body))
	sb.WriteByte('\n')
	return sb.String()
}

func ocrImageWithTesseract(ctx context.Context, path string) (string, error) {
	bin, err := exec.LookPath("tesseract")
	if err != nil {
		return "", err
	}
	ctx2, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx2, bin, path, "stdout", "-l", "chi_sim+eng")
	out, err := cmd.Output()
	if err != nil {
		// 仅英文语言包时降级重试
		cmd2 := exec.CommandContext(ctx2, bin, path, "stdout")
		out2, err2 := cmd2.Output()
		if err2 != nil {
			return "", err
		}
		return string(out2), nil
	}
	return string(out), nil
}

// parseScannedPDFPages 将纯扫描件/图纸 PDF 的前几页渲染为 PNG 并走视觉或 OCR 解析。
func parseScannedPDFPages(ctx context.Context, pdfPath string, analyzer VisionAnalyzer) (*Result, error) {
	pdftoppm, err := exec.LookPath("pdftoppm")
	if err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp("", "milobid-scan-pdf-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	ctx2, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	prefix := filepath.Join(tmpDir, "page")
	// 仅取前 5 页关键页，控制 token 消耗与超时风险
	cmd := exec.CommandContext(ctx2, pdftoppm, "-png", "-r", "150", "-f", "1", "-l", "5", pdfPath, prefix)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("pdftoppm 转换扫描 PDF 失败: %w（%s）", err, string(out))
	}

	matches, err := filepath.Glob(prefix + "-*.png")
	if err != nil || len(matches) == 0 {
		return nil, errors.New("扫描 PDF 未渲染出可用页面图像")
	}
	sort.Strings(matches)

	var sb strings.Builder
	fileName := filepath.Base(pdfPath)
	fmt.Fprintf(&sb, "# 扫描件/图纸 PDF 解析：%s\n\n", fileName)
	label := "pdftoppm+ocr"
	if analyzer != nil {
		label = "pdftoppm+vision"
	}

	parsedPages := 0
	for idx, pageImg := range matches {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var pageContent string
		if analyzer != nil {
			dataURL, _, _, urlErr := BuildDrawingDataURL(pageImg)
			if urlErr != nil {
				continue
			}
			extracted, vErr := analyzer(ctx, DrawingExtractionPrompt, dataURL)
			if vErr != nil {
				if parsedPages == 0 {
					return nil, vErr
				}
				continue
			}
			pageContent = strings.TrimSpace(extracted)
		} else {
			text, oErr := ocrImageWithTesseract(ctx, pageImg)
			if oErr == nil {
				pageContent = strings.TrimSpace(text)
			}
		}
		if pageContent == "" {
			continue
		}
		parsedPages++
		fmt.Fprintf(&sb, "## 第 %d 页\n\n%s\n\n", idx+1, pageContent)
	}

	if parsedPages == 0 {
		return nil, errors.New("未能从扫描 PDF 页面提取到有效内容")
	}
	return &Result{
		Markdown:    strings.TrimSpace(sb.String()) + "\n",
		ParserLabel: label,
		Pages:       len(matches),
	}, nil
}
