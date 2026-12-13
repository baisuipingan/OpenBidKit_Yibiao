package bootstrap

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed system_export_templates.json
var presetData []byte

func ensureExportTemplates(ctx context.Context, pool *pgxpool.Pool, tenantID uuid.UUID) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return InstallExportTemplates(ctx, tx, tenantID)
	})
}

// InstallExportTemplates installs only the built-in templates, never another account's settings.
func InstallExportTemplates(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) error {
	var presets []struct {
		Slug   string          `json:"template_id"`
		Config json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(presetData, &presets); err != nil {
		return err
	}
	for _, preset := range presets {
		id := uuid.NewSHA1(tenantID, []byte(preset.Slug))
		var actualID uuid.UUID
		err := tx.QueryRow(ctx, `
INSERT INTO export_templates (id, tenant_id, name, config, is_system)
SELECT $1::uuid, $2::uuid,
  CASE WHEN EXISTS (
    SELECT 1 FROM export_templates WHERE tenant_id = $2 AND id <> $1 AND name = $3::jsonb->>'template_name'
  ) THEN ($3::jsonb->>'template_name') || '（系统预设 ' || left($1::uuid::text, 8) || '）'
  ELSE $3::jsonb->>'template_name' END,
  $3::jsonb, true
ON CONFLICT (id) DO UPDATE SET
  config = EXCLUDED.config, updated_at = CASE WHEN export_templates.config IS DISTINCT FROM EXCLUDED.config THEN now() ELSE export_templates.updated_at END
RETURNING id
`, id, tenantID, preset.Config).Scan(&actualID)
		if err != nil {
			return fmt.Errorf("安装系统模板 %s: %w", preset.Slug, err)
		}
		if preset.Slug == "tpl-system-standard-bid" {
			_, err = tx.Exec(ctx, `
INSERT INTO technical_plan_default_templates (tenant_id, template_id)
VALUES ($1, $2) ON CONFLICT (tenant_id) DO NOTHING
`, tenantID, actualID)
			if err != nil {
				return err
			}
		}
	}
	return nil
}
