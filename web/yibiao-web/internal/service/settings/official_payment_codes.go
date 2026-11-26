package settings

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const officialPaymentCodeLifetime = 24 * time.Hour

func (b *OfficialBilling) updatePaymentCode(ctx context.Context, order *OfficialRechargeOrder) {
	account := b.session.State.AccountID
	if account == nil || *account == "" {
		return
	}
	if err := b.storePaymentCode(ctx, *account, order); err != nil {
		b.service.log.Warn("处理官方充值二维码缓存失败", "error", err)
	}
}

func (b *OfficialBilling) storePaymentCode(ctx context.Context, account string, order *OfficialRechargeOrder) error {
	scope := []any{b.tenantID, b.session.owner, b.session.Origin, account, order.OrderNo}
	if order.Status != "WAITING" {
		_, err := b.service.pool.Exec(ctx, `DELETE FROM official_payment_codes
WHERE tenant_id=$1 AND owner_id=$2 AND official_origin=$3 AND official_account_id=$4 AND order_no=$5`, scope...)
		return err
	}
	if order.QRCode != nil && *order.QRCode != "" {
		encrypted, err := b.service.cipher.Encrypt(*order.QRCode)
		if err != nil {
			return err
		}
		_, err = b.service.pool.Exec(ctx, `INSERT INTO official_payment_codes
(tenant_id, owner_id, official_origin, official_account_id, order_no, encrypted_code, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (tenant_id, owner_id, official_origin, official_account_id, order_no)
DO UPDATE SET encrypted_code=excluded.encrypted_code, expires_at=excluded.expires_at`, append(scope, encrypted, time.Now().Add(officialPaymentCodeLifetime))...)
		return err
	}
	var encrypted []byte
	err := b.service.pool.QueryRow(ctx, `SELECT encrypted_code FROM official_payment_codes
WHERE tenant_id=$1 AND owner_id=$2 AND official_origin=$3 AND official_account_id=$4 AND order_no=$5 AND expires_at > now()`, scope...).Scan(&encrypted)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	code, err := b.service.cipher.Decrypt(encrypted)
	if err == nil && code != "" {
		order.QRCode = &code
	}
	return err
}
