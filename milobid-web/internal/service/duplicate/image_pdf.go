package duplicate

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func pdfImages(ctx context.Context, filename string) ([]imageOccurrence, error) {
	binary, err := exec.LookPath("pdfimages")
	if err != nil {
		return nil, fmt.Errorf("提取 PDF 图片需要 pdfimages")
	}
	list, err := exec.CommandContext(ctx, binary, "-list", filename).Output()
	if err != nil {
		return nil, fmt.Errorf("读取 PDF 图片清单失败: %w", err)
	}
	dir, err := os.MkdirTemp("", "duplicate-pdf-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	prefix := filepath.Join(dir, "image")
	if err := exec.CommandContext(ctx, binary, "-png", filename, prefix).Run(); err != nil {
		return nil, fmt.Errorf("提取 PDF 图片失败: %w", err)
	}
	var images []imageOccurrence
	scanner := bufio.NewScanner(bytes.NewReader(list))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 || fields[2] != "image" {
			continue
		}
		page, pageErr := strconv.Atoi(fields[0])
		index, indexErr := strconv.Atoi(fields[1])
		if pageErr != nil || indexErr != nil {
			continue
		}
		file, err := os.Open(fmt.Sprintf("%s-%03d.png", prefix, index))
		if err != nil {
			return images, err
		}
		location := ImageLocation{Index: len(images) + 1, Directory: fmt.Sprintf("第 %d 页", page)}
		images = append(images, newImageOccurrence(file, location))
		file.Close()
		_ = os.Remove(file.Name())
	}
	return images, scanner.Err()
}
