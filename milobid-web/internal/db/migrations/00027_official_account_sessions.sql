-- +goose Up
CREATE TABLE official_account_sessions (
    tenant_id UUID PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    owner_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    revision UUID NOT NULL,
    proxy_key_hash TEXT NOT NULL UNIQUE,
    encrypted_session BYTEA NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE official_account_sessions;
