package store

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
)

type BlindCustomPreset struct {
	ID          uuid.UUID       `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Builtin     bool            `json:"builtin"`
	Profile     json.RawMessage `json:"profile"`
	Source      json.RawMessage `json:"source,omitempty"`
}

func (q *Queries) ListBlindCustomPresets(ctx context.Context, tenantID uuid.UUID) ([]BlindCustomPreset, error) {
	rows, err := q.db.Query(ctx, `SELECT id, name, profile, source FROM blind_custom_presets WHERE tenant_id=$1 ORDER BY created_at, id`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	presets := []BlindCustomPreset{}
	for rows.Next() {
		var preset BlindCustomPreset
		if err := rows.Scan(&preset.ID, &preset.Name, &preset.Profile, &preset.Source); err != nil {
			return nil, err
		}
		presets = append(presets, preset)
	}
	return presets, rows.Err()
}

func (q *Queries) GetBlindCustomPreset(ctx context.Context, tenantID, presetID uuid.UUID) (BlindCustomPreset, error) {
	var preset BlindCustomPreset
	err := q.db.QueryRow(ctx, `SELECT id,name,profile,source FROM blind_custom_presets WHERE tenant_id=$1 AND id=$2`, tenantID, presetID).
		Scan(&preset.ID, &preset.Name, &preset.Profile, &preset.Source)
	return preset, err
}

func (q *Queries) CreateBlindCustomPreset(ctx context.Context, tenantID uuid.UUID, preset BlindCustomPreset) error {
	_, err := q.db.Exec(ctx, `INSERT INTO blind_custom_presets (tenant_id,id,name,profile) VALUES ($1,$2,$3,$4)`, tenantID, preset.ID, preset.Name, []byte(preset.Profile))
	return err
}

func (q *Queries) UpdateBlindCustomPreset(ctx context.Context, tenantID uuid.UUID, preset BlindCustomPreset) error {
	_, err := q.db.Exec(ctx, `UPDATE blind_custom_presets SET name=$3,profile=$4 WHERE tenant_id=$1 AND id=$2`, tenantID, preset.ID, preset.Name, []byte(preset.Profile))
	return err
}

func (q *Queries) DeleteBlindCustomPreset(ctx context.Context, tenantID, presetID uuid.UUID) error {
	_, err := q.db.Exec(ctx, `WITH removed AS (
  DELETE FROM blind_custom_presets WHERE tenant_id=$1 AND id=$2 RETURNING id
)
UPDATE blind_checks SET preset_id='builtin-general', custom_profile=NULL
WHERE tenant_id=$1 AND preset_id IN (SELECT id::text FROM removed)`, tenantID, presetID)
	return err
}

func (q *Queries) StoreBlindInput(ctx context.Context, tenantID, projectID uuid.UUID, name string, size int64, key string) error {
	_, err := q.db.Exec(ctx, `
INSERT INTO blind_checks(tenant_id,project_id,file_name,file_size,input_file_key,step,preset_tab,result_tab)
VALUES ($1,$2,$3,$4,$5,'preset','page','all')
ON CONFLICT(tenant_id,project_id) DO UPDATE
SET file_name=EXCLUDED.file_name,file_size=EXCLUDED.file_size,input_file_key=EXCLUDED.input_file_key,extraction_task=NULL,
    updated_at=now(),step=CASE WHEN EXCLUDED.file_name='' THEN 'upload' ELSE 'preset' END`, tenantID, projectID, name, size, key)
	return err
}

func (q *Queries) BlindInputFileKey(ctx context.Context, checkID uuid.UUID) (string, error) {
	var key string
	err := q.db.QueryRow(ctx, `SELECT input_file_key FROM blind_checks WHERE id=$1`, checkID).Scan(&key)
	return key, err
}

func (q *Queries) StartBlindFixForInput(ctx context.Context, checkID uuid.UUID, signature string, rules []string) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.db.QueryRow(ctx, `
INSERT INTO blind_fixes(check_id,status,progress,progress_message,fix_rules,input_signature)
VALUES ($1,'running',10,'正在修复',$2,$3) RETURNING id`, checkID, rules, signature).Scan(&id)
	return id, err
}

func (q *Queries) BlindFixInputSignature(ctx context.Context, fixID uuid.UUID) (string, error) {
	var signature string
	err := q.db.QueryRow(ctx, `SELECT input_signature FROM blind_fixes WHERE id=$1`, fixID).Scan(&signature)
	return signature, err
}
