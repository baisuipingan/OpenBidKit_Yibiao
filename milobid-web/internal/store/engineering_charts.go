package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// EngineeringChart 表示绑定到项目的施工图件（施工进度计划甘特图/网络图或现场总平面布置图）。
type EngineeringChart struct {
	ID            uuid.UUID       `json:"id"`
	ProjectID     uuid.UUID       `json:"project_id"`
	TenantID      uuid.UUID       `json:"tenant_id"`
	ChartType     string          `json:"chart_type"`
	Title         string          `json:"title"`
	SectionID     string          `json:"section_id"`
	Grayscale     bool            `json:"grayscale"`
	SpecJSON      json.RawMessage `json:"spec_json"`
	RenderedAsset *uuid.UUID      `json:"rendered_asset,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// CreateEngineeringChartParams 创建施工图件参数。
type CreateEngineeringChartParams struct {
	ProjectID     uuid.UUID
	TenantID      uuid.UUID
	ChartType     string
	Title         string
	SectionID     string
	Grayscale     bool
	SpecJSON      json.RawMessage
	RenderedAsset *uuid.UUID
}

// UpdateEngineeringChartParams 更新施工图件参数。
type UpdateEngineeringChartParams struct {
	ID        uuid.UUID
	ProjectID uuid.UUID
	TenantID  uuid.UUID
	ChartType string
	Title     string
	SectionID string
	Grayscale bool
	SpecJSON  json.RawMessage
}

func scanEngineeringChart(row pgx.Row) (EngineeringChart, error) {
	var c EngineeringChart
	err := row.Scan(
		&c.ID, &c.ProjectID, &c.TenantID, &c.ChartType, &c.Title,
		&c.SectionID, &c.Grayscale, &c.SpecJSON, &c.RenderedAsset,
		&c.CreatedAt, &c.UpdatedAt,
	)
	return c, err
}

// ListEngineeringCharts 列出项目下全部施工图件（按创建时间升序保证同章节插图顺序稳定）。
func (q *Queries) ListEngineeringCharts(ctx context.Context, tenantID, projectID uuid.UUID) ([]EngineeringChart, error) {
	rows, err := q.db.Query(ctx, `
SELECT id, project_id, tenant_id, chart_type, title, section_id, grayscale,
       spec_json, rendered_asset, created_at, updated_at
FROM project_engineering_charts
WHERE tenant_id = $1 AND project_id = $2
AND (document_id IS NULL OR document_id=(SELECT active_document_id FROM technical_plan_meta WHERE tenant_id=$1 AND project_id=$2))
ORDER BY created_at ASC, id ASC`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]EngineeringChart, 0)
	for rows.Next() {
		item, err := scanEngineeringChart(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// GetEngineeringChart 读取单个施工图件。
func (q *Queries) GetEngineeringChart(ctx context.Context, tenantID, projectID, chartID uuid.UUID) (EngineeringChart, error) {
	row := q.db.QueryRow(ctx, `
SELECT id, project_id, tenant_id, chart_type, title, section_id, grayscale,
       spec_json, rendered_asset, created_at, updated_at
FROM project_engineering_charts
WHERE tenant_id = $1 AND project_id = $2
AND (document_id IS NULL OR document_id=(SELECT active_document_id FROM technical_plan_meta WHERE tenant_id=$1 AND project_id=$2)) AND id = $3`, tenantID, projectID, chartID)
	return scanEngineeringChart(row)
}

// CreateEngineeringChart 新增施工图件记录。
func (q *Queries) CreateEngineeringChart(ctx context.Context, arg CreateEngineeringChartParams) (EngineeringChart, error) {
	row := q.db.QueryRow(ctx, `
INSERT INTO project_engineering_charts (
  project_id, tenant_id, chart_type, title, section_id, grayscale, spec_json, rendered_asset,document_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8,(SELECT active_document_id FROM technical_plan_meta WHERE tenant_id=$2 AND project_id=$1))
RETURNING id, project_id, tenant_id, chart_type, title, section_id, grayscale,
          spec_json, rendered_asset, created_at, updated_at`,
		arg.ProjectID, arg.TenantID, arg.ChartType, arg.Title, arg.SectionID,
		arg.Grayscale, jsonBytesOrDefault(arg.SpecJSON, "{}"), arg.RenderedAsset,
	)
	return scanEngineeringChart(row)
}

// UpdateEngineeringChart 更新图件标题、类型、绑定章节、黑白开关及结构化规范。
func (q *Queries) UpdateEngineeringChart(ctx context.Context, arg UpdateEngineeringChartParams) (EngineeringChart, error) {
	row := q.db.QueryRow(ctx, `
UPDATE project_engineering_charts
SET chart_type = $4,
    title = $5,
    section_id = $6,
    grayscale = $7,
    rendered_asset=CASE WHEN spec_json=$8::jsonb AND grayscale=$7 THEN rendered_asset ELSE NULL END,
 spec_json = $8::jsonb,
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
AND (document_id IS NULL OR document_id=(SELECT active_document_id FROM technical_plan_meta WHERE tenant_id=$1 AND project_id=$2)) AND id = $3
RETURNING id, project_id, tenant_id, chart_type, title, section_id, grayscale,
          spec_json, rendered_asset, created_at, updated_at`,
		arg.TenantID, arg.ProjectID, arg.ID, arg.ChartType, arg.Title,
		arg.SectionID, arg.Grayscale, jsonBytesOrDefault(arg.SpecJSON, "{}"),
	)
	return scanEngineeringChart(row)
}

// UpdateEngineeringChartRenderedAsset 更新图件已渲染的高清 PNG 资产指针（及可选的黑白状态）。
func (q *Queries) UpdateEngineeringChartRenderedAsset(
	ctx context.Context,
	tenantID, projectID, chartID uuid.UUID,
	assetID uuid.UUID,
	grayscale *bool,
) (EngineeringChart, error) {
	row := q.db.QueryRow(ctx, `
UPDATE project_engineering_charts
SET rendered_asset = $4,
    grayscale = COALESCE($5, grayscale),
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
AND (document_id IS NULL OR document_id=(SELECT active_document_id FROM technical_plan_meta WHERE tenant_id=$1 AND project_id=$2)) AND id = $3
RETURNING id, project_id, tenant_id, chart_type, title, section_id, grayscale,
          spec_json, rendered_asset, created_at, updated_at`,
		tenantID, projectID, chartID, assetID, grayscale,
	)
	return scanEngineeringChart(row)
}

// DeleteEngineeringChart 删除指定施工图件。
func (q *Queries) DeleteEngineeringChart(ctx context.Context, tenantID, projectID, chartID uuid.UUID) (bool, error) {
	tag, err := q.db.Exec(ctx, `
DELETE FROM project_engineering_charts
WHERE tenant_id = $1 AND project_id = $2
AND (document_id IS NULL OR document_id=(SELECT active_document_id FROM technical_plan_meta WHERE tenant_id=$1 AND project_id=$2)) AND id = $3`, tenantID, projectID, chartID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}
