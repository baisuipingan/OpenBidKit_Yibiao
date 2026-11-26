package handler

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

func (h *DeveloperLayout) figureUsage(ctx context.Context, tenantID, ownerID uuid.UUID) (retained, expired int64, err error) {
	deadline := time.Now().Add(-layoutFigureLifetime)
	h.figuresMu.RLock()
	defer h.figuresMu.RUnlock()
	err = h.visitFigures(ctx, filepath.Join(h.root, tenantID.String(), ownerID.String()), func(_ string, info fs.FileInfo) {
		if info.ModTime().Before(deadline) {
			expired += info.Size()
		} else {
			retained += info.Size()
		}
	})
	return
}

func (h *DeveloperLayout) cleanExpiredFigures(ctx context.Context, tenantID, ownerID uuid.UUID) (freed int64, failed int, err error) {
	deadline := time.Now().Add(-layoutFigureLifetime)
	h.figuresMu.Lock()
	defer h.figuresMu.Unlock()
	err = h.visitFigures(ctx, filepath.Join(h.root, tenantID.String(), ownerID.String()), func(path string, info fs.FileInfo) {
		if !info.ModTime().Before(deadline) {
			return
		}
		if err := os.Remove(path); err == nil {
			freed += info.Size()
		} else if !os.IsNotExist(err) {
			failed++
		}
	})
	return
}

// visitFigures accepts only the tenant/user/project/run/file layout written by
// the developer tool. Symlinks and unrelated files are skipped by WalkDir.
func (h *DeveloperLayout) visitFigures(ctx context.Context, ownerDir string, visit func(string, fs.FileInfo)) error {
	for _, dir := range []string{h.root, filepath.Dir(ownerDir), ownerDir} {
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) || (err == nil && !info.IsDir()) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return filepath.WalkDir(ownerDir, func(path string, entry fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == ownerDir {
			return nil
		}
		parent := filepath.Dir(path)
		if entry.IsDir() {
			if uuid.Validate(entry.Name()) != nil || (parent != ownerDir && filepath.Dir(parent) != ownerDir) {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || filepath.Dir(filepath.Dir(parent)) != ownerDir ||
			!validLayoutImageName(entry.Name()) {
			return nil
		}
		info, err := entry.Info()
		if os.IsNotExist(err) {
			return nil
		}
		if err == nil {
			visit(path, info)
		}
		return err
	})
}

func validLayoutImageName(name string) bool {
	ext := filepath.Ext(name)
	return uuid.Validate(name[:len(name)-len(ext)]) == nil && validLayoutImageExtension(ext)
}

func validLayoutImageExtension(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".gif":
		return true
	default:
		return false
	}
}
