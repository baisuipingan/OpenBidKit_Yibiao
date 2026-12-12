package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type TenantCommercialConfig struct {
	TenantID         uuid.UUID `json:"tenant_id"`
	PlanTier         string    `json:"plan_tier"`
	CreditsBalance   int32     `json:"credits_balance"`
	RequireUnlockPay bool      `json:"require_unlock_pay"`
	TierModelRouting []byte    `json:"tier_model_routing"`
	SmtpConfigEnc    []byte    `json:"-"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type EngineerAssistOrder struct {
	ID               uuid.UUID  `json:"id"`
	TenantID         uuid.UUID  `json:"tenant_id"`
	ProjectID        *uuid.UUID `json:"project_id,omitempty"`
	UserID           *uuid.UUID `json:"user_id,omitempty"`
	ServiceType      string     `json:"service_type"`
	ContactInfo      string     `json:"contact_info"`
	RequirementNote  string     `json:"requirement_note"`
	Status           string     `json:"status"`
	AssignedEngineer string     `json:"assigned_engineer"`
	DeliveryEmail    string     `json:"delivery_email"`
	ProjectName      string     `json:"project_name,omitempty"`
	RequesterName    string     `json:"requester_name,omitempty"`
	RequesterEmail   string     `json:"requester_email,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

type EmailDeliveryLog struct {
	ID             uuid.UUID  `json:"id"`
	TenantID       uuid.UUID  `json:"tenant_id"`
	ProjectID      uuid.UUID  `json:"project_id"`
	AssetID        *uuid.UUID `json:"asset_id,omitempty"`
	RecipientEmail string     `json:"recipient_email"`
	Status         string     `json:"status"`
	ErrorMessage   string     `json:"error_message"`
	CreatedAt      time.Time  `json:"created_at"`
	SentAt         *time.Time `json:"sent_at,omitempty"`
}

type CreditTransaction struct {
	ID           uuid.UUID  `json:"id"`
	TenantID     uuid.UUID  `json:"tenant_id"`
	UserID       *uuid.UUID `json:"user_id,omitempty"`
	ProjectID    *uuid.UUID `json:"project_id,omitempty"`
	Delta        int32      `json:"delta"`
	Reason       string     `json:"reason"`
	BalanceAfter int32      `json:"balance_after"`
	CreatedAt    time.Time  `json:"created_at"`
}

type CreateEngineerAssistOrderParams struct {
	TenantID        uuid.UUID
	ProjectID       *uuid.UUID
	UserID          *uuid.UUID
	ServiceType     string
	ContactInfo     string
	RequirementNote string
	DeliveryEmail   string
}

type UpdateEngineerAssistOrderParams struct {
	TenantID         uuid.UUID
	OrderID          uuid.UUID
	Status           *string
	AssignedEngineer *string
	DeliveryEmail    *string
}

func (q *Queries) EnsureTenantCommercialConfig(ctx context.Context, tenantID uuid.UUID) (TenantCommercialConfig, error) {
	if _, err := q.db.Exec(ctx, `
		INSERT INTO tenant_commercial_config (tenant_id)
		VALUES ($1)
		ON CONFLICT (tenant_id) DO NOTHING
	`, tenantID); err != nil {
		return TenantCommercialConfig{}, err
	}
	return q.GetTenantCommercialConfig(ctx, tenantID)
}

func (q *Queries) GetTenantCommercialConfig(ctx context.Context, tenantID uuid.UUID) (TenantCommercialConfig, error) {
	var row TenantCommercialConfig
	err := q.db.QueryRow(ctx, `
		SELECT tenant_id, plan_tier, credits_balance, require_unlock_pay, tier_model_routing, smtp_config_enc, updated_at
		FROM tenant_commercial_config
		WHERE tenant_id = $1
	`, tenantID).Scan(
		&row.TenantID,
		&row.PlanTier,
		&row.CreditsBalance,
		&row.RequireUnlockPay,
		&row.TierModelRouting,
		&row.SmtpConfigEnc,
		&row.UpdatedAt,
	)
	return row, err
}

func (q *Queries) GetTenantCommercialConfigForUpdate(ctx context.Context, tenantID uuid.UUID) (TenantCommercialConfig, error) {
	if _, err := q.db.Exec(ctx, `
		INSERT INTO tenant_commercial_config (tenant_id)
		VALUES ($1)
		ON CONFLICT (tenant_id) DO NOTHING
	`, tenantID); err != nil {
		return TenantCommercialConfig{}, err
	}
	var row TenantCommercialConfig
	err := q.db.QueryRow(ctx, `
		SELECT tenant_id, plan_tier, credits_balance, require_unlock_pay, tier_model_routing, smtp_config_enc, updated_at
		FROM tenant_commercial_config
		WHERE tenant_id = $1
		FOR UPDATE
	`, tenantID).Scan(
		&row.TenantID,
		&row.PlanTier,
		&row.CreditsBalance,
		&row.RequireUnlockPay,
		&row.TierModelRouting,
		&row.SmtpConfigEnc,
		&row.UpdatedAt,
	)
	return row, err
}

func (q *Queries) UpsertTenantTierModelRouting(ctx context.Context, tenantID uuid.UUID, routingJSON []byte) (TenantCommercialConfig, error) {
	if _, err := q.db.Exec(ctx, `
		INSERT INTO tenant_commercial_config (tenant_id, tier_model_routing, updated_at)
		VALUES ($1, $2::jsonb, now())
		ON CONFLICT (tenant_id) DO UPDATE SET
			tier_model_routing = EXCLUDED.tier_model_routing,
			updated_at = now()
	`, tenantID, jsonBytesOrDefault(routingJSON, "{}")); err != nil {
		return TenantCommercialConfig{}, err
	}
	return q.GetTenantCommercialConfig(ctx, tenantID)
}

func (q *Queries) UpsertTenantCommercialSettings(ctx context.Context, tenantID uuid.UUID, planTier string, requireUnlockPay bool, routingJSON []byte) (TenantCommercialConfig, error) {
	if _, err := q.db.Exec(ctx, `
		INSERT INTO tenant_commercial_config (tenant_id, plan_tier, require_unlock_pay, tier_model_routing, updated_at)
		VALUES ($1, $2, $3, $4::jsonb, now())
		ON CONFLICT (tenant_id) DO UPDATE SET
			plan_tier = EXCLUDED.plan_tier,
			require_unlock_pay = EXCLUDED.require_unlock_pay,
			tier_model_routing = CASE
				WHEN EXCLUDED.tier_model_routing IS NOT NULL THEN EXCLUDED.tier_model_routing
				ELSE tenant_commercial_config.tier_model_routing
			END,
			updated_at = now()
	`, tenantID, planTier, requireUnlockPay, jsonBytesOrDefault(routingJSON, "{}")); err != nil {
		return TenantCommercialConfig{}, err
	}
	return q.GetTenantCommercialConfig(ctx, tenantID)
}

func (q *Queries) UpsertTenantSMTPConfigEnc(ctx context.Context, tenantID uuid.UUID, smtpEnc []byte) (TenantCommercialConfig, error) {
	if _, err := q.db.Exec(ctx, `
		INSERT INTO tenant_commercial_config (tenant_id, smtp_config_enc, updated_at)
		VALUES ($1, $2, now())
		ON CONFLICT (tenant_id) DO UPDATE SET
			smtp_config_enc = EXCLUDED.smtp_config_enc,
			updated_at = now()
	`, tenantID, smtpEnc); err != nil {
		return TenantCommercialConfig{}, err
	}
	return q.GetTenantCommercialConfig(ctx, tenantID)
}

func (q *Queries) UpdateTenantCreditsBalance(ctx context.Context, tenantID uuid.UUID, balance int32) error {
	_, err := q.db.Exec(ctx, `
		UPDATE tenant_commercial_config
		SET credits_balance = $2, updated_at = now()
		WHERE tenant_id = $1
	`, tenantID, balance)
	return err
}

func (q *Queries) GetProjectServiceTier(ctx context.Context, tenantID, projectID uuid.UUID) (string, error) {
	var presetID string
	err := q.db.QueryRow(ctx, `
		SELECT COALESCE(BTRIM(service_tier), '')
		FROM technical_plan_generation_config
		WHERE tenant_id = $1 AND project_id = $2
	`, tenantID, projectID).Scan(&presetID)
	if err == pgx.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return presetID, nil
}

func (q *Queries) CreateEngineerAssistOrder(ctx context.Context, params CreateEngineerAssistOrderParams) (EngineerAssistOrder, error) {
	var id uuid.UUID
	err := q.db.QueryRow(ctx, `
		INSERT INTO engineer_assist_orders (
			tenant_id, project_id, user_id, service_type, contact_info, requirement_note, delivery_email
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id
	`, params.TenantID, params.ProjectID, params.UserID, params.ServiceType, params.ContactInfo, params.RequirementNote, params.DeliveryEmail).Scan(&id)
	if err != nil {
		return EngineerAssistOrder{}, err
	}
	return q.GetEngineerAssistOrder(ctx, params.TenantID, id)
}

func (q *Queries) GetEngineerAssistOrder(ctx context.Context, tenantID, orderID uuid.UUID) (EngineerAssistOrder, error) {
	var item EngineerAssistOrder
	err := q.db.QueryRow(ctx, `
		SELECT
			o.id,
			o.tenant_id,
			o.project_id,
			o.user_id,
			o.service_type,
			o.contact_info,
			o.requirement_note,
			o.status,
			o.assigned_engineer,
			o.delivery_email,
			COALESCE(p.name, ''),
			COALESCE(u.display_name, ''),
			COALESCE(u.email, ''),
			o.created_at,
			o.updated_at
		FROM engineer_assist_orders o
		LEFT JOIN projects p ON p.id = o.project_id
		LEFT JOIN users u ON u.id = o.user_id
		WHERE o.tenant_id = $1 AND o.id = $2
	`, tenantID, orderID).Scan(
		&item.ID,
		&item.TenantID,
		&item.ProjectID,
		&item.UserID,
		&item.ServiceType,
		&item.ContactInfo,
		&item.RequirementNote,
		&item.Status,
		&item.AssignedEngineer,
		&item.DeliveryEmail,
		&item.ProjectName,
		&item.RequesterName,
		&item.RequesterEmail,
		&item.CreatedAt,
		&item.UpdatedAt,
	)
	return item, err
}

func (q *Queries) ListEngineerAssistOrders(ctx context.Context, tenantID uuid.UUID, userID *uuid.UUID, status string, limit, offset int32) ([]EngineerAssistOrder, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	var conditions []string
	args := []interface{}{tenantID}
	conditions = append(conditions, "o.tenant_id = $1")

	if userID != nil {
		args = append(args, *userID)
		conditions = append(conditions, fmt.Sprintf("o.user_id = $%d", len(args)))
	}
	if strings.TrimSpace(status) != "" {
		args = append(args, strings.TrimSpace(status))
		conditions = append(conditions, fmt.Sprintf("o.status = $%d", len(args)))
	}
	args = append(args, limit, offset)
	limitPos := len(args) - 1
	offsetPos := len(args)

	query := fmt.Sprintf(`
		SELECT
			o.id,
			o.tenant_id,
			o.project_id,
			o.user_id,
			o.service_type,
			o.contact_info,
			o.requirement_note,
			o.status,
			o.assigned_engineer,
			o.delivery_email,
			COALESCE(p.name, ''),
			COALESCE(u.display_name, ''),
			COALESCE(u.email, ''),
			o.created_at,
			o.updated_at
		FROM engineer_assist_orders o
		LEFT JOIN projects p ON p.id = o.project_id
		LEFT JOIN users u ON u.id = o.user_id
		WHERE %s
		ORDER BY o.created_at DESC
		LIMIT $%d OFFSET $%d
	`, strings.Join(conditions, " AND "), limitPos, offsetPos)

	rows, err := q.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []EngineerAssistOrder
	for rows.Next() {
		var item EngineerAssistOrder
		if err := rows.Scan(
			&item.ID,
			&item.TenantID,
			&item.ProjectID,
			&item.UserID,
			&item.ServiceType,
			&item.ContactInfo,
			&item.RequirementNote,
			&item.Status,
			&item.AssignedEngineer,
			&item.DeliveryEmail,
			&item.ProjectName,
			&item.RequesterName,
			&item.RequesterEmail,
			&item.CreatedAt,
			&item.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

func (q *Queries) UpdateEngineerAssistOrder(ctx context.Context, params UpdateEngineerAssistOrderParams) (EngineerAssistOrder, error) {
	tag, err := q.db.Exec(ctx, `
		UPDATE engineer_assist_orders
		SET
			status = COALESCE($3, status),
			assigned_engineer = COALESCE($4, assigned_engineer),
			delivery_email = COALESCE($5, delivery_email),
			updated_at = now()
		WHERE tenant_id = $1 AND id = $2
	`, params.TenantID, params.OrderID, params.Status, params.AssignedEngineer, params.DeliveryEmail)
	if err != nil {
		return EngineerAssistOrder{}, err
	}
	if tag.RowsAffected() == 0 {
		return EngineerAssistOrder{}, pgx.ErrNoRows
	}
	return q.GetEngineerAssistOrder(ctx, params.TenantID, params.OrderID)
}

func (q *Queries) CreateEmailDeliveryLog(ctx context.Context, tenantID, projectID uuid.UUID, assetID *uuid.UUID, recipientEmail, status, errorMessage string) (EmailDeliveryLog, error) {
	var item EmailDeliveryLog
	err := q.db.QueryRow(ctx, `
		INSERT INTO email_delivery_logs (
			tenant_id, project_id, asset_id, recipient_email, status, error_message
		)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, tenant_id, project_id, asset_id, recipient_email, status, error_message, created_at, sent_at
	`, tenantID, projectID, assetID, recipientEmail, status, errorMessage).Scan(
		&item.ID,
		&item.TenantID,
		&item.ProjectID,
		&item.AssetID,
		&item.RecipientEmail,
		&item.Status,
		&item.ErrorMessage,
		&item.CreatedAt,
		&item.SentAt,
	)
	return item, err
}

func (q *Queries) UpdateEmailDeliveryLogStatus(ctx context.Context, tenantID, logID uuid.UUID, status, errorMessage string, sentAt *time.Time) (EmailDeliveryLog, error) {
	var item EmailDeliveryLog
	err := q.db.QueryRow(ctx, `
		UPDATE email_delivery_logs
		SET status = $3, error_message = $4, sent_at = $5
		WHERE tenant_id = $1 AND id = $2
		RETURNING id, tenant_id, project_id, asset_id, recipient_email, status, error_message, created_at, sent_at
	`, tenantID, logID, status, errorMessage, sentAt).Scan(
		&item.ID,
		&item.TenantID,
		&item.ProjectID,
		&item.AssetID,
		&item.RecipientEmail,
		&item.Status,
		&item.ErrorMessage,
		&item.CreatedAt,
		&item.SentAt,
	)
	return item, err
}

func (q *Queries) ListEmailDeliveryLogs(ctx context.Context, tenantID uuid.UUID, projectID *uuid.UUID, limit int32) ([]EmailDeliveryLog, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var (
		rows pgx.Rows
		err  error
	)
	if projectID != nil {
		rows, err = q.db.Query(ctx, `
			SELECT id, tenant_id, project_id, asset_id, recipient_email, status, error_message, created_at, sent_at
			FROM email_delivery_logs
			WHERE tenant_id = $1 AND project_id = $2
			ORDER BY created_at DESC
			LIMIT $3
		`, tenantID, *projectID, limit)
	} else {
		rows, err = q.db.Query(ctx, `
			SELECT id, tenant_id, project_id, asset_id, recipient_email, status, error_message, created_at, sent_at
			FROM email_delivery_logs
			WHERE tenant_id = $1
			ORDER BY created_at DESC
			LIMIT $2
		`, tenantID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []EmailDeliveryLog
	for rows.Next() {
		var item EmailDeliveryLog
		if err := rows.Scan(
			&item.ID,
			&item.TenantID,
			&item.ProjectID,
			&item.AssetID,
			&item.RecipientEmail,
			&item.Status,
			&item.ErrorMessage,
			&item.CreatedAt,
			&item.SentAt,
		); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

func (q *Queries) HasProjectExportUnlock(ctx context.Context, tenantID, projectID uuid.UUID) (bool, error) {
	var unlocked bool
	err := q.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM credit_transactions
			WHERE tenant_id = $1 AND project_id = $2 AND reason = 'unlock_export'
		)
	`, tenantID, projectID).Scan(&unlocked)
	return unlocked, err
}

func (q *Queries) CreateCreditTransaction(ctx context.Context, tenantID uuid.UUID, userID, projectID *uuid.UUID, delta int32, reason string, balanceAfter int32) (CreditTransaction, error) {
	var item CreditTransaction
	err := q.db.QueryRow(ctx, `
		INSERT INTO credit_transactions (
			tenant_id, user_id, project_id, delta, reason, balance_after
		)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, tenant_id, user_id, project_id, delta, reason, balance_after, created_at
	`, tenantID, userID, projectID, delta, reason, balanceAfter).Scan(
		&item.ID,
		&item.TenantID,
		&item.UserID,
		&item.ProjectID,
		&item.Delta,
		&item.Reason,
		&item.BalanceAfter,
		&item.CreatedAt,
	)
	return item, err
}

func (q *Queries) ListCreditTransactions(ctx context.Context, tenantID uuid.UUID, limit int32) ([]CreditTransaction, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := q.db.Query(ctx, `
		SELECT id, tenant_id, user_id, project_id, delta, reason, balance_after, created_at
		FROM credit_transactions
		WHERE tenant_id = $1
		ORDER BY created_at DESC
		LIMIT $2
	`, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []CreditTransaction
	for rows.Next() {
		var item CreditTransaction
		if err := rows.Scan(
			&item.ID,
			&item.TenantID,
			&item.UserID,
			&item.ProjectID,
			&item.Delta,
			&item.Reason,
			&item.BalanceAfter,
			&item.CreatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}
