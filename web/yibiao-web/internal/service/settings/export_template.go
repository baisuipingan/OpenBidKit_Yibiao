package settings

import (
	"context"

	"github.com/google/uuid"
)

func (s *Service) SetDefaultExportTemplate(ctx context.Context, tenantID string, templateID uuid.UUID) error {
	id, err := uuid.Parse(tenantID)
	if err != nil {
		return err
	}
	return s.q.SetDefaultExportTemplateID(ctx, id, templateID)
}
