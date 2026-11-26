package wordconvert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/events"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/upload"
	"github.com/patrick/yibiao-web/internal/store"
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
	state         State
	cancel        context.CancelFunc
	mu            sync.Mutex
	loaded        bool
	pendingCommit *resultTransaction
}

type resultTransaction struct {
	id               string
	removeNewObjects func(context.Context)
}

var errUnconfirmedCommit = errors.New("正在确认 Word 转换结果，请稍后重试")

type Service struct {
	pool    *pgxpool.Pool
	uploads *upload.Service
	assets  *artifact.Service
	bus     *events.Bus
	log     *slog.Logger

	batches map[events.Scope]*batch
	mu      sync.Mutex
	workers chan struct{}
}

func NewService(pool *pgxpool.Pool, uploads *upload.Service, assets *artifact.Service, bus *events.Bus, log *slog.Logger) *Service {
	return &Service{
		pool: pool, uploads: uploads, assets: assets, bus: bus, log: log,
		batches: make(map[events.Scope]*batch), workers: make(chan struct{}, 2),
	}
}

type Command struct {
	Paths []string `json:"paths"`
	ID    string   `json:"id"`
	Outputs
}

func (s *Service) Execute(ctx context.Context, scope events.Scope, action string, command Command) (State, error) {
	s.mu.Lock()
	current := s.batches[scope]
	if current == nil {
		current = &batch{}
		s.batches[scope] = current
	}
	s.mu.Unlock()
	current.mu.Lock()
	defer current.mu.Unlock()
	if !current.loaded || current.pendingCommit != nil {
		saved, err := s.load(ctx, scope)
		if err != nil {
			return State{}, err
		}
		result := current.pendingCommit
		if action == "get-state" && result == nil {
			return saved, nil
		}
		current.state, current.loaded = saved, true
		if result != nil {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.removeResultIfAborted(cleanupCtx, *result)
			cancel()
			current.pendingCommit = nil
			s.publish(scope, current)
		}
	}
	state := snapshot(current.state)
	switch action {
	case "get-state":
		return state, nil
	case "add-files":
		items, err := s.resolveUploads(scope, state.Items, command.Paths)
		if err != nil {
			return State{}, err
		}
		state.Items = append(state.Items, items...)
	case "remove-item", "retry-item":
		if err := updateItem(&state, action, command.ID); err != nil {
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
			state.Running = true
		}
	case "cancel":
		if state.Running && !state.Canceling {
			state.Canceling = true
		}
	}
	if err := saveBatch(ctx, s.pool, scope, state); err != nil {
		return State{}, err
	}
	if state.Running && !current.state.Running {
		runCtx, cancel := context.WithCancel(context.Background())
		current.cancel = cancel
		go s.runBatch(runCtx, scope, current, s.convertItem)
	}
	if state.Canceling && !current.state.Canceling {
		current.cancel()
	}
	current.state = state
	s.publish(scope, current)
	return snapshot(state), nil
}

func (s *Service) load(ctx context.Context, scope events.Scope) (State, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return State{}, fmt.Errorf("读取转换列表失败: %w", err)
	}
	defer tx.Rollback(ctx)
	// Wait for any in-flight result transaction before reading the queue.
	// Recovery must not reset an older copy over a committed result.
	var raw []byte
	err = tx.QueryRow(ctx, `SELECT state FROM word_conversion_batches
WHERE tenant_id=$1 AND user_id=$2 AND project_id=$3 FOR UPDATE`, scope.TenantID, scope.UserID, scope.ProjectID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultState(), nil
	}
	if err != nil {
		return State{}, fmt.Errorf("读取转换列表失败: %w", err)
	}
	var state State
	if err := json.Unmarshal(raw, &state); err != nil {
		return State{}, fmt.Errorf("读取转换列表失败: %w", err)
	}
	// The queue worker only exists in the original API process. A restart
	// leaves completed exports intact and makes unfinished items startable.
	if state.Running || state.Canceling {
		for i := range state.Items {
			item := &state.Items[i]
			if item.Status == "exporting" || item.Status == "rendering" || (state.Canceling && item.Status == "pending") {
				status := "pending"
				if state.Canceling {
					status = "canceled"
				}
				*item = resetItem(*item, status)
			}
		}
		state.Running, state.Canceling = false, false
		if err := saveBatch(ctx, tx, scope, state); err != nil {
			return State{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return State{}, fmt.Errorf("恢复转换列表失败: %w", err)
		}
	}
	return state, nil
}

func saveBatch(ctx context.Context, db store.DBTX, scope events.Scope, state State) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, `INSERT INTO word_conversion_batches(tenant_id,user_id,project_id,state)
VALUES ($1,$2,$3,$4::jsonb) ON CONFLICT (tenant_id,user_id,project_id) DO UPDATE SET state=EXCLUDED.state`,
		scope.TenantID, scope.UserID, scope.ProjectID, raw)
	if err != nil {
		return fmt.Errorf("保存转换列表失败: %w", err)
	}
	return nil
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
			*item = resetItem(*item, "pending")
		}
		return nil
	}
	return fmt.Errorf("没找到这份 Word 文档")
}

func resetItem(item Item, status string) Item {
	return Item{ID: item.ID, SourcePath: item.SourcePath, FileName: item.FileName, Status: status, Warnings: []string{}}
}

func hasPending(items []Item) bool {
	for _, item := range items {
		if item.Status == "pending" {
			return true
		}
	}
	return false
}

func (s *Service) runBatch(ctx context.Context, scope events.Scope, current *batch, convert func(context.Context, events.Scope, *batch, Item, Outputs) error) {
	for {
		current.mu.Lock()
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
			s.checkpoint(scope, current.state)
			s.publish(scope, current)
			current.mu.Unlock()
			return
		}
		item := current.state.Items[i]
		current.state.Items[i].Status = "exporting"
		outputs := current.state.Outputs
		s.publish(scope, current)
		current.mu.Unlock()

		err := convert(ctx, scope, current, item, outputs)
		if err == nil {
			continue
		}
		if errors.Is(err, errUnconfirmedCommit) {
			return
		}
		current.mu.Lock()
		for i := range current.state.Items {
			currentItem := &current.state.Items[i]
			if currentItem.ID != item.ID {
				continue
			}
			switch {
			case ctx.Err() != nil:
				currentItem.Status = "canceled"
			default:
				currentItem.Status, currentItem.Message = "error", err.Error()
			}
			break
		}
		s.checkpoint(scope, current.state)
		s.publish(scope, current)
		current.mu.Unlock()
	}
}

func (s *Service) checkpoint(scope events.Scope, state State) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := saveBatch(ctx, s.pool, scope, state); err != nil {
		s.log.Error("保存 Word 转换任务进度失败", "project_id", scope.ProjectID, "error", err)
	}
}

func (s *Service) convertItem(ctx context.Context, scope events.Scope, current *batch, item Item, outputs Outputs) error {
	select {
	case s.workers <- struct{}{}:
		defer func() { <-s.workers }()
	case <-ctx.Done():
		return ctx.Err()
	}
	source, err := s.uploads.Resolve(upload.Owner{TenantID: scope.TenantID, UserID: scope.UserID}, item.SourcePath)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "yibiao-word-conversion-*")
	if err != nil {
		return fmt.Errorf("创建转换目录失败")
	}
	defer os.RemoveAll(dir)
	base := strings.TrimSuffix(item.FileName, filepath.Ext(item.FileName))
	converted, err := Convert(ctx, source, dir, base, outputs, func(pages int) {
		current.mu.Lock()
		defer current.mu.Unlock()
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
		return err
	}
	return s.saveResult(ctx, scope, current, item, base, converted, s.pool.Begin)
}

// saveResult commits the result links together with their asset metadata.
func (s *Service) saveResult(ctx context.Context, scope events.Scope, current *batch, item Item, base string, converted *Result, begin func(context.Context) (pgx.Tx, error)) error {
	current.mu.Lock()
	defer current.mu.Unlock()
	tx, err := begin(ctx)
	if err != nil {
		return err
	}
	assets, removeNewObjects := s.assets.WithTrackedTx(tx)
	result := resultTransaction{removeNewObjects: removeNewObjects}
	commitAttempted := false
	defer func() {
		if commitAttempted {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(cleanupCtx); err == nil {
			removeNewObjects(cleanupCtx)
			return
		}
		if result.id != "" {
			s.removeResultIfAborted(cleanupCtx, result)
		}
	}()
	// Allocate the transaction ID before any physical writes, so it is
	// available if the database connection is lost while saving an output.
	if err := tx.QueryRow(ctx, `SELECT pg_current_xact_id()::text`).Scan(&result.id); err != nil {
		return err
	}
	if converted.PDF != "" {
		item.PDFAssetID, err = saveAsset(ctx, assets, scope, item.ID, base+".pdf", converted.PDF, "application/pdf")
		if err != nil {
			return err
		}
	}
	if converted.Images != "" {
		item.ImagesAssetID, err = saveAsset(ctx, assets, scope, item.ID, base+"-图片.zip", converted.Images, "application/zip")
		if err != nil {
			return err
		}
	}
	item.Status = "done"
	item.BackendLabel = "LibreOffice"
	item.PageCount, item.PageDone = converted.Pages, converted.Pages
	item.Warnings = append(item.Warnings, converted.Warnings...)
	state := snapshot(current.state)
	for i := range state.Items {
		if state.Items[i].ID == item.ID {
			state.Items[i] = item
			break
		}
	}
	if err := saveBatch(ctx, tx, scope, state); err != nil {
		return err
	}
	commitAttempted = true
	if err := tx.Commit(ctx); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if errors.Is(err, pgx.ErrTxCommitRollback) {
			removeNewObjects(cleanupCtx)
			return err
		}
		status, statusErr := s.resultTransactionStatus(cleanupCtx, result.id)
		switch status {
		case "aborted":
			removeNewObjects(cleanupCtx)
			return err
		case "committed":
			// The response was lost after PostgreSQL committed the results.
		default:
			s.log.Warn("未确认 Word 转换事务的提交状态", "transaction_status", status, "commit_error", err, "status_error", statusErr)
			current.pendingCommit = &result
			if current.cancel != nil {
				current.cancel()
				current.cancel = nil
			}
			return errUnconfirmedCommit
		}
	}
	current.state = state
	s.publish(scope, current)
	return nil
}

func (s *Service) resultTransactionStatus(ctx context.Context, id string) (string, error) {
	var status string
	err := s.pool.QueryRow(ctx, `SELECT coalesce(pg_xact_status($1::text::xid8), '')`, id).Scan(&status)
	return status, err
}

func (s *Service) removeResultIfAborted(ctx context.Context, result resultTransaction) {
	status, err := s.resultTransactionStatus(ctx, result.id)
	if err != nil || (status != "committed" && status != "aborted") {
		s.log.Warn("未确认 Word 转换事务的最终状态", "transaction_status", status, "error", err)
		return
	}
	if status == "aborted" {
		result.removeNewObjects(ctx)
	}
}

func saveAsset(ctx context.Context, assets *artifact.Service, scope events.Scope, id, name, source, mime string) (string, error) {
	file, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer file.Close()
	asset, err := assets.Put(ctx, artifact.PutRequest{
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
