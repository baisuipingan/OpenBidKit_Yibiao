package settings

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	DefaultRenderConcurrency = 5
	MaxRenderConcurrency     = 20
)

// RenderLimits holds the independent limits for a tenant's two local image renderers.
type RenderLimits struct {
	Mermaid int `json:"mermaid_concurrency_limit"`
	HTML    int `json:"html_concurrency_limit"`
}

type RenderLimitsPatch struct {
	Mermaid *int `json:"mermaid_concurrency_limit,omitempty"`
	HTML    *int `json:"html_concurrency_limit,omitempty"`
}

func (limits RenderLimits) withDefaults() RenderLimits {
	if limits.Mermaid < 1 || limits.Mermaid > MaxRenderConcurrency {
		limits.Mermaid = DefaultRenderConcurrency
	}
	if limits.HTML < 1 || limits.HTML > MaxRenderConcurrency {
		limits.HTML = DefaultRenderConcurrency
	}
	return limits
}

func (s *Service) RenderLimits(ctx context.Context, tenantID string) (RenderLimits, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return RenderLimits{}, err
	}
	var raw []byte
	err = s.pool.QueryRow(ctx, `
SELECT jsonb_build_object('mermaid_concurrency_limit', extra->'mermaid_concurrency_limit',
                          'html_concurrency_limit', extra->'html_concurrency_limit')
FROM tenant_settings WHERE tenant_id=$1`, tid).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return (RenderLimits{}).withDefaults(), nil
	}
	if err != nil {
		return RenderLimits{}, err
	}
	var limits RenderLimits
	if err := json.Unmarshal(raw, &limits); err != nil {
		return RenderLimits{}, err
	}
	return limits.withDefaults(), nil
}

func (s *Service) SaveRenderLimits(ctx context.Context, tenantID string, patch RenderLimitsPatch) error {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	if _, err := s.q.EnsureTenantSettings(ctx, tid); err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
UPDATE tenant_settings SET extra=extra || $2::jsonb, updated_at=now() WHERE tenant_id=$1`, tid, data)
	return err
}
