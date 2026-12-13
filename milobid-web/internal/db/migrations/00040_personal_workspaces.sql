-- +goose Up
-- +goose StatementBegin
-- Preserve the original workspace and its history for its owner. Never copy data or secrets.
LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE;
CREATE UNIQUE INDEX users_login_unique ON users (lower(btrim(email)));
WITH ranked AS (
    SELECT u.id, u.display_name, t.status,
           row_number() OVER (PARTITION BY u.tenant_id ORDER BY
               (t.slug = 'default' AND lower(u.email) = 'admin@local') DESC,
               (u.role = 'owner') DESC, (u.role = 'admin') DESC, u.created_at, u.id) AS position
    FROM users u JOIN tenants t ON t.id = u.tenant_id
), personal AS (
    INSERT INTO tenants (slug, name, status)
    SELECT 'personal-' || id, coalesce(nullif(display_name, ''), '个人') || '工作区', status
    FROM ranked WHERE position > 1
    RETURNING id, slug
), moved AS (
    UPDATE users u SET tenant_id = p.id, updated_at = now()
    FROM personal p WHERE p.slug = 'personal-' || u.id RETURNING u.id
)
UPDATE sessions SET revoked_at = now() WHERE revoked_at IS NULL AND user_id IN (SELECT id FROM moved);
CREATE UNIQUE INDEX users_private_workspace ON users (tenant_id);
-- +goose StatementEnd

-- +goose Down
-- Keep separated accounts and their data isolated even if the constraints are rolled back.
DROP INDEX users_private_workspace;
DROP INDEX users_login_unique;
