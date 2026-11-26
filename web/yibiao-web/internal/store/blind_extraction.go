package store

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
)

func (q *Queries) BlindExtractionTask(ctx context.Context, checkID uuid.UUID) (json.RawMessage, error) {
	var task []byte
	err := q.db.QueryRow(ctx, "SELECT extraction_task FROM blind_checks WHERE id=$1", checkID).Scan(&task)
	return task, err
}

func (q *Queries) StoreBlindExtractionTask(ctx context.Context, checkID uuid.UUID, task json.RawMessage) error {
	_, err := q.db.Exec(ctx, "UPDATE blind_checks SET extraction_task=$2 WHERE id=$1", checkID, []byte(task))
	return err
}

func (q *Queries) CompleteBlindExtraction(ctx context.Context, checkID, tenantID uuid.UUID, preset BlindCustomPreset, markdown string, task json.RawMessage) error {
	_, err := q.db.Exec(ctx, `
WITH inserted AS (
    INSERT INTO blind_custom_presets (tenant_id,id,name,profile,source,tender_markdown)
    VALUES ($1,$2,$3,$4,$5,$6)
    RETURNING id
)
UPDATE blind_checks SET preset_id=inserted.id::text, custom_profile=NULL,
    preset_tab='source', extraction_task=$7, updated_at=now()
FROM inserted
WHERE blind_checks.id=$8 AND blind_checks.tenant_id=$1`, tenantID, preset.ID, preset.Name, []byte(preset.Profile), []byte(preset.Source), markdown, []byte(task), checkID)
	return err
}
