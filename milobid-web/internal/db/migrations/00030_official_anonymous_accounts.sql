-- +goose Up
CREATE TABLE official_anonymous_accounts (
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    owner_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    origin TEXT NOT NULL,
    encrypted_client_id BYTEA NOT NULL,
    PRIMARY KEY (tenant_id, owner_id, origin)
);

-- +goose Down
DROP TABLE official_anonymous_accounts;
