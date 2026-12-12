package store

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (q *Queries) GetDefaultExportTemplateID(ctx context.Context, tenantID uuid.UUID) (string, error) {
	var id string
	err := q.db.QueryRow(ctx, `
SELECT template_id::text FROM technical_plan_default_templates WHERE tenant_id = $1
`, tenantID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (q *Queries) SetDefaultExportTemplateID(ctx context.Context, tenantID, templateID uuid.UUID) error {
	tag, err := q.db.Exec(ctx, `
INSERT INTO technical_plan_default_templates (tenant_id, template_id)
SELECT tenant_id, id FROM export_templates WHERE tenant_id = $1 AND id = $2
ON CONFLICT (tenant_id) DO UPDATE SET template_id = EXCLUDED.template_id
`, tenantID, templateID)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}
