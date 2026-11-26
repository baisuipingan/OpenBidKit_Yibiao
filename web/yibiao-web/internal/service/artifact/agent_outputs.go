package artifact

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// AgentOutput describes a registered workflow result without its storage details.
type AgentOutput struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Version   int32     `json:"version"`
	SizeBytes int64     `json:"sizeBytes"`
	CreatedAt time.Time `json:"createdAt"`
}

// ListAgentOutputs returns metadata for this task's published project artifacts.
func (s *Service) ListAgentOutputs(ctx context.Context, tenantID, projectID, ownerID, taskID uuid.UUID) ([]AgentOutput, bool, error) {
	const limit = 200
	kinds := []string{KindBidItems, KindOutline, KindGlobalFacts, KindContent, KindImage, KindKnowledge}
	rows, err := s.pool.Query(ctx, `
SELECT id, name, kind, version, size_bytes, created_at
FROM assets
WHERE task_id = $1 AND tenant_id = $2 AND project_id = $3 AND owner_id = $4
  AND source = 'agent' AND kind = ANY($5) AND deleted_at IS NULL
ORDER BY created_at DESC, id DESC
LIMIT $6
`, taskID, tenantID, projectID, ownerID, kinds, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	items := make([]AgentOutput, 0)
	for rows.Next() {
		var output AgentOutput
		if err := rows.Scan(&output.ID, &output.Name, &output.Kind, &output.Version, &output.SizeBytes, &output.CreatedAt); err != nil {
			return nil, false, err
		}
		items = append(items, output)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(items) > limit {
		return items[:limit], true, nil
	}
	return items, false, nil
}
