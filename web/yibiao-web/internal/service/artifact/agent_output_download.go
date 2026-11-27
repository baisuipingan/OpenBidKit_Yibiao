package artifact

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// GetAgentTaskOutput reads a published output only when it belongs to the task
// and the caller's complete tenant, project, and owner scope.
func (s *Service) GetAgentTaskOutput(ctx context.Context, tenantID, projectID, ownerID, taskID, assetID uuid.UUID) (io.ReadCloser, *Asset, error) {
	var asset Asset
	var storedTaskID uuid.UUID
	err := s.pool.QueryRow(ctx, `
SELECT id, name, version, kind, storage_key, mime_type, size_bytes, content_hash,
       source, task_id, created_at
FROM assets
WHERE id = $1 AND tenant_id = $2 AND project_id = $3 AND owner_id = $4
  AND task_id = $5 AND source = 'agent'
  AND kind = ANY($6) AND deleted_at IS NULL
`, assetID, tenantID, projectID, ownerID, taskID,
		[]string{KindBidItems, KindOutline, KindGlobalFacts, KindContent, KindImage, KindKnowledge}).Scan(
		&assetID, &asset.Name, &asset.Version, &asset.Kind, &asset.StorageKey, &asset.MimeType,
		&asset.SizeBytes, &asset.ContentHash, &asset.Source, &storedTaskID, &asset.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrAssetNotFound
		}
		return nil, nil, fmt.Errorf("查询 Agent 任务产物失败: %w", err)
	}

	asset.ID = assetID.String()
	asset.Scope.TenantID = tenantID.String()
	asset.Scope.ProjectID = projectID.String()
	asset.TaskID = storedTaskID.String()
	content, err := s.backend.Get(ctx, asset.StorageKey)
	if err != nil {
		return nil, nil, fmt.Errorf("读取 Agent 任务产物失败: %w", err)
	}
	return content, &asset, nil
}
