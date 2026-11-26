-- +goose Up
CREATE TABLE word_conversion_batches (
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    state JSONB NOT NULL,
    PRIMARY KEY (tenant_id, user_id, project_id)
);

-- +goose Down
DROP TABLE word_conversion_batches;
