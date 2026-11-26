// Package upload 处理前端文件上传。
//
// 设计背景（见 docs/web-migration/01-bridge-contract.md §2.17）：
//
//	桌面版前端用 `window.yibiao.file.getPathForFile(file)` 拿本地路径，
//	再传给 `technicalPlan.importTenderDocument(paths)`。
//
//	Web 版没有本地路径概念，所以：
//	1. `getPathForFile` 返回 `upload://<uuid>` 伪路径
//	2. 同时后台上传文件到服务端
//	3. 业务接口收到 `upload://` 开头的路径时，查上传表拿真实文件
//
// 这样前端 12 处 `getPathForFile` 调用零改动。
package upload

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/patrick/yibiao-web/internal/service/textutil"
)

// 常量。
const (
	// Scheme 是伪路径的协议前缀
	Scheme = "upload://"
	// TTL 是上传文件的保留时间（超时清理）
	TTL                = 24 * time.Hour
	uploadMetadataName = ".upload.json"
)

// 错误。
var (
	ErrNotFound  = errors.New("上传文件不存在或已过期")
	ErrPending   = errors.New("文件仍在上传中，请稍候重试")
	ErrInvalidID = errors.New("非法上传文件标识")
	ErrInUse     = errors.New("上传文件已开始处理")
)

// Owner 是认证中间件确认的上传归属。
type Owner struct {
	TenantID string
	UserID   string
}

// Entry 是一个上传记录。
type Entry struct {
	ID       string
	FileName string
	Size     int64
	MimeType string
	// Path 是落盘的绝对路径
	Path string
	// Ready 表示上传完成
	Ready bool
	// Err 上传失败的原因
	Err       string
	CreatedAt time.Time
	lastUsed  time.Time
	owner     Owner
	saving    bool
}

// Service 管理上传文件。
type Service struct {
	root string
	log  *slog.Logger

	mu      sync.RWMutex
	entries map[string]*Entry
}

// NewService 创建服务。
func NewService(root string, log *slog.Logger) (*Service, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("解析上传目录失败: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("创建上传目录失败: %w", err)
	}
	service := &Service{root: abs, log: log, entries: make(map[string]*Entry)}
	if err := service.loadSavedEntries(); err != nil {
		return nil, err
	}
	return service, nil
}

// Root 返回上传根目录。
func (s *Service) Root() string { return s.root }

// NewPending 为当前用户预登记上传文件。前端可传入自己生成的 ID。
func (s *Service) NewPending(owner Owner, id, fileName string) (string, string, error) {
	if id == "" {
		id = newID()
	}
	if !validID(id) {
		return "", "", ErrInvalidID
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, exists := s.entries[id]; exists {
		if entry.owner != owner {
			return "", "", ErrNotFound
		}
	} else {
		now := time.Now()
		s.entries[id] = &Entry{
			ID: id, FileName: fileName, CreatedAt: now, lastUsed: now, owner: owner,
		}
	}
	return id, Scheme + id, nil
}

// Save 保存上传内容。
func (s *Service) Save(ctx context.Context, owner Owner, id, fileName, mimeType string, r io.Reader, maxBytes int64) (_ *Entry, saveErr error) {
	if !validID(id) {
		return nil, ErrInvalidID
	}
	s.mu.Lock()
	entry, ok := s.entries[id]
	if !ok || entry.owner != owner {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	if entry.saving || entry.Ready {
		s.mu.Unlock()
		return nil, ErrInUse
	}
	entry.saving = true
	entry.Err = ""
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		entry.saving = false
		if saveErr != nil {
			entry.Err = "上传失败"
		}
		s.mu.Unlock()
	}()

	// 每次上传在服务端创建私有目录，保留文件名以识别文档类型。
	dir, err := os.MkdirTemp(s.root, id+"-")
	if err != nil {
		return nil, fmt.Errorf("创建目录失败: %w", err)
	}
	defer func() {
		if saveErr != nil {
			_ = os.RemoveAll(dir)
		}
	}()

	safeName := textutil.SafeFileName(fileName)
	if safeName == uploadMetadataName || safeName == uploadMetadataName+".tmp" {
		safeName = "upload-" + safeName
	}
	dst := filepath.Join(dir, safeName)
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("创建文件失败: %w", err)
	}
	n, copyErr := io.Copy(f, io.LimitReader(r, maxBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		return nil, fmt.Errorf("写入失败: %w", copyErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("关闭文件失败: %w", closeErr)
	}
	if n > maxBytes {
		return nil, fmt.Errorf("文件超过上限 %d MB", maxBytes>>20)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stored := savedUpload{ID: id, Name: safeName, OriginalName: fileName, Owner: owner, MimeType: mimeType, CreatedAt: entry.CreatedAt}
	metadata, err := json.Marshal(stored)
	if err != nil {
		return nil, err
	}
	metaPath := filepath.Join(dir, uploadMetadataName)
	if err := os.WriteFile(metaPath+".tmp", metadata, 0o600); err != nil {
		return nil, fmt.Errorf("写入上传记录失败: %w", err)
	}
	if err := os.Rename(metaPath+".tmp", metaPath); err != nil {
		return nil, fmt.Errorf("保存上传记录失败: %w", err)
	}

	s.mu.Lock()
	entry.Path = dst
	entry.Size = n
	entry.MimeType = mimeType
	entry.Ready = true
	entry.lastUsed = time.Now()
	result := *entry
	s.mu.Unlock()

	s.log.Info("文件已上传",
		slog.String("id", id),
		slog.String("name", safeName),
		slog.Int64("bytes", n),
	)
	return &result, nil
}

// Resolve 仅解析当前用户的已上传文件。
func (s *Service) Resolve(owner Owner, pseudoPath string) (string, error) {
	id, ok := strings.CutPrefix(pseudoPath, Scheme)
	if !ok || !validID(id) {
		return "", ErrInvalidID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[id]
	if !ok || entry.owner != owner {
		return "", ErrNotFound
	}
	if entry.Err != "" {
		return "", errors.New(entry.Err)
	}
	if !entry.Ready {
		return "", ErrPending
	}
	entry.lastUsed = time.Now()
	if err := os.Chtimes(filepath.Join(filepath.Dir(entry.Path), uploadMetadataName), entry.lastUsed, entry.lastUsed); err != nil {
		s.log.Warn("保存上传读取时间失败", "id", id, "error", err)
	}
	return entry.Path, nil
}

// Get 按 ID 取当前用户的上传记录。
func (s *Service) Get(owner Owner, id string) (*Entry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entries[id]
	if !ok || e.owner != owner {
		return nil, false
	}
	copy := *e
	return &copy, true
}

// IsPseudoPath 判断是否为上传伪路径。
func IsPseudoPath(p string) bool {
	return strings.HasPrefix(p, Scheme)
}

// Usage counts ready uploads for this owner.
func (s *Service) Usage(owner Owner) (active, expired int64) {
	deadline := time.Now().Add(-TTL)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, entry := range s.entries {
		if entry.owner != owner || !entry.Ready {
			continue
		}
		if !entry.saving && entry.lastUsed.Before(deadline) {
			expired += entry.Size
		} else {
			active += entry.Size
		}
	}
	return active, expired
}

// CleanExpired removes ready uploads after their retention period.
func (s *Service) CleanExpired(ctx context.Context, owner Owner) (int64, int, error) {
	freed, _, failed, err := s.cleanExpired(ctx, &owner)
	return freed, failed, err
}

// Cleanup cleans expired uploads across the service.
func (s *Service) Cleanup(ctx context.Context) int {
	_, removed, _, _ := s.cleanExpired(ctx, nil)
	if removed > 0 {
		s.log.Info("已清理过期上传文件", slog.Int("count", removed))
	}
	return removed
}

func (s *Service) cleanExpired(ctx context.Context, owner *Owner) (freed int64, removed, failed int, err error) {
	deadline := time.Now().Add(-TTL)
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, entry := range s.entries {
		if err := ctx.Err(); err != nil {
			return freed, removed, failed, err
		}
		if (owner != nil && entry.owner != *owner) || entry.saving || !entry.lastUsed.Before(deadline) {
			continue
		}
		if entry.Path != "" {
			err := os.Remove(entry.Path)
			if err != nil && !os.IsNotExist(err) {
				failed++
				continue
			}
			if err == nil {
				freed += entry.Size
			}
			_ = os.Remove(filepath.Join(filepath.Dir(entry.Path), uploadMetadataName))
			_ = os.Remove(filepath.Dir(entry.Path))
		}
		delete(s.entries, id)
		removed++
	}
	return freed, removed, failed, nil
}

type savedUpload struct {
	ID           string
	Name         string
	OriginalName string
	Owner        Owner
	MimeType     string
	CreatedAt    time.Time
}

func (s *Service) loadSavedEntries() error {
	items, err := os.ReadDir(s.root)
	if err != nil {
		return fmt.Errorf("读取上传目录失败: %w", err)
	}
	for _, item := range items {
		if !item.IsDir() {
			continue
		}
		dir := filepath.Join(s.root, item.Name())
		metadata := filepath.Join(dir, uploadMetadataName)
		info, err := os.Lstat(metadata)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
			continue
		}
		data, err := os.ReadFile(metadata)
		if err != nil {
			continue
		}
		var stored savedUpload
		if json.Unmarshal(data, &stored) != nil || !validID(stored.ID) || stored.CreatedAt.IsZero() ||
			!strings.HasPrefix(item.Name(), stored.ID+"-") || stored.Owner.TenantID == "" || stored.Owner.UserID == "" ||
			!filepath.IsLocal(stored.Name) || filepath.Base(stored.Name) != stored.Name || stored.Name == uploadMetadataName {
			continue
		}
		path := filepath.Join(dir, stored.Name)
		file, err := os.Lstat(path)
		if err != nil || !file.Mode().IsRegular() {
			continue
		}
		if _, exists := s.entries[stored.ID]; exists {
			continue
		}
		s.entries[stored.ID] = &Entry{
			ID: stored.ID, FileName: stored.OriginalName, MimeType: stored.MimeType, Size: file.Size(), Path: path,
			Ready: true, CreatedAt: stored.CreatedAt, lastUsed: info.ModTime(), owner: stored.Owner,
		}
	}
	return nil
}

// --- 内部工具 ---

// newID 生成 32 位十六进制 ID。
func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}
