-- +goose Up
CREATE TABLE rejection_tender_manifests (
    check_id UUID PRIMARY KEY REFERENCES rejection_checks(id) ON DELETE CASCADE,
    sources JSONB NOT NULL,
    scoped_markdown_key UUID
);

-- +goose Down
DROP TABLE rejection_tender_manifests;
