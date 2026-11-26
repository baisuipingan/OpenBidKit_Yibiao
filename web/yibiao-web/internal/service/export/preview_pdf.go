package export

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

const wordDocumentMIME = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"

type WordPDFPreview struct {
	File     *os.File
	FileName string
	Size     int64
	folder   string
}

func (p *WordPDFPreview) Close() error {
	return errors.Join(p.File.Close(), os.RemoveAll(p.folder))
}

// PreviewWordPDF paginates the exact saved Word export with the same renderer
// used for measuring its directory and references.
func (s *Service) PreviewWordPDF(ctx context.Context, scope storage.Scope, assetID string) (*WordPDFPreview, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	source, asset, err := s.artifacts.GetByID(ctx, scope.TenantID, assetID)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	if asset.Scope != scope || asset.Kind != artifact.KindExport || asset.Source != "export" || asset.MimeType != wordDocumentMIME {
		return nil, artifact.ErrAssetNotFound
	}

	select {
	case s.previewSlots <- struct{}{}:
		defer func() { <-s.previewSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	folder, err := os.MkdirTemp("", "word-pdf-preview-*")
	if err != nil {
		return nil, err
	}
	var pdf *os.File
	defer func() {
		if pdf == nil {
			_ = os.RemoveAll(folder)
		}
	}()

	docxPath := filepath.Join(folder, "document.docx")
	docx, err := os.OpenFile(docxPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	maxBytes := s.artifacts.MaxFileBytes()
	size, err := io.Copy(docx, io.LimitReader(source, maxBytes+1))
	if err := errors.Join(err, docx.Close()); err != nil {
		return nil, fmt.Errorf("读取 Word 导出文件失败: %w", err)
	}
	if size > maxBytes {
		return nil, artifact.ErrTooLarge
	}

	pdfPath, err := s.renderPDFWithCachedReferences(ctx, folder, docxPath)
	if err != nil {
		return nil, err
	}
	result, err := os.Open(pdfPath)
	if err != nil {
		return nil, fmt.Errorf("读取分页预览失败: %w", err)
	}
	info, err := result.Stat()
	if err != nil {
		_ = result.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		_ = result.Close()
		return nil, errors.New("分页预览为空")
	}

	pdf = result
	fileName := filepath.Base(asset.Name)
	fileName = strings.TrimSuffix(fileName, filepath.Ext(fileName)) + ".pdf"
	return &WordPDFPreview{File: pdf, FileName: fileName, Size: info.Size(), folder: folder}, nil
}
