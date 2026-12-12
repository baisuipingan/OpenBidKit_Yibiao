package settings

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// WebPet is the lifecycle and preferences of the browser's built-in desktop pet.
type WebPet struct {
	Installed bool   `json:"installed"`
	Enabled   bool   `json:"enabled"`
	Placement string `json:"placement"`
}

type WebPetChange struct {
	Action    string `json:"action"`
	Placement string `json:"placement"`
}

var (
	ErrWebPetChange       = errors.New("桌宠设置无效")
	ErrWebPetNotInstalled = errors.New("请先安装桌宠")
)

func readWebPet(extra []byte) (WebPet, error) {
	var values struct {
		Pet WebPet `json:"web_pet"`
	}
	if len(extra) != 0 {
		if err := json.Unmarshal(extra, &values); err != nil {
			return WebPet{}, err
		}
	}
	pet := values.Pet
	if !pet.Installed {
		return WebPet{Placement: "right"}, nil
	}
	if pet.Placement != "left" {
		pet.Placement = "right"
	}
	return pet, nil
}

func (s *Service) GetWebPet(ctx context.Context, tenantID string) (WebPet, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return WebPet{}, err
	}
	row, err := s.q.GetTenantSettings(ctx, tid)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return WebPet{}, err
	}
	return readWebPet(row.Extra)
}

func (s *Service) UpdateWebPet(ctx context.Context, tenantID string, change WebPetChange) (WebPet, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return WebPet{}, err
	}
	var updated WebPet
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The upsert holds the row lock through the read, change and write.
		row, err := s.q.WithTx(tx).EnsureTenantSettings(ctx, tid)
		if err != nil {
			return err
		}
		current, err := readWebPet(row.Extra)
		if err != nil {
			return err
		}
		updated, err = applyWebPetChange(current, change)
		if err != nil || updated == current {
			return err
		}
		if !updated.Installed {
			_, err = tx.Exec(ctx, `
UPDATE tenant_settings SET extra = extra - 'web_pet', updated_at = now() WHERE tenant_id = $1`, tid)
			return err
		}
		data, err := json.Marshal(updated)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE tenant_settings
SET extra = jsonb_set(extra, '{web_pet}', $2::jsonb, true), updated_at = now()
WHERE tenant_id = $1`, tid, data)
		return err
	})
	return updated, err
}

func applyWebPetChange(pet WebPet, change WebPetChange) (WebPet, error) {
	switch change.Action {
	case "install":
		pet.Installed = true
	case "uninstall":
		pet = WebPet{Placement: "right"}
	case "enable", "disable":
		if !pet.Installed {
			return pet, ErrWebPetNotInstalled
		}
		pet.Enabled = change.Action == "enable"
	case "configure":
		if !pet.Installed {
			return pet, ErrWebPetNotInstalled
		}
		if change.Placement != "left" && change.Placement != "right" {
			return pet, ErrWebPetChange
		}
		pet.Placement = change.Placement
	default:
		return pet, ErrWebPetChange
	}
	return pet, nil
}
