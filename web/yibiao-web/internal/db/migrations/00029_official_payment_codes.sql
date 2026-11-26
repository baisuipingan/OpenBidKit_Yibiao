-- +goose Up
CREATE TABLE official_payment_codes (
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    owner_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    official_origin TEXT NOT NULL,
    official_account_id TEXT NOT NULL,
    order_no TEXT NOT NULL,
    encrypted_code BYTEA NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (tenant_id, owner_id, official_origin, official_account_id, order_no)
);
CREATE INDEX official_payment_codes_expires_at_idx ON official_payment_codes (expires_at);

-- +goose Down
DROP TABLE official_payment_codes;
