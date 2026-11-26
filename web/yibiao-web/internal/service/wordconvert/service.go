package wordconvert

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/upload"
)

type Item struct {
	ID            string   `json:"id"`
	SourcePath    string   `json:"sourcePath"`
	FileName      string   `json:"fileName"`
	Status        string   `json:"status"`
	PageCount     int      `json:"pageCount"`
	PageDone      int      `json:"pageDone"`
	BackendLabel  string   `json:"backendLabel"`
	OutputPath    string   `json:"outputPath"`
	ImageDir      string   `json:"imageDir"`
	PDFAssetID    string   `json:"pdfAssetId,omitempty"`
	ImagesAssetID string   `json:"imagesAssetId,omitempty"`
	Message       string   `json:"message"`
	Warnings      []string `json:"warnings"`
}

type State struct {
	Running   bool    `json:"running"`
	Canceling bool    `json:"canceling"`
	OutputDir string  `json:"outputDir"`
	Outputs   Outputs `json:"outputs"`
	Items     []Item  `json:"items"`
}

type batch struct {
	state   State
	cancel  context.CancelFunc
	updated time.Time
}

type Service struct {
	uploads *upload.Service
	assets  *artifact.Service
	bus     *events.Bus

	mu      sync.Mutex
	batches map[events.Scope]*batch
	workers chan struct{}
}

func NewService(uploads *upload.Service, assets *artifact.Service, bus *events.Bus) *Service {
	return &Service{
		uploads: uploads, assets: assets, bus: bus,
		batches: make(map[events.Scope]*batch), workers: make(chan struct{}, 2),
	}
}

type Command struct {
	Paths []string `json:"paths"`
	ID    string   `json:"id"`
	Outputs
}

func (s *Service) Execute(scope events.Scope, action string, command Command) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if action == "get-state" {
		if existing := s.batches[scope]; existing != nil {
			return snapshot(existing.state), nil
		}
		return defaultState(), nil
	}
	for key, entry := range s.batches {
		if !entry.state.Running && time.Since(entry.updated) > upload.TTL {
			delete(s.batches, key)
		}
	}
	current := s.batches[scope]
	if current == nil {
		current = &batch{state: defaultState(), updated: time.Now()}
		s.batches[scope] = current
	}
	state := &current.state
	switch action {
	case "add-files":
		items, err := s.resolveUploads(scope, state.Items, command.Paths)
		if err != nil {
			return State{}, err
		}
		state.Items = append(state.Items, items...)
	case "remove-item", "retry-item":
		if err := updateItem(state, action, command.ID); err != nil {
			return State{}, err
		}
	case "clear":
		if state.Running {
			return State{}, fmt.Errorf("请先取消当前转换")
		}
		state.Items = []Item{}
	case "set-outputs":
		if state.Running || (!command.PDF && !command.Image) {
			return State{}, fmt.Errorf("请选择至少一种输出格式，并在转换结束后修改")
		}
		state.Outputs = command.Outputs
	case "start":
		if !state.Running {
			if !Available() {
				return State{}, fmt.Errorf("服务器缺少 LibreOffice 或 Poppler")
			}
			if !hasPending(state.Items) {
				return State{}, fmt.Errorf("没有待转换的 Word 文档")
			}
			ctx, cancel := context.WithCancel(context.Background())
			current.cancel = cancel
			state.Running = true
			go s.runBatch(ctx, scope, current)
		}
	case "cancel":
		if state.Running && !state.Canceling {
			state.Canceling = true
			current.cancel()
		}
	}
	s.publish(scope, current)
	return snapshot(*state), nil
}

func defaultState() State {
	return State{Outputs: Outputs{PDF: true}, Items: []Item{}}
}

func (s *Service) resolveUploads(scope events.Scope, existing []Item, paths []string) ([]Item, error) {
	owner := upload.Owner{TenantID: scope.TenantID, UserID: scope.UserID}
	seen := make(map[string]bool, len(existing)+len(paths))
	for _, item := range existing {
		seen[item.SourcePath] = true
	}
	items := make([]Item, 0, len(paths))
	for _, ref := range paths {
		if seen[ref] {
			continue
		}
		path, err := s.uploads.Resolve(owner, ref)
		if err != nil {
			return nil, err
		}
		fileName := filepath.Base(path)
		if !Supports(fileName) {
			return nil, fmt.Errorf("%s 的格式不受支持，请添加 .docx、.doc 或 .wps", fileName)
		}
		items = append(items, Item{
			ID: uuid.NewString(), SourcePath: ref, FileName: fileName,
			Status: "pending", Warnings: []string{},
		})
		seen[ref] = true
	}
	return items, nil
}

func updateItem(state *State, action, id string) error {
	for index := range state.Items {
		item := &state.Items[index]
		if item.ID != id {
			continue
		}
		switch {
		case item.Status == "exporting" || item.Status == "rendering":
			return fmt.Errorf("该文档正在转换")
		case action == "remove-item":
			state.Items = append(state.Items[:index], state.Items[index+1:]...)
		case item.Status == "canceled" || item.Status == "error":
			*item = Item{ID: item.ID, SourcePath: item.SourcePath, FileName: item.FileName, Status: "pending", Warnings: []string{}}
		}
		return nil
	}
	return fmt.Errorf("没找到这份 Word 文档")
}

func hasPending(items []Item) bool {
	for _, item := range items {
		if item.Status == "pending" {
			return true
		}
	}
	return false
}

func (s *Service) runBatch(ctx context.Context, scope events.Scope, current *batch) {
	for {
		s.mu.Lock()
		i := 0
		for i < len(current.state.Items) && current.state.Items[i].Status != "pending" {
			i++
		}
		if ctx.Err() != nil || i == len(current.state.Items) {
			if ctx.Err() != nil {
				for i := range current.state.Items {
					if current.state.Items[i].Status == "pending" {
						current.state.Items[i].Status = "canceled"
					}
				}
			}
			current.cancel()
			current.cancel = nil
			current.state.Running, current.state.Canceling = false, false
			s.publish(scope, current)
			s.mu.Unlock()
			return
		}
		item := current.state.Items[i]
		current.state.Items[i].Status = "exporting"
		outputs := current.state.Outputs
		s.publish(scope, current)
		s.mu.Unlock()

		result, err := s.convertItem(ctx, scope, current, item, outputs)
		s.mu.Lock()
		for i := range current.state.Items {
			currentItem := &current.state.Items[i]
			if currentItem.ID != item.ID {
				continue
			}
			switch {
			case err == nil:
				*currentItem = result
			case ctx.Err() != nil:
				currentItem.Status = "canceled"
			default:
				currentItem.Status, currentItem.Message = "error", err.Error()
			}
			break
		}
		s.publish(scope, current)
		s.mu.Unlock()
	}
}

func (s *Service) convertItem(ctx context.Context, scope events.Scope, current *batch, item Item, outputs Outputs) (Item, error) {
	select {
	case s.workers <- struct{}{}:
		defer func() { <-s.workers }()
	case <-ctx.Done():
		return item, ctx.Err()
	}
	source, err := s.uploads.Resolve(upload.Owner{TenantID: scope.TenantID, UserID: scope.UserID}, item.SourcePath)
	if err != nil {
		return item, err
	}
	dir, err := os.MkdirTemp("", "yibiao-word-conversion-*")
	if err != nil {
		return item, fmt.Errorf("创建转换目录失败")
	}
	defer os.RemoveAll(dir)
	base := strings.TrimSuffix(item.FileName, filepath.Ext(item.FileName))
	converted, err := Convert(ctx, source, dir, base, outputs, func(pages int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i := range current.state.Items {
			if current.state.Items[i].ID == item.ID {
				current.state.Items[i].Status = "rendering"
				current.state.Items[i].PageCount = pages
				break
			}
		}
		s.publish(scope, current)
	})
	if err != nil {
		return item, err
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, id := range []string{item.PDFAssetID, item.ImagesAssetID} {
			if id != "" {
				_ = s.assets.Delete(cleanup, scope.TenantID, id)
			}
		}
	}()
	if converted.PDF != "" {
		item.PDFAssetID, err = s.save(ctx, scope, item.ID, base+".pdf", converted.PDF, "application/pdf")
		if err != nil {
			return item, err
		}
	}
	if converted.Images != "" {
		item.ImagesAssetID, err = s.save(ctx, scope, item.ID, base+"-图片.zip", converted.Images, "application/zip")
		if err != nil {
			return item, err
		}
	}
	item.Status = "done"
	item.BackendLabel = "LibreOffice"
	item.PageCount, item.PageDone = converted.Pages, converted.Pages
	item.Warnings = append(item.Warnings, converted.Warnings...)
	committed = true
	return item, nil
}

func (s *Service) save(ctx context.Context, scope events.Scope, id, name, source, mime string) (string, error) {
	file, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer file.Close()
	asset, err := s.assets.Put(ctx, artifact.PutRequest{
		Scope:   storage.Scope{TenantID: scope.TenantID, ProjectID: scope.ProjectID},
		OwnerID: scope.UserID, Name: "word-conversion/" + id + "/" + name,
		Kind: artifact.KindExport, MimeType: mime, Content: file, Source: "export",
	})
	if err != nil {
		return "", fmt.Errorf("保存转换文件失败: %w", err)
	}
	return asset.ID, nil
}

func (s *Service) publish(scope events.Scope, current *batch) {
	current.updated = time.Now()
	if s.bus != nil {
		s.bus.Publish("dual-layer-pdf", scope, struct {
			ProjectID string `json:"projectId"`
			State
		}{scope.ProjectID, snapshot(current.state)})
	}
}

func snapshot(state State) State {
	state.Items = append([]Item{}, state.Items...)
	return state
}
