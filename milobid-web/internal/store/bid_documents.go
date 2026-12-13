package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// BidDocument 表示同一投标项目下的一份独立方案或文本。
//
// 支持 6 类文档：
//   - technical_plan: 技术标 / 施工组织设计
//   - business_response: 商务与资信响应文件
//   - special_scheme: 专项施工方案
//   - feasibility_report: 可行性研究报告
//   - clarification: 投标澄清 / 答疑回复
//   - custom_text: 自定义工程文本
type BidDocument struct {
	ID                         uuid.UUID       `json:"id"`
	ProjectID                  uuid.UUID       `json:"project_id"`
	TenantID                   uuid.UUID       `json:"tenant_id"`
	Name                       string          `json:"name"`
	DocType                    string          `json:"doc_type"`
	Status                     string          `json:"status"`
	IsPrimary                  bool            `json:"is_primary"`
	ParentDocID                *uuid.UUID      `json:"parent_doc_id,omitempty"`
	BidSectionID               string          `json:"bid_section_id"`
	BidSectionTitle            string          `json:"bid_section_title"`
	StrategyNote               string          `json:"strategy_note"`
	FocusPrompt                string          `json:"focus_prompt"`
	BidFormatMode              string          `json:"bid_format_mode"`
	ServiceTier                string          `json:"service_tier"`
	TargetPages                int32           `json:"target_pages"`
	Step                       string          `json:"step"`
	OutlineNodeCount           int32           `json:"outline_node_count"`
	AiSectionCount             int32           `json:"ai_section_count"`
	ContentCount               int32           `json:"content_count"`
	TotalWords                 int32           `json:"total_words"`
	EstimatedPages             int32           `json:"estimated_pages"`
	ConsistencySummary         json.RawMessage `json:"consistency_summary"`
	LatestScore                *float64        `json:"latest_score,omitempty"`
	LatestDocxAssetID          *uuid.UUID      `json:"latest_docx_asset_id,omitempty"`
	OutlineProjectName         string          `json:"outline_project_name"`
	OutlineProjectOverview     string          `json:"outline_project_overview"`
	OutlineWordControlSnapshot json.RawMessage `json:"outline_word_control_snapshot"`
	ContentGenerationRuntime   json.RawMessage `json:"content_generation_runtime"`
	Extra                      json.RawMessage `json:"extra"`
	OutlineSnapshot            json.RawMessage `json:"outline_snapshot"`
	GlobalFactsOverride        json.RawMessage `json:"global_facts_override"`
	CreatedBy                  *uuid.UUID      `json:"created_by,omitempty"`
	CreatedAt                  time.Time       `json:"created_at"`
	UpdatedAt                  time.Time       `json:"updated_at"`
}

// CreateBidDocumentParams 创建项目内方案/文本入参。
type CreateBidDocumentParams struct {
	ID                         *uuid.UUID
	ProjectID                  uuid.UUID
	TenantID                   uuid.UUID
	Name                       string
	DocType                    string
	Status                     string
	IsPrimary                  bool
	ParentDocID                *uuid.UUID
	BidSectionID               string
	BidSectionTitle            string
	StrategyNote               string
	FocusPrompt                string
	BidFormatMode              string
	ServiceTier                string
	TargetPages                int32
	Step                       string
	OutlineNodeCount           int32
	AiSectionCount             int32
	ContentCount               int32
	TotalWords                 int32
	EstimatedPages             int32
	ConsistencySummary         json.RawMessage
	LatestScore                *float64
	LatestDocxAssetID          *uuid.UUID
	OutlineProjectName         string
	OutlineProjectOverview     string
	OutlineWordControlSnapshot json.RawMessage
	ContentGenerationRuntime   json.RawMessage
	Extra                      json.RawMessage
	OutlineSnapshot            json.RawMessage
	GlobalFactsOverride        json.RawMessage
	CreatedBy                  *uuid.UUID
}

// UpdateBidDocumentMetaParams 更新方案/文本基础元信息入参。
type UpdateBidDocumentMetaParams struct {
	TenantID        uuid.UUID
	ProjectID       uuid.UUID
	DocumentID      uuid.UUID
	Name            string
	DocType         string
	Status          string
	BidSectionID    string
	BidSectionTitle string
	StrategyNote    string
	FocusPrompt     string
	BidFormatMode   string
	ServiceTier     string
	TargetPages     int32
}

// UpdateBidDocumentSnapshotParams 保存文档完整运行快照与统计摘要。
type UpdateBidDocumentSnapshotParams struct {
	TenantID                   uuid.UUID
	ProjectID                  uuid.UUID
	DocumentID                 uuid.UUID
	Step                       string
	Status                     string
	BidFormatMode              string
	ServiceTier                string
	TargetPages                int32
	OutlineNodeCount           int32
	AiSectionCount             int32
	ContentCount               int32
	TotalWords                 int32
	EstimatedPages             int32
	ConsistencySummary         json.RawMessage
	LatestDocxAssetID          *uuid.UUID
	OutlineProjectName         string
	OutlineProjectOverview     string
	OutlineWordControlSnapshot json.RawMessage
	ContentGenerationRuntime   json.RawMessage
	Extra                      json.RawMessage
	OutlineSnapshot            json.RawMessage
	GlobalFactsOverride        json.RawMessage
}

const bidDocumentColumns = `
id, project_id, tenant_id, name, doc_type, status, is_primary,
parent_doc_id, bid_section_id, bid_section_title,
strategy_note, focus_prompt, bid_format_mode, service_tier, target_pages,
step, outline_node_count, ai_section_count, content_count, total_words, estimated_pages,
consistency_summary, latest_score::double precision, latest_docx_asset_id,
outline_project_name, outline_project_overview,
outline_word_control_snapshot, content_generation_runtime, extra,
outline_snapshot, global_facts_override,
created_by, created_at, updated_at`

func scanBidDocument(row pgx.Row) (BidDocument, error) {
	var d BidDocument
	err := row.Scan(
		&d.ID, &d.ProjectID, &d.TenantID, &d.Name, &d.DocType, &d.Status, &d.IsPrimary,
		&d.ParentDocID, &d.BidSectionID, &d.BidSectionTitle,
		&d.StrategyNote, &d.FocusPrompt, &d.BidFormatMode, &d.ServiceTier, &d.TargetPages,
		&d.Step, &d.OutlineNodeCount, &d.AiSectionCount, &d.ContentCount, &d.TotalWords, &d.EstimatedPages,
		&d.ConsistencySummary, &d.LatestScore, &d.LatestDocxAssetID,
		&d.OutlineProjectName, &d.OutlineProjectOverview,
		&d.OutlineWordControlSnapshot, &d.ContentGenerationRuntime, &d.Extra,
		&d.OutlineSnapshot, &d.GlobalFactsOverride,
		&d.CreatedBy, &d.CreatedAt, &d.UpdatedAt,
	)
	return d, err
}

func nullableJSONBytes(raw json.RawMessage) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return []byte(raw)
}

const bidDocumentSummaryColumns = `
id, project_id, tenant_id, name, doc_type, status, is_primary,
parent_doc_id,
CASE WHEN bid_section_id = '' AND doc_type = 'technical_plan' AND outline_snapshot ? 'foundationReference'
     THEN COALESCE(outline_snapshot #>> '{foundationReference,sectionId}', '')
     ELSE bid_section_id END,
CASE WHEN bid_section_id = '' AND doc_type = 'technical_plan' AND outline_snapshot ? 'foundationReference'
     THEN COALESCE(outline_snapshot #>> '{foundationReference,sectionTitle}', '')
     ELSE bid_section_title END,
strategy_note, focus_prompt, bid_format_mode, service_tier, target_pages,
step, outline_node_count, ai_section_count, content_count, total_words, estimated_pages,
consistency_summary, latest_score::double precision, latest_docx_asset_id,
outline_project_name, outline_project_overview,
created_by, created_at, updated_at`

func scanBidDocumentSummary(row pgx.Row) (BidDocument, error) {
	var d BidDocument
	err := row.Scan(
		&d.ID, &d.ProjectID, &d.TenantID, &d.Name, &d.DocType, &d.Status, &d.IsPrimary,
		&d.ParentDocID, &d.BidSectionID, &d.BidSectionTitle,
		&d.StrategyNote, &d.FocusPrompt, &d.BidFormatMode, &d.ServiceTier, &d.TargetPages,
		&d.Step, &d.OutlineNodeCount, &d.AiSectionCount, &d.ContentCount, &d.TotalWords, &d.EstimatedPages,
		&d.ConsistencySummary, &d.LatestScore, &d.LatestDocxAssetID,
		&d.OutlineProjectName, &d.OutlineProjectOverview,
		&d.CreatedBy, &d.CreatedAt, &d.UpdatedAt,
	)
	return d, err
}

// ListBidDocumentSummaries 轻量列出项目内方案摘要，不读取 outline_snapshot / extra 等大 JSONB 字段。
func (q *Queries) ListBidDocumentSummaries(ctx context.Context, tenantID, projectID uuid.UUID, docType, status string) ([]BidDocument, error) {
	rows, err := q.db.Query(ctx, `
SELECT `+bidDocumentSummaryColumns+`
FROM bid_documents
WHERE tenant_id = $1
  AND project_id = $2
  AND deleted_at IS NULL
  AND ($3 = '' OR doc_type = $3)
  AND ($4 = '' OR status = $4)
ORDER BY is_primary DESC, updated_at DESC, created_at DESC`,
		tenantID, projectID, docType, status,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]BidDocument, 0)
	for rows.Next() {
		d, err := scanBidDocumentSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetBidDocumentSummary 轻量读取单份方案元信息，不读取大快照字段。
func (q *Queries) GetBidDocumentSummary(ctx context.Context, tenantID, projectID, docID uuid.UUID) (BidDocument, error) {
	row := q.db.QueryRow(ctx, `
SELECT `+bidDocumentSummaryColumns+`
FROM bid_documents
WHERE tenant_id = $1 AND project_id = $2 AND id = $3 AND deleted_at IS NULL`,
		tenantID, projectID, docID,
	)
	return scanBidDocumentSummary(row)
}

// OutlineNodeProgressStat 仅包含进度统计所需的目录节点轻量列，避免拉取整篇正文 HTML。
type OutlineNodeProgressStat struct {
	NodeID       uuid.UUID
	ExternalID   string
	ParentNodeID *uuid.UUID
	ContentMode  string
	HasContent   bool
	ContentChars int
	Content      string
}

// ListOutlineNodeProgressStats 查询项目目录节点进度元数据；includeContent 为 false 时不读取正文 HTML。
func (q *Queries) ListOutlineNodeProgressStats(ctx context.Context, tenantID, projectID uuid.UUID, includeContent bool) ([]OutlineNodeProgressStat, error) {
	rows, err := q.db.Query(ctx, `
SELECT node_id,
       COALESCE(external_id, ''),
       parent_node_id,
       COALESCE(content_mode, ''),
       (btrim(COALESCE(content, '')) <> ''),
       char_length(COALESCE(content, '')),
       CASE WHEN $3 THEN COALESCE(content, '') ELSE '' END
FROM technical_plan_outline_nodes
WHERE tenant_id = $1 AND project_id = $2`,
		tenantID, projectID, includeContent,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]OutlineNodeProgressStat, 0)
	for rows.Next() {
		var item OutlineNodeProgressStat
		if err := rows.Scan(
			&item.NodeID,
			&item.ExternalID,
			&item.ParentNodeID,
			&item.ContentMode,
			&item.HasContent,
			&item.ContentChars,
			&item.Content,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListBidDocuments 列出指定项目内的全部方案与文本（主投标版优先，其次按更新时间倒序）。
func (q *Queries) ListBidDocuments(ctx context.Context, tenantID, projectID uuid.UUID, docType, status string) ([]BidDocument, error) {
	rows, err := q.db.Query(ctx, `
SELECT `+bidDocumentColumns+`
FROM bid_documents
WHERE tenant_id = $1
  AND project_id = $2
  AND deleted_at IS NULL
  AND ($3 = '' OR doc_type = $3)
  AND ($4 = '' OR status = $4)
ORDER BY is_primary DESC, updated_at DESC, created_at DESC`,
		tenantID, projectID, docType, status,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]BidDocument, 0)
	for rows.Next() {
		d, err := scanBidDocument(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// CountBidDocumentsByProject 统计项目内未删除文档数量。
func (q *Queries) CountBidDocumentsByProject(ctx context.Context, tenantID, projectID uuid.UUID) (int64, error) {
	var n int64
	err := q.db.QueryRow(ctx, `
SELECT count(*) FROM bid_documents
WHERE tenant_id = $1 AND project_id = $2 AND deleted_at IS NULL`,
		tenantID, projectID,
	).Scan(&n)
	return n, err
}

// GetBidDocument 获取单份方案/文本。
func (q *Queries) GetBidDocument(ctx context.Context, tenantID, projectID, docID uuid.UUID) (BidDocument, error) {
	row := q.db.QueryRow(ctx, `
SELECT `+bidDocumentColumns+`
FROM bid_documents
WHERE tenant_id = $1 AND project_id = $2 AND id = $3 AND deleted_at IS NULL`,
		tenantID, projectID, docID,
	)
	return scanBidDocument(row)
}

// GetPrimaryBidDocument 获取项目当前主投标方案（无主方案时返回最新一条）。
func (q *Queries) GetPrimaryBidDocument(ctx context.Context, tenantID, projectID uuid.UUID) (BidDocument, error) {
	row := q.db.QueryRow(ctx, `
SELECT `+bidDocumentColumns+`
FROM bid_documents
WHERE tenant_id = $1 AND project_id = $2 AND deleted_at IS NULL
ORDER BY is_primary DESC, updated_at DESC
LIMIT 1`,
		tenantID, projectID,
	)
	return scanBidDocument(row)
}

// CreateBidDocument 创建方案/文本（不设数量上限）。
func (q *Queries) CreateBidDocument(ctx context.Context, arg CreateBidDocumentParams) (BidDocument, error) {
	if arg.IsPrimary {
		if _, err := q.db.Exec(ctx, `
UPDATE bid_documents SET is_primary = false, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND is_primary = true AND deleted_at IS NULL`,
			arg.TenantID, arg.ProjectID,
		); err != nil {
			return BidDocument{}, err
		}
	}
	docID := uuid.New()
	if arg.ID != nil && *arg.ID != uuid.Nil {
		docID = *arg.ID
	}
	row := q.db.QueryRow(ctx, `
INSERT INTO bid_documents (
    id, project_id, tenant_id, name, doc_type, status, is_primary,
    parent_doc_id, bid_section_id, bid_section_title,
    strategy_note, focus_prompt, bid_format_mode, service_tier, target_pages,
    step, outline_node_count, ai_section_count, content_count, total_words, estimated_pages,
    consistency_summary, latest_score, latest_docx_asset_id,
    outline_project_name, outline_project_overview,
    outline_word_control_snapshot, content_generation_runtime, extra,
    outline_snapshot, global_facts_override, created_by
)
VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10,
    $11, $12, $13, $14, $15,
    $16, $17, $18, $19, $20, $21,
    $22::jsonb, $23, $24,
    $25, $26,
    $27::jsonb, $28::jsonb, $29::jsonb,
    $30::jsonb, $31::jsonb, $32
)
RETURNING `+bidDocumentColumns,
		docID, arg.ProjectID, arg.TenantID, arg.Name, arg.DocType, arg.Status, arg.IsPrimary,
		arg.ParentDocID, arg.BidSectionID, arg.BidSectionTitle,
		arg.StrategyNote, arg.FocusPrompt, arg.BidFormatMode, arg.ServiceTier, arg.TargetPages,
		arg.Step, arg.OutlineNodeCount, arg.AiSectionCount, arg.ContentCount, arg.TotalWords, arg.EstimatedPages,
		jsonBytesOrDefault(arg.ConsistencySummary, "{}"), arg.LatestScore, arg.LatestDocxAssetID,
		arg.OutlineProjectName, arg.OutlineProjectOverview,
		nullableJSONBytes(arg.OutlineWordControlSnapshot),
		nullableJSONBytes(arg.ContentGenerationRuntime),
		jsonBytesOrDefault(arg.Extra, "{}"),
		jsonBytesOrDefault(arg.OutlineSnapshot, "{}"),
		nullableJSONBytes(arg.GlobalFactsOverride),
		arg.CreatedBy,
	)
	return scanBidDocument(row)
}

// UpdateBidDocumentMeta 更新方案/文本基础信息。
func (q *Queries) UpdateBidDocumentMeta(ctx context.Context, arg UpdateBidDocumentMetaParams) (BidDocument, error) {
	row := q.db.QueryRow(ctx, `
UPDATE bid_documents
SET name = $4,
    doc_type = $5,
    status = $6,
    bid_section_id = $7,
    bid_section_title = $8,
    strategy_note = $9,
    focus_prompt = $10,
    bid_format_mode = $11,
    service_tier = $12,
    target_pages = $13,
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND id = $3 AND deleted_at IS NULL
RETURNING `+bidDocumentColumns,
		arg.TenantID, arg.ProjectID, arg.DocumentID,
		arg.Name, arg.DocType, arg.Status,
		arg.BidSectionID, arg.BidSectionTitle,
		arg.StrategyNote, arg.FocusPrompt,
		arg.BidFormatMode, arg.ServiceTier, arg.TargetPages,
	)
	return scanBidDocument(row)
}

// UpdateBidDocumentSnapshot 将工作副本最新快照与统计写回方案表。
func (q *Queries) UpdateBidDocumentSnapshot(ctx context.Context, arg UpdateBidDocumentSnapshotParams) error {
	_, err := q.db.Exec(ctx, `
UPDATE bid_documents
SET step = $4,
    status = CASE WHEN $5 <> '' THEN $5 ELSE status END,
    bid_format_mode = CASE WHEN $6 <> '' THEN $6 ELSE bid_format_mode END,
    service_tier = CASE WHEN $7 <> '' THEN $7 ELSE service_tier END,
    target_pages = $8,
    outline_node_count = $9,
    ai_section_count = $10,
    content_count = $11,
    total_words = $12,
    estimated_pages = $13,
    consistency_summary = $14::jsonb,
    latest_docx_asset_id = COALESCE($15, latest_docx_asset_id),
    outline_project_name = $16,
    outline_project_overview = $17,
    outline_word_control_snapshot = COALESCE($18::jsonb, outline_word_control_snapshot),
    content_generation_runtime = COALESCE($19::jsonb, content_generation_runtime),
    extra = extra || $20::jsonb,
    outline_snapshot = $21::jsonb,
    global_facts_override = COALESCE($22::jsonb, global_facts_override),
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND id = $3 AND deleted_at IS NULL`,
		arg.TenantID, arg.ProjectID, arg.DocumentID,
		arg.Step, arg.Status, arg.BidFormatMode, arg.ServiceTier, arg.TargetPages,
		arg.OutlineNodeCount, arg.AiSectionCount, arg.ContentCount, arg.TotalWords, arg.EstimatedPages,
		jsonBytesOrDefault(arg.ConsistencySummary, "{}"), arg.LatestDocxAssetID,
		arg.OutlineProjectName, arg.OutlineProjectOverview,
		nullableJSONBytes(arg.OutlineWordControlSnapshot),
		nullableJSONBytes(arg.ContentGenerationRuntime),
		jsonBytesOrDefault(arg.Extra, "{}"),
		jsonBytesOrDefault(arg.OutlineSnapshot, "{}"),
		nullableJSONBytes(arg.GlobalFactsOverride),
	)
	return err
}

// SetPrimaryBidDocument 将指定方案设为主投标版（清除同项目其他主标记）。
func (q *Queries) SetPrimaryBidDocument(ctx context.Context, tenantID, projectID, docID uuid.UUID) error {
	if _, err := q.db.Exec(ctx, `
UPDATE bid_documents SET is_primary = false, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND is_primary = true AND id <> $3 AND deleted_at IS NULL`,
		tenantID, projectID, docID,
	); err != nil {
		return err
	}
	tag, err := q.db.Exec(ctx, `
UPDATE bid_documents SET is_primary = true, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND id = $3 AND deleted_at IS NULL`,
		tenantID, projectID, docID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// UpdateBidDocumentScore 回写最近一次 AI 模拟评标百分制得分。
func (q *Queries) UpdateBidDocumentScore(ctx context.Context, tenantID, projectID, docID uuid.UUID, score float64) error {
	_, err := q.db.Exec(ctx, `
UPDATE bid_documents
SET latest_score = $4, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND id = $3 AND deleted_at IS NULL`,
		tenantID, projectID, docID, score,
	)
	return err
}

// UpdateBidDocumentLatestAsset 回写最新导出 Word 资产 ID。
func (q *Queries) UpdateBidDocumentLatestAsset(ctx context.Context, tenantID, projectID, docID, assetID uuid.UUID) error {
	_, err := q.db.Exec(ctx, `
UPDATE bid_documents
SET latest_docx_asset_id = $4, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND id = $3 AND deleted_at IS NULL`,
		tenantID, projectID, docID, assetID,
	)
	return err
}

// SoftDeleteBidDocument 软删除指定方案/文本。
func (q *Queries) SoftDeleteBidDocument(ctx context.Context, tenantID, projectID, docID uuid.UUID) (bool, error) {
	tag, err := q.db.Exec(ctx, `
UPDATE bid_documents
SET deleted_at = now(), is_primary = false, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND id = $3 AND deleted_at IS NULL`,
		tenantID, projectID, docID,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// GetActiveDocumentID 读取项目当前在工作副本中的 active_document_id。
func (q *Queries) GetActiveDocumentID(ctx context.Context, tenantID, projectID uuid.UUID) (*uuid.UUID, error) {
	var id *uuid.UUID
	err := q.db.QueryRow(ctx, `
SELECT active_document_id FROM technical_plan_meta
WHERE tenant_id = $1 AND project_id = $2`,
		tenantID, projectID,
	).Scan(&id)
	if err != nil {
		return nil, err
	}
	return id, nil
}

// SetActiveDocumentID 更新项目当前活跃文档 ID。
func (q *Queries) SetActiveDocumentID(ctx context.Context, tenantID, projectID uuid.UUID, docID *uuid.UUID) error {
	_, err := q.db.Exec(ctx, `
UPDATE technical_plan_meta
SET active_document_id = $3, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2`,
		tenantID, projectID, docID,
	)
	return err
}

// TagAssetDocument 绑定导出资产到具体方案/文本。
func (q *Queries) TagAssetDocument(ctx context.Context, tenantID, assetID, docID uuid.UUID) error {
	_, err := q.db.Exec(ctx, `
UPDATE assets SET document_id = $3
WHERE tenant_id = $1 AND id = $2 AND deleted_at IS NULL`,
		tenantID, assetID, docID,
	)
	return err
}

// ListDocumentNamesByAssets 批量查询项目内资产对应的 document_id 与方案名称。
func (q *Queries) ListDocumentNamesByAssets(ctx context.Context, tenantID, projectID uuid.UUID) (map[uuid.UUID]struct {
	DocumentID   uuid.UUID
	DocumentName string
	DocType      string
}, error) {
	rows, err := q.db.Query(ctx, `
SELECT a.id, d.id, d.name, d.doc_type
FROM assets a
JOIN bid_documents d ON d.id = a.document_id
WHERE a.tenant_id = $1
  AND a.project_id = $2
  AND a.deleted_at IS NULL
  AND a.document_id IS NOT NULL`,
		tenantID, projectID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[uuid.UUID]struct {
		DocumentID   uuid.UUID
		DocumentName string
		DocType      string
	})
	for rows.Next() {
		var assetID, docID uuid.UUID
		var name, docType string
		if err := rows.Scan(&assetID, &docID, &name, &docType); err != nil {
			return nil, err
		}
		out[assetID] = struct {
			DocumentID   uuid.UUID
			DocumentName string
			DocType      string
		}{DocumentID: docID, DocumentName: name, DocType: docType}
	}
	return out, rows.Err()
}
