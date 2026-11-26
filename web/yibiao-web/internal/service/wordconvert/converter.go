package wordconvert

import (
	"archive/zip"
	"context"
	_ "embed"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/patrick/yibiao-web/internal/service/docparse"
)

//go:embed dual_layer.py
var dualLayerScript string

type Outputs struct {
	PDF   bool `json:"pdf"`
	Image bool `json:"image"`
}

type Result struct {
	PDF, Images string
	Pages       int
	Warnings    []string
}

func Available() bool {
	_, officeErr := docparse.FindLibreOffice()
	_, infoErr := exec.LookPath("pdfinfo")
	_, imageErr := exec.LookPath("pdftoppm")
	return officeErr == nil && infoErr == nil && imageErr == nil
}

func OCRAvailable() bool {
	_, err := exec.LookPath("ocrmypdf")
	return err == nil
}

func Supports(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".docx", ".doc", ".wps":
		return true
	default:
		return false
	}
}

// Convert exports a dual-layer PDF and optionally packages its rasterized pages.
func Convert(ctx context.Context, source, dir, base string, outputs Outputs, render func(int)) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	office, err := docparse.FindLibreOffice()
	if err != nil {
		return nil, fmt.Errorf("服务器缺少 LibreOffice")
	}
	profile := (&url.URL{Scheme: "file", Path: filepath.Join(dir, "profile")}).String()
	if _, err := run(ctx, office, "-env:UserInstallation="+profile,
		"--headless", "--norestore", "--convert-to", `pdf:writer_pdf_Export:{"ExportBookmarks":{"type":"boolean","value":"true"}}`,
		"--outdir", dir, source); err != nil {
		return nil, fmt.Errorf("Word 转换失败: %w", err)
	}
	pdfPath := filepath.Join(dir, strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))+".pdf")
	info, err := run(ctx, "pdfinfo", pdfPath)
	if err != nil {
		return nil, fmt.Errorf("读取 PDF 失败，请确认 Word 文件可打开: %w", err)
	}
	pages := 0
	for _, line := range strings.Split(string(info), "\n") {
		if value, found := strings.CutPrefix(line, "Pages:"); found {
			pages, _ = strconv.Atoi(strings.TrimSpace(value))
			break
		}
	}
	if pages < 1 {
		return nil, fmt.Errorf("转换结果没有可用页面")
	}
	result := &Result{Pages: pages}
	render(pages)
	prefix := filepath.Join(dir, "page")
	if _, err := run(ctx, "pdftoppm", "-r", "150", "-jpeg", "-jpegopt", "quality=85", pdfPath, prefix); err != nil {
		return nil, fmt.Errorf("生成逐页图片失败: %w", err)
	}
	files, err := filepath.Glob(prefix + "-*.jpg")
	if err != nil || len(files) != pages {
		return nil, fmt.Errorf("逐页图片数量不完整")
	}

	if outputs.PDF {
		result.PDF = pdfPath
		if err := addImageText(ctx, result, dir); err != nil {
			return nil, err
		}
		layered := filepath.Join(dir, "dual-layer.pdf")
		if _, err := run(ctx, "python3", "-c", dualLayerScript, result.PDF, layered, prefix); err != nil {
			return nil, fmt.Errorf("合成双层 PDF 失败: %w", err)
		}
		result.PDF = layered
	}
	if outputs.Image {
		result.Images = filepath.Join(dir, "images.zip")
		if err := zipPages(result.Images, base, files); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func addImageText(ctx context.Context, result *Result, dir string) error {
	images, err := run(ctx, "pdfimages", "-list", result.PDF)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		result.Warnings = append(result.Warnings, "无法检查 PDF 中的图片，已保留正文文字")
		return nil
	}
	if !strings.Contains(string(images), " image ") {
		return nil
	}
	if !OCRAvailable() {
		result.Warnings = append(result.Warnings, "服务器未安装文字识别组件，图片中的文字无法搜索和复制")
		return nil
	}

	searchable := filepath.Join(dir, "searchable.pdf")
	_, err = run(ctx, "ocrmypdf", "--redo-ocr", "--output-type", "pdf", "--optimize", "0",
		"--jobs", "1", "--tesseract-timeout", "90", "--language", "chi_sim+eng", result.PDF, searchable)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		result.Warnings = append(result.Warnings, "图片文字识别失败，已保留原 PDF 的正文文字")
		return nil
	}
	result.PDF = searchable
	return nil
}

func zipPages(destination, base string, files []string) error {
	archive, err := os.Create(destination)
	if err != nil {
		return err
	}
	defer archive.Close()
	writer := zip.NewWriter(archive)
	for i, file := range files {
		entry, err := writer.Create(fmt.Sprintf("%s_%03d.jpg", base, i+1))
		if err != nil {
			return err
		}
		source, err := os.Open(file)
		if err != nil {
			return err
		}
		_, err = io.Copy(entry, source)
		source.Close()
		if err != nil {
			return err
		}
	}
	return writer.Close()
}

func run(ctx context.Context, program string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, program, args...)
	cancelProcessTree(command)
	command.Env = append(os.Environ(), "LC_ALL=C")
	output, err := command.Output()
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return output, err
}
