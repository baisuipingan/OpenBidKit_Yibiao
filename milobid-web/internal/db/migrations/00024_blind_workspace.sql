-- +goose Up
ALTER TABLE blind_checks ADD COLUMN input_file_key TEXT NOT NULL DEFAULT '';
ALTER TABLE blind_fixes ADD COLUMN input_signature TEXT NOT NULL DEFAULT '';
ALTER TABLE blind_checks ALTER COLUMN fix_rules SET DEFAULT ARRAY['struct.doc_props', 'struct.comment', 'struct.revision', 'text.hidden', 'struct.hyperlink', 'struct.field', 'struct.header_footer', 'image.meta', 'struct.bookmark', 'page.paper_size', 'page.margins', 'page.background', 'para.line_spacing', 'para.first_line_indent', 'para.space_before_after', 'para.alignment', 'font.chinese', 'font.western', 'font.size', 'font.bold', 'font.italic', 'font.underline', 'font.color', 'font.highlight', 'font.effects', 'font.char_spacing', 'font.scaling', 'table.font', 'table.size', 'table.indent', 'table.shading', 'image.color', 'text.irregular', 'text.linebreak', 'struct.empty_paragraph', 'struct.heading_number', 'struct.toc']::text[];
UPDATE blind_checks SET fix_rules=DEFAULT WHERE cardinality(fix_rules)=0;

CREATE TABLE blind_custom_presets (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    profile JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_blind_custom_presets_tenant ON blind_custom_presets(tenant_id, created_at);

-- +goose Down
ALTER TABLE blind_checks ALTER COLUMN fix_rules SET DEFAULT '{}';
DROP TABLE blind_custom_presets;
ALTER TABLE blind_fixes DROP COLUMN input_signature;
ALTER TABLE blind_checks DROP COLUMN input_file_key;
