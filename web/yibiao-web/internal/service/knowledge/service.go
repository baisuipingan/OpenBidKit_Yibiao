package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/docparse"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/store"
)

// SetDocumentParser applies tenant settings to new knowledge imports.
func (s *Service) SetDocumentParser(parse func(context.Context, string, string) (*docparse.Result, error)) {
	s.parseDocument = parse
}

// 文档状态。
const (
	StatusPending            = "pending" // 刚上传
	StatusParsing            = "parsing" // 解析中
	StatusAwaitingExtraction = "awaiting_extraction"
	StatusAnalyzing          = "analyzing" // AI 提炼中
	// StatusReady 处理完成。
	//
	// **命名约定**：前端和桌面版都用 "success"。
	// 用 "ready" 会让设置页的知识库选择器过滤不到文档
	// （它只认 status === 'success'）。
	StatusReady = "success"
	StatusError = "error" // 失败
)

// Service 编排知识库的文档处理流程。
//
// 流程：
//
//	上传 → 保存原件 → 解析 markdown → 存 markdown → 切块 → 存块
//	     → （AI 提炼，异步）→ 存知识条目 → ready
//
// 为什么要分两段（解析 / 提炼）：
//
//	解析是纯本地计算，秒级；提炼要调模型，分钟级。
//	分开后解析完就能看到块和过滤结果，用户不用干等。
type Service struct {
	pool          *pgxpool.Pool
	q             *store.Queries
	artifacts     *artifact.Service
	log           *slog.Logger
	parseDocument func(context.Context, string, string) (*docparse.Result, error)

	// workspaceDir 临时文件目录（上传的原始文件先落这里再解析）
	workspaceDir string
}

// New 创建服务。
func New(pool *pgxpool.Pool, artifacts *artifact.Service, workspaceDir string, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		pool:         pool,
		q:            store.New(pool),
		artifacts:    artifacts,
		workspaceDir: workspaceDir,
		log:          log,
		parseDocument: func(ctx context.Context, _, path string) (*docparse.Result, error) {
			return docparse.ToMarkdown(ctx, path)
		},
	}
}

// UploadRequest 是上传请求。
type UploadRequest struct {
	TenantID  string
	ProjectID string // 可空：用户级知识库
	FolderID  string
	OwnerID   string
	// Files 本地文件路径（由 HTTP 层从上传解析得到）
	Files []string
}

// UploadResult 是上传结果。
type UploadResult struct {
	Documents []*DocumentView `json:"documents"`
	Errors    []string        `json:"errors,omitempty"`
}

// Upload retains original files before their background preparation starts.
func (s *Service) Upload(ctx context.Context, req UploadRequest) (*UploadResult, error) {
	tenantID, err := uuid.Parse(req.TenantID)
	if err != nil {
		return nil, fmt.Errorf("租户标识非法")
	}

	folderID, err := uuid.Parse(req.FolderID)
	if err != nil {
		return nil, fmt.Errorf("文件夹标识非法")
	}

	var projectID *uuid.UUID
	if req.ProjectID != "" {
		pid, err := uuid.Parse(req.ProjectID)
		if err != nil {
			return nil, fmt.Errorf("项目标识非法")
		}
		projectID = &pid
	}

	// 校验文件夹归属
	if _, err := s.q.GetKnowledgeFolder(ctx, store.GetKnowledgeFolderParams{
		FolderID: folderID, TenantID: tenantID,
	}); err != nil {
		return nil, fmt.Errorf("文件夹不存在")
	}

	out := &UploadResult{Documents: make([]*DocumentView, 0, len(req.Files))}

	for _, path := range req.Files {
		doc, err := s.registerOriginal(ctx, tenantID, projectID, folderID, req.OwnerID, path)
		if err != nil {
			out.Errors = append(out.Errors, fmt.Sprintf("%s: %v", filepath.Base(path), err))
			continue
		}
		out.Documents = append(out.Documents, doc)
	}

	return out, nil
}

func (s *Service) registerOriginal(
	ctx context.Context,
	tenantID uuid.UUID,
	projectID *uuid.UUID,
	folderID uuid.UUID,
	ownerID string,
	path string,
) (*DocumentView, error) {
	fileName := filepath.Base(path)
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(fileName), "."))

	// 1. 原始文件入库
	sourceAsset, err := s.putFile(ctx, tenantID, projectID, ownerID, path, fileName, "knowledge-source")
	if err != nil {
		return nil, fmt.Errorf("保存原始文件失败: %w", err)
	}

	sourceAssetUUID := uuid.MustParse(sourceAsset.ID)
	doc, err := s.q.CreateKnowledgeDocument(ctx, store.CreateKnowledgeDocumentParams{
		TenantID:        tenantID,
		ProjectID:       projectID,
		FolderID:        folderID,
		FileName:        fileName,
		SourceAssetID:   &sourceAssetUUID,
		MarkdownAssetID: nil,
		MarkdownChars:   0,
		SourceExtension: pgtype.Text{String: ext, Valid: true},
		Status:          StatusPending,
		ParserLabel:     pgtype.Text{},
		SortOrder:       0,
	})
	if err != nil {
		return nil, fmt.Errorf("创建文档记录失败: %w", err)
	}
	return toDocumentView(doc), nil
}

// ParseOriginal uses the retained source for both the first run and a retry.
func (s *Service) ParseOriginal(ctx context.Context, doc store.KnowledgeDocument, ownerID string) error {
	if doc.SourceAssetID == nil {
		return fmt.Errorf("原始文件不存在，请重新上传")
	}
	tenantID := doc.TenantID
	if err := s.q.UpdateDocumentStatus(ctx, store.UpdateDocumentStatusParams{
		DocumentID: doc.DocumentID, TenantID: tenantID,
		Status: StatusParsing, Progress: 15, Message: "正在解析文档",
	}); err != nil {
		return err
	}
	if err := os.MkdirAll(s.workspaceDir, 0o700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(s.workspaceDir, "source-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	source, _, err := s.artifacts.GetByID(ctx, tenantID.String(), doc.SourceAssetID.String())
	if err != nil {
		return fmt.Errorf("读取原始文件失败: %w", err)
	}
	defer source.Close()
	path := filepath.Join(dir, "source"+filepath.Ext(doc.FileName))
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, source)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	result, err := s.parseDocument(ctx, tenantID.String(), path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(result.Markdown) == "" {
		return fmt.Errorf("文档未解析出有效内容")
	}
	blocks := Filter(MergeSemantic(SplitBlocks(result.Markdown)))
	filtered := countKnowledgeFiltered(blocks)
	if len(blocks) == filtered {
		return fmt.Errorf("筛选后没有可提炼的内容")
	}
	return s.saveParsedDocument(ctx, doc, ownerID, result, blocks, filtered)
}

func countKnowledgeFiltered(blocks []Block) int {
	count := 0
	for _, block := range blocks {
		if block.Filtered {
			count++
		}
	}
	return count
}

func (s *Service) saveParsedDocument(ctx context.Context, doc store.KnowledgeDocument, ownerID string, parsed *docparse.Result, blocks []Block, filtered int) error {
	scope := storage.Scope{TenantID: doc.TenantID.String()}
	if doc.ProjectID != nil {
		scope.ProjectID = doc.ProjectID.String()
	}
	md, err := s.artifacts.Put(ctx, artifact.PutRequest{
		Scope: scope, OwnerID: ownerID, Name: doc.FileName + ".md", Kind: "knowledge-markdown",
		Content: strings.NewReader(parsed.Markdown), Size: int64(len(parsed.Markdown)), Source: "user",
	})
	if err != nil {
		return err
	}
	mdID := uuid.MustParse(md.ID)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.DeleteBlocksByDocument(ctx, doc.DocumentID); err != nil {
			return err
		}
		for i, block := range blocks {
			if err := q.InsertKnowledgeBlock(ctx, store.InsertKnowledgeBlockParams{
				TenantID: doc.TenantID, DocumentID: doc.DocumentID, BlockID: block.ID,
				Type: string(block.Type), HeadingPath: marshalHeadingPath(block.HeadingPath), Content: block.Content,
				ContentChars: int32(contentChars(block.Content)), IsFiltered: block.Filtered,
				FilterReason: pgtype.Text{String: block.FilterReason, Valid: block.Filtered}, SortOrder: int32(i),
			}); err != nil {
				return err
			}
		}
		if err := q.UpdateDocumentStats(ctx, store.UpdateDocumentStatsParams{
			DocumentID: doc.DocumentID, TenantID: doc.TenantID, BlockCount: int32(len(blocks)),
			FilteredBlockCount: int32(filtered), DiscardedBlockCount: int32(filtered),
		}); err != nil {
			return err
		}
		return q.UpdateDocumentMarkdown(ctx, store.UpdateDocumentMarkdownParams{
			DocumentID: doc.DocumentID, TenantID: doc.TenantID, MarkdownAssetID: &mdID,
			MarkdownChars: int32(len([]rune(parsed.Markdown))), Status: StatusAwaitingExtraction, Progress: 40,
			Message: "已解析，等待提炼", ParserLabel: pgtype.Text{String: parsed.ParserLabel, Valid: parsed.ParserLabel != ""},
		})
	})
}

// putFile saves a local file with the configured artifact store.
func (s *Service) putFile(
	ctx context.Context,
	tenantID uuid.UUID,
	projectID *uuid.UUID,
	ownerID, path, name, kind string,
) (*artifact.Asset, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}

	scope := storage.Scope{TenantID: tenantID.String()}
	if projectID != nil {
		scope.ProjectID = projectID.String()
	}

	return s.artifacts.Put(ctx, artifact.PutRequest{
		Scope:   scope,
		Name:    name,
		Kind:    kind,
		Content: f,
		Size:    info.Size(),
		Source:  "user",
		OwnerID: ownerID,
	})
}

// DocumentView 是文档视图。
type DocumentView struct {
	DocumentID         string `json:"documentId"`
	FolderID           string `json:"folderId"`
	FileName           string `json:"fileName"`
	Status             string `json:"status"`
	Progress           int    `json:"progress"`
	Message            string `json:"message"`
	Error              string `json:"error,omitempty"`
	MarkdownChars      int    `json:"markdownChars"`
	ItemCount          int    `json:"itemCount"`
	BlockCount         int    `json:"blockCount"`
	FilteredBlockCount int    `json:"filteredBlockCount"`
	CandidateItemCount int    `json:"candidateItemCount"`
	ParserLabel        string `json:"parserLabel,omitempty"`
	SortOrder          int    `json:"sortOrder"`
	CreatedAt          string `json:"createdAt"`
	UpdatedAt          string `json:"updatedAt"`
}

// toDocumentView 转视图。
func toDocumentView(d store.KnowledgeDocument) *DocumentView {
	v := &DocumentView{
		DocumentID:         d.DocumentID.String(),
		FolderID:           d.FolderID.String(),
		FileName:           d.FileName,
		Status:             d.Status,
		Progress:           int(d.Progress),
		Message:            d.Message,
		MarkdownChars:      int(d.MarkdownChars),
		ItemCount:          int(d.ItemCount),
		BlockCount:         int(d.BlockCount),
		FilteredBlockCount: int(d.FilteredBlockCount),
		CandidateItemCount: int(d.CandidateItemCount),
		SortOrder:          int(d.SortOrder),
		CreatedAt:          d.CreatedAt.Format(time.RFC3339),
		UpdatedAt:          d.UpdatedAt.Format(time.RFC3339),
	}
	if d.Error.Valid {
		v.Error = d.Error.String
	}
	if d.ParserLabel.Valid {
		v.ParserLabel = d.ParserLabel.String
	}
	return v
}

func marshalHeadingPath(path []string) []byte {
	raw, _ := json.Marshal(path)
	return raw
}

// GetAsset 读取资产内容（用于读 markdown）。
func (s *Service) GetAsset(ctx context.Context, tenantID, assetID string) (io.ReadCloser, *artifact.Asset, error) {
	return s.artifacts.GetByID(ctx, tenantID, assetID)
}
