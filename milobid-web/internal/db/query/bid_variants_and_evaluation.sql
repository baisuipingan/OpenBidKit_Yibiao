-- 多方案版本与 AI 模拟评标查询（milobid v2 Phase 2B）

-- name: ListBidPlanVariants :many
SELECT id, project_id, tenant_id, name, strategy_note, service_tier, bid_format_mode,
       is_active, total_words, estimated_pages, outline_snapshot, global_facts,
       consistency_summary, docx_asset_id, latest_score::double precision,
       created_at, updated_at
FROM bid_plan_variants
WHERE tenant_id = $1 AND project_id = $2
ORDER BY is_active DESC, created_at DESC;

-- name: GetBidPlanVariant :one
SELECT id, project_id, tenant_id, name, strategy_note, service_tier, bid_format_mode,
       is_active, total_words, estimated_pages, outline_snapshot, global_facts,
       consistency_summary, docx_asset_id, latest_score::double precision,
       created_at, updated_at
FROM bid_plan_variants
WHERE tenant_id = $1 AND project_id = $2 AND id = $3;

-- name: CreateBidPlanVariant :one
INSERT INTO bid_plan_variants (
  project_id, tenant_id, name, strategy_note, service_tier, bid_format_mode,
  is_active, total_words, estimated_pages, outline_snapshot, global_facts,
  consistency_summary, docx_asset_id, latest_score
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
RETURNING id, project_id, tenant_id, name, strategy_note, service_tier, bid_format_mode,
          is_active, total_words, estimated_pages, outline_snapshot, global_facts,
          consistency_summary, docx_asset_id, latest_score::double precision,
          created_at, updated_at;

-- name: DeleteBidPlanVariant :exec
DELETE FROM bid_plan_variants
WHERE tenant_id = $1 AND project_id = $2 AND id = $3;

-- name: ListBidEvaluationsByProject :many
SELECT id, project_id, tenant_id, variant_id, status, model_name,
       total_weight::double precision, total_score::double precision, normalized_score::double precision,
       overall_comment, rationality_check, error_message, created_at, completed_at
FROM bid_evaluations
WHERE tenant_id = $1 AND project_id = $2
ORDER BY created_at DESC
LIMIT $3;

-- name: GetBidEvaluation :one
SELECT id, project_id, tenant_id, variant_id, status, model_name,
       total_weight::double precision, total_score::double precision, normalized_score::double precision,
       overall_comment, rationality_check, error_message, created_at, completed_at
FROM bid_evaluations
WHERE tenant_id = $1 AND project_id = $2 AND id = $3;

-- name: ListBidEvaluationItems :many
SELECT id, evaluation_id, sort_order, criterion_title, criterion_detail,
       max_score::double precision, awarded_score::double precision,
       deduction_reasons, improvement_tips, matched_sections
FROM bid_evaluation_items
WHERE evaluation_id = $1
ORDER BY sort_order ASC, id ASC;
