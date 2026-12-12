-- +goose Up
CREATE TABLE technical_plan_default_templates (
    tenant_id uuid PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    template_id uuid NOT NULL REFERENCES export_templates(id) ON DELETE NO ACTION
);

-- +goose Down
DROP TABLE technical_plan_default_templates;
