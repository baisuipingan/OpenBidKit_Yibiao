package store

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
)

func (q *Queries) BlindReview(ctx context.Context, resultID uuid.UUID) (json.RawMessage, error) {
	var data []byte
	err := q.db.QueryRow(ctx, "SELECT review FROM blind_check_results WHERE id=$1", resultID).Scan(&data)
	return data, err
}

func (q *Queries) StoreBlindReview(ctx context.Context, resultID uuid.UUID, review json.RawMessage) error {
	_, err := q.db.Exec(ctx, "UPDATE blind_check_results SET review=$2 WHERE id=$1", resultID, []byte(review))
	return err
}

func (q *Queries) BlindPresetTender(ctx context.Context, tenantID, presetID uuid.UUID) (string, error) {
	var markdown string
	err := q.db.QueryRow(ctx, "SELECT tender_markdown FROM blind_custom_presets WHERE tenant_id=$1 AND id=$2", tenantID, presetID).Scan(&markdown)
	return markdown, err
}
