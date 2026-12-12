package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// BidPlanVariant 表示同项目的一份候选投标方案快照。
type BidPlanVariant struct {
	ID                 uuid.UUID       `json:"id"`
	ProjectID          uuid.UUID       `json:"project_id"`
	TenantID           uuid.UUID       `json:"tenant_id"`
	Name               string          `json:"name"`
	StrategyNote       string          `json:"strategy_note"`
	ServiceTier        string          `json:"service_tier"`
	BidFormatMode      string          `json:"bid_format_mode"`
	IsActive           bool            `json:"is_active"`
	TotalWords         int32           `json:"total_words"`
	EstimatedPages     int32           `json:"estimated_pages"`
	OutlineSnapshot    json.RawMessage `json:"outline_snapshot"`
	GlobalFacts        json.RawMessage `json:"global_facts"`
	ConsistencySummary json.RawMessage `json:"consistency_summary"`
	DocxAssetID        *uuid.UUID      `json:"docx_asset_id,omitempty"`
	LatestScore        *float64        `json:"latest_score,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
}

// CreateBidPlanVariantParams 创建候选方案快照的入参。
type CreateBidPlanVariantParams struct {
	ProjectID          uuid.UUID
	TenantID           uuid.UUID
	Name               string
	StrategyNote       string
	ServiceTier        string
	BidFormatMode      string
	IsActive           bool
	TotalWords         int32
	EstimatedPages     int32
	OutlineSnapshot    json.RawMessage
	GlobalFacts        json.RawMessage
	ConsistencySummary json.RawMessage
	DocxAssetID        *uuid.UUID
	LatestScore        *float64
}

// BidEvaluation 表示一次 AI 模拟评标主记录。
type BidEvaluation struct {
	ID               uuid.UUID       `json:"id"`
	ProjectID        uuid.UUID       `json:"project_id"`
	TenantID         uuid.UUID       `json:"tenant_id"`
	VariantID        *uuid.UUID      `json:"variant_id,omitempty"`
	Status           string          `json:"status"`
	ModelName        string          `json:"model_name"`
	TotalWeight      float64         `json:"total_weight"`
	TotalScore       float64         `json:"total_score"`
	NormalizedScore  float64         `json:"normalized_score"`
	OverallComment   string          `json:"overall_comment"`
	RationalityCheck json.RawMessage `json:"rationality_check"`
	ErrorMessage     string          `json:"error_message"`
	CreatedAt        time.Time       `json:"created_at"`
	CompletedAt      *time.Time      `json:"completed_at,omitempty"`
}

// BidEvaluationItem 表示模拟评标中的逐条评分项明细。
type BidEvaluationItem struct {
	ID               uuid.UUID       `json:"id"`
	EvaluationID     uuid.UUID       `json:"evaluation_id"`
	SortOrder        int32           `json:"sort_order"`
	CriterionTitle   string          `json:"criterion_title"`
	CriterionDetail  string          `json:"criterion_detail"`
	MaxScore         float64         `json:"max_score"`
	AwardedScore     float64         `json:"awarded_score"`
	DeductionReasons json.RawMessage `json:"deduction_reasons"`
	ImprovementTips  json.RawMessage `json:"improvement_tips"`
	MatchedSections  json.RawMessage `json:"matched_sections"`
}

// CreateBidEvaluationParams 创建模拟评标任务入参。
type CreateBidEvaluationParams struct {
	ProjectID   uuid.UUID
	TenantID    uuid.UUID
	VariantID   *uuid.UUID
	Status      string
	ModelName   string
	TotalWeight float64
}

// CompleteBidEvaluationParams 保存评标完成结果入参。
type CompleteBidEvaluationParams struct {
	TenantID         uuid.UUID
	EvaluationID     uuid.UUID
	ModelName        string
	TotalWeight      float64
	TotalScore       float64
	NormalizedScore  float64
	OverallComment   string
	RationalityCheck json.RawMessage
}

// CreateBidEvaluationItemParams 插入评标逐条明细入参。
type CreateBidEvaluationItemParams struct {
	SortOrder        int32
	CriterionTitle   string
	CriterionDetail  string
	MaxScore         float64
	AwardedScore     float64
	DeductionReasons json.RawMessage
	ImprovementTips  json.RawMessage
	MatchedSections  json.RawMessage
}

func jsonBytesOrDefault(raw json.RawMessage, fallback string) []byte {
	if len(raw) == 0 {
		return []byte(fallback)
	}
	return []byte(raw)
}

func scanBidPlanVariant(row pgx.Row) (BidPlanVariant, error) {
	var v BidPlanVariant
	err := row.Scan(
		&v.ID, &v.ProjectID, &v.TenantID, &v.Name, &v.StrategyNote, &v.ServiceTier, &v.BidFormatMode,
		&v.IsActive, &v.TotalWords, &v.EstimatedPages, &v.OutlineSnapshot, &v.GlobalFacts,
		&v.ConsistencySummary, &v.DocxAssetID, &v.LatestScore, &v.CreatedAt, &v.UpdatedAt,
	)
	return v, err
}

func scanBidEvaluation(row pgx.Row) (BidEvaluation, error) {
	var ev BidEvaluation
	err := row.Scan(
		&ev.ID, &ev.ProjectID, &ev.TenantID, &ev.VariantID, &ev.Status, &ev.ModelName,
		&ev.TotalWeight, &ev.TotalScore, &ev.NormalizedScore, &ev.OverallComment,
		&ev.RationalityCheck, &ev.ErrorMessage, &ev.CreatedAt, &ev.CompletedAt,
	)
	return ev, err
}

// ListBidPlanVariants 列出当前项目全部候选版本（主投标版优先，其次按创建时间倒序）。
func (q *Queries) ListBidPlanVariants(ctx context.Context, tenantID, projectID uuid.UUID) ([]BidPlanVariant, error) {
	rows, err := q.db.Query(ctx, `
SELECT id, project_id, tenant_id, name, strategy_note, service_tier, bid_format_mode,
       is_active, total_words, estimated_pages, outline_snapshot, global_facts,
       consistency_summary, docx_asset_id, latest_score::double precision,
       created_at, updated_at
FROM bid_plan_variants
WHERE tenant_id = $1 AND project_id = $2
ORDER BY is_active DESC, created_at DESC`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BidPlanVariant, 0)
	for rows.Next() {
		v, err := scanBidPlanVariant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// CountBidPlanVariants 统计项目下候选方案数量。
func (q *Queries) CountBidPlanVariants(ctx context.Context, tenantID, projectID uuid.UUID) (int64, error) {
	var n int64
	err := q.db.QueryRow(ctx, `
SELECT count(*) FROM bid_plan_variants WHERE tenant_id = $1 AND project_id = $2`, tenantID, projectID).Scan(&n)
	return n, err
}

// GetBidPlanVariant 获取单个候选方案。
func (q *Queries) GetBidPlanVariant(ctx context.Context, tenantID, projectID, variantID uuid.UUID) (BidPlanVariant, error) {
	row := q.db.QueryRow(ctx, `
SELECT id, project_id, tenant_id, name, strategy_note, service_tier, bid_format_mode,
       is_active, total_words, estimated_pages, outline_snapshot, global_facts,
       consistency_summary, docx_asset_id, latest_score::double precision,
       created_at, updated_at
FROM bid_plan_variants
WHERE tenant_id = $1 AND project_id = $2 AND id = $3`, tenantID, projectID, variantID)
	return scanBidPlanVariant(row)
}

// CreateBidPlanVariant 创建候选方案。
func (q *Queries) CreateBidPlanVariant(ctx context.Context, arg CreateBidPlanVariantParams) (BidPlanVariant, error) {
	if arg.IsActive {
		if _, err := q.db.Exec(ctx, `
UPDATE bid_plan_variants SET is_active = false, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND is_active = true`, arg.TenantID, arg.ProjectID); err != nil {
			return BidPlanVariant{}, err
		}
	}
	row := q.db.QueryRow(ctx, `
INSERT INTO bid_plan_variants (
  project_id, tenant_id, name, strategy_note, service_tier, bid_format_mode,
  is_active, total_words, estimated_pages, outline_snapshot, global_facts,
  consistency_summary, docx_asset_id, latest_score
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11::jsonb, $12::jsonb, $13, $14)
RETURNING id, project_id, tenant_id, name, strategy_note, service_tier, bid_format_mode,
          is_active, total_words, estimated_pages, outline_snapshot, global_facts,
          consistency_summary, docx_asset_id, latest_score::double precision,
          created_at, updated_at`,
		arg.ProjectID, arg.TenantID, arg.Name, arg.StrategyNote, arg.ServiceTier, arg.BidFormatMode,
		arg.IsActive, arg.TotalWords, arg.EstimatedPages,
		jsonBytesOrDefault(arg.OutlineSnapshot, "{}"),
		jsonBytesOrDefault(arg.GlobalFacts, "[]"),
		jsonBytesOrDefault(arg.ConsistencySummary, "{}"),
		arg.DocxAssetID, arg.LatestScore,
	)
	return scanBidPlanVariant(row)
}

// SetActiveBidPlanVariant 将指定方案设为主投标版本。
func (q *Queries) SetActiveBidPlanVariant(ctx context.Context, tenantID, projectID, variantID uuid.UUID) error {
	tag, err := q.db.Exec(ctx, `
UPDATE bid_plan_variants
SET is_active = (id = $3), updated_at = now()
WHERE tenant_id = $1 AND project_id = $2`, tenantID, projectID, variantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// UpdateBidPlanVariantScore 回写最近一次模拟评标折算百分制得分（同时同步至 bid_documents）。
func (q *Queries) UpdateBidPlanVariantScore(ctx context.Context, tenantID, projectID, variantID uuid.UUID, score float64) error {
	_, err := q.db.Exec(ctx, `
UPDATE bid_plan_variants
SET latest_score = $4, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND id = $3`, tenantID, projectID, variantID, score)
	_, _ = q.db.Exec(ctx, `
UPDATE bid_documents
SET latest_score = $4, updated_at = now()
WHERE tenant_id = $1 AND project_id = $2 AND id = $3 AND deleted_at IS NULL`, tenantID, projectID, variantID, score)
	return err
}

// DeleteBidPlanVariant 删除指定候选方案。
func (q *Queries) DeleteBidPlanVariant(ctx context.Context, tenantID, projectID, variantID uuid.UUID) (bool, error) {
	tag, err := q.db.Exec(ctx, `
DELETE FROM bid_plan_variants WHERE tenant_id = $1 AND project_id = $2 AND id = $3`, tenantID, projectID, variantID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// CreateBidEvaluation 创建一条模拟评标记录。
func (q *Queries) CreateBidEvaluation(ctx context.Context, arg CreateBidEvaluationParams) (BidEvaluation, error) {
	status := arg.Status
	if status == "" {
		status = "pending"
	}
	totalWeight := arg.TotalWeight
	if totalWeight <= 0 {
		totalWeight = 100
	}
	row := q.db.QueryRow(ctx, `
INSERT INTO bid_evaluations (project_id, tenant_id, variant_id, status, model_name, total_weight)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, project_id, tenant_id, variant_id, status, model_name,
          total_weight::double precision, total_score::double precision, normalized_score::double precision,
          overall_comment, rationality_check, error_message, created_at, completed_at`,
		arg.ProjectID, arg.TenantID, arg.VariantID, status, arg.ModelName, totalWeight,
	)
	return scanBidEvaluation(row)
}

// UpdateBidEvaluationRunning 标记模拟评标为 running。
func (q *Queries) UpdateBidEvaluationRunning(ctx context.Context, tenantID, evaluationID uuid.UUID, modelName string) error {
	_, err := q.db.Exec(ctx, `
UPDATE bid_evaluations SET status = 'running', model_name = CASE WHEN $3 <> '' THEN $3 ELSE model_name END, error_message = ''
WHERE tenant_id = $1 AND id = $2`, tenantID, evaluationID, modelName)
	return err
}

// CompleteBidEvaluation 保存评标完成结果。
func (q *Queries) CompleteBidEvaluation(ctx context.Context, arg CompleteBidEvaluationParams) error {
	_, err := q.db.Exec(ctx, `
UPDATE bid_evaluations
SET status = 'success',
    model_name = CASE WHEN $3 <> '' THEN $3 ELSE model_name END,
    total_weight = $4,
    total_score = $5,
    normalized_score = $6,
    overall_comment = $7,
    rationality_check = $8::jsonb,
    error_message = '',
    completed_at = now()
WHERE tenant_id = $1 AND id = $2`,
		arg.TenantID, arg.EvaluationID, arg.ModelName, arg.TotalWeight,
		arg.TotalScore, arg.NormalizedScore, arg.OverallComment,
		jsonBytesOrDefault(arg.RationalityCheck, "{}"),
	)
	return err
}

// FailBidEvaluation 标记模拟评标失败。
func (q *Queries) FailBidEvaluation(ctx context.Context, tenantID, evaluationID uuid.UUID, errMsg string) error {
	_, err := q.db.Exec(ctx, `
UPDATE bid_evaluations
SET status = 'error', error_message = $3, completed_at = now()
WHERE tenant_id = $1 AND id = $2`, tenantID, evaluationID, errMsg)
	return err
}

// InterruptStaleBidEvaluations 服务启动时将遗留 running/pending 评标标为 error，防止重启后永久卡在运行中。
func (q *Queries) InterruptStaleBidEvaluations(ctx context.Context) (int64, error) {
	tag, err := q.db.Exec(ctx, `
UPDATE bid_evaluations
SET status = 'error', error_message = '服务重启，模拟评标任务已中断，请重新发起评标', completed_at = now()
WHERE status IN ('pending', 'running')`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// GetBidEvaluation 读取单个模拟评标主记录。
func (q *Queries) GetBidEvaluation(ctx context.Context, tenantID, projectID, evaluationID uuid.UUID) (BidEvaluation, error) {
	row := q.db.QueryRow(ctx, `
SELECT id, project_id, tenant_id, variant_id, status, model_name,
       total_weight::double precision, total_score::double precision, normalized_score::double precision,
       overall_comment, rationality_check, error_message, created_at, completed_at
FROM bid_evaluations
WHERE tenant_id = $1 AND project_id = $2 AND id = $3`, tenantID, projectID, evaluationID)
	return scanBidEvaluation(row)
}

// ListBidEvaluationsByProject 列出项目历史模拟评标记录。
func (q *Queries) ListBidEvaluationsByProject(ctx context.Context, tenantID, projectID uuid.UUID, limit int32) ([]BidEvaluation, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := q.db.Query(ctx, `
SELECT id, project_id, tenant_id, variant_id, status, model_name,
       total_weight::double precision, total_score::double precision, normalized_score::double precision,
       overall_comment, rationality_check, error_message, created_at, completed_at
FROM bid_evaluations
WHERE tenant_id = $1 AND project_id = $2
ORDER BY created_at DESC
LIMIT $3`, tenantID, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BidEvaluation, 0)
	for rows.Next() {
		ev, err := scanBidEvaluation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// ReplaceBidEvaluationItems 写入模拟评标逐条得分明细（先清后插，确保幂等）。
func (q *Queries) ReplaceBidEvaluationItems(ctx context.Context, evaluationID uuid.UUID, items []CreateBidEvaluationItemParams) error {
	if _, err := q.db.Exec(ctx, `DELETE FROM bid_evaluation_items WHERE evaluation_id = $1`, evaluationID); err != nil {
		return err
	}
	for _, it := range items {
		if _, err := q.db.Exec(ctx, `
INSERT INTO bid_evaluation_items (
  evaluation_id, sort_order, criterion_title, criterion_detail,
  max_score, awarded_score, deduction_reasons, improvement_tips, matched_sections
)
VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9::jsonb)`,
			evaluationID, it.SortOrder, it.CriterionTitle, it.CriterionDetail,
			it.MaxScore, it.AwardedScore,
			jsonBytesOrDefault(it.DeductionReasons, "[]"),
			jsonBytesOrDefault(it.ImprovementTips, "[]"),
			jsonBytesOrDefault(it.MatchedSections, "[]"),
		); err != nil {
			return err
		}
	}
	return nil
}

// ListBidEvaluationItems 列出某次评标的全部逐项明细。
func (q *Queries) ListBidEvaluationItems(ctx context.Context, evaluationID uuid.UUID) ([]BidEvaluationItem, error) {
	rows, err := q.db.Query(ctx, `
SELECT id, evaluation_id, sort_order, criterion_title, criterion_detail,
       max_score::double precision, awarded_score::double precision,
       deduction_reasons, improvement_tips, matched_sections
FROM bid_evaluation_items
WHERE evaluation_id = $1
ORDER BY sort_order ASC, id ASC`, evaluationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BidEvaluationItem, 0)
	for rows.Next() {
		var item BidEvaluationItem
		if err := rows.Scan(
			&item.ID, &item.EvaluationID, &item.SortOrder, &item.CriterionTitle, &item.CriterionDetail,
			&item.MaxScore, &item.AwardedScore, &item.DeductionReasons, &item.ImprovementTips, &item.MatchedSections,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// GetBidEvaluationItem 读取单条评标细则。
func (q *Queries) GetBidEvaluationItem(ctx context.Context, evaluationID, itemID uuid.UUID) (BidEvaluationItem, error) {
	var item BidEvaluationItem
	err := q.db.QueryRow(ctx, `
SELECT id, evaluation_id, sort_order, criterion_title, criterion_detail,
       max_score::double precision, awarded_score::double precision,
       deduction_reasons, improvement_tips, matched_sections
FROM bid_evaluation_items
WHERE evaluation_id = $1 AND id = $2`, evaluationID, itemID).Scan(
		&item.ID, &item.EvaluationID, &item.SortOrder, &item.CriterionTitle, &item.CriterionDetail,
		&item.MaxScore, &item.AwardedScore, &item.DeductionReasons, &item.ImprovementTips, &item.MatchedSections,
	)
	return item, err
}
