-- +goose Up
-- +goose StatementBegin

-- 1. 租户商业化配置与额度台账
CREATE TABLE IF NOT EXISTS tenant_commercial_config (
  tenant_id           UUID PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
  plan_tier           TEXT NOT NULL DEFAULT 'trial',           -- trial | silver | gold | enterprise
  credits_balance     INTEGER NOT NULL DEFAULT 20,             -- 剩余可用标书生成额度（点数）
  require_unlock_pay  BOOLEAN NOT NULL DEFAULT false,          -- true 时开启“试看+付费解密下载”
  tier_model_routing  JSONB NOT NULL DEFAULT '{}'::jsonb,      -- {"silver":{"profileId":"..."},"gold":{"profileId":"..."}}
  smtp_config_enc     BYTEA,                                   -- 加密存储的 SMTP 邮件发送配置
  updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 2. 工程师 / 投标师协助工单表
CREATE TABLE IF NOT EXISTS engineer_assist_orders (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id           UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  project_id          UUID REFERENCES projects(id) ON DELETE SET NULL,
  user_id             UUID REFERENCES users(id) ON DELETE SET NULL,
  service_type        TEXT NOT NULL,                           -- 'outline' | 'refine' | 'turnkey'
  contact_info        TEXT NOT NULL,                           -- 手机或邮箱
  requirement_note    TEXT NOT NULL DEFAULT '',
  status              TEXT NOT NULL DEFAULT 'pending',         -- pending | assigned | in_progress | delivered | closed
  assigned_engineer   TEXT NOT NULL DEFAULT '',
  delivery_email      TEXT NOT NULL DEFAULT '',
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_assist_orders_tenant ON engineer_assist_orders (tenant_id, created_at DESC);

-- 3. 成品邮件交付记录表
CREATE TABLE IF NOT EXISTS email_delivery_logs (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id           UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  project_id          UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  asset_id            UUID REFERENCES assets(id) ON DELETE SET NULL,
  recipient_email     TEXT NOT NULL,
  status              TEXT NOT NULL DEFAULT 'queued',          -- queued | sent | failed
  error_message       TEXT NOT NULL DEFAULT '',
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  sent_at             TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_email_delivery_logs_project ON email_delivery_logs (tenant_id, project_id, created_at DESC);

-- 4. 额度流水记录表
CREATE TABLE IF NOT EXISTS credit_transactions (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id           UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  user_id             UUID REFERENCES users(id) ON DELETE SET NULL,
  project_id          UUID REFERENCES projects(id) ON DELETE SET NULL,
  delta               INTEGER NOT NULL,                        -- 正数充值，负数消耗
  reason              TEXT NOT NULL,                           -- 'recharge' | 'generate_silver' | 'generate_gold' | 'unlock_export'
  balance_after       INTEGER NOT NULL,
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_credit_transactions_tenant ON credit_transactions (tenant_id, project_id, created_at DESC);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS credit_transactions;
DROP TABLE IF EXISTS email_delivery_logs;
DROP TABLE IF EXISTS engineer_assist_orders;
DROP TABLE IF EXISTS tenant_commercial_config;
-- +goose StatementEnd
