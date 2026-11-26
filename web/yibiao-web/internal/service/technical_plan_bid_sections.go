package service

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/bidsection"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/store"
)

type BidSectionUpdate struct {
	OriginalHash string
	Mode         string
	Automatic    bool
	ReplaceList  bool
	Sections     []bidsection.Section
	Status       string
	Error        string
	Task         map[string]any
}

// SaveBidSectionUpdate 仅对产生该结果的原始招标文件写入识别状态。
func (s *TechnicalPlanService) SaveBidSectionUpdate(ctx context.Context, tenantID, projectID string, update BidSectionUpdate) error {
	return s.mutateTender(ctx, tenantID, projectID, func(tx pgx.Tx, meta store.TechnicalPlanMetum, _ *artifact.Service, scope storage.Scope) error {
		hash := meta.TenderOriginalMarkdownHash
		if hash == "" {
			hash = meta.TenderMarkdownHash
		}
		if hash != update.OriginalHash || originalTenderAssetName(meta) == "" {
			return ErrTenderSourceChanged
		}
		patch := map[string]any{"bidSectionExtractionTask": update.Task}
		if update.Automatic && update.Mode != "" {
			patch["bidSectionAutoResult"] = map[string]string{"originalHash": hash, "mode": update.Mode}
		}
		if update.Mode != "" {
			if _, err := tx.Exec(ctx, `
UPDATE technical_plan_generation_config SET bid_section_mode = $3, updated_at = now()
WHERE project_id = $1 AND tenant_id = $2
`, scope.ProjectID, scope.TenantID, update.Mode); err != nil {
				return err
			}
		}
		if update.Sections == nil {
			update.Sections = []bidsection.Section{}
		}
		sections, err := json.Marshal(update.Sections)
		if err != nil {
			return err
		}
		extra, err := json.Marshal(patch)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE technical_plan_meta
SET bid_sections = CASE WHEN $3 THEN $4::jsonb ELSE bid_sections END,
    bid_section_extraction_status = $5, bid_section_extraction_error = $6,
    extra = (extra - 'bidSectionMode') || $7::jsonb, updated_at = now()
WHERE project_id = $1 AND tenant_id = $2
`, scope.ProjectID, scope.TenantID, update.ReplaceList, sections, update.Status, update.Error, extra)
		return err
	})
}
