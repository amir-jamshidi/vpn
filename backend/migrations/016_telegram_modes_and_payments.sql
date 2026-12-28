-- 016_telegram_modes_and_payments.sql
-- Additive migration: explicit Telegram operational modes (safe default: disabled),
-- Telegram Stars (XTR) support, immutable financial ledger, order snapshots, and message priorities.

ALTER TABLE bot_runtime
    ADD COLUMN IF NOT EXISTS bot_mode TEXT NOT NULL DEFAULT 'disabled'
        CHECK (bot_mode IN ('disabled', 'support_only', 'sandbox', 'live_stars', 'live_card')),
    ADD COLUMN IF NOT EXISTS sales_enabled BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE plans
    ADD COLUMN IF NOT EXISTS stars_price BIGINT NOT NULL DEFAULT 0;

ALTER TABLE bot_orders
    ADD COLUMN IF NOT EXISTS idempotency_key TEXT,
    ADD COLUMN IF NOT EXISTS currency TEXT NOT NULL DEFAULT 'IRT',
    ADD COLUMN IF NOT EXISTS stars_amount BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS telegram_charge_id TEXT,
    ADD COLUMN IF NOT EXISTS provider_charge_id TEXT,
    ADD COLUMN IF NOT EXISTS snapshot JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS provisioning_status TEXT NOT NULL DEFAULT 'pending',
    ADD COLUMN IF NOT EXISTS refunded_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS receipt_expires_at TIMESTAMPTZ;

CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_orders_telegram_charge_id
    ON bot_orders(telegram_charge_id)
    WHERE telegram_charge_id IS NOT NULL AND telegram_charge_id <> '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_orders_idempotency_key
    ON bot_orders(idempotency_key)
    WHERE idempotency_key IS NOT NULL AND idempotency_key <> '';

CREATE TABLE IF NOT EXISTS financial_ledger (
    id BIGSERIAL PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    order_id BIGINT REFERENCES bot_orders(id) ON DELETE SET NULL,
    subscription_id UUID REFERENCES subscriptions(id) ON DELETE SET NULL,
    entry_type TEXT NOT NULL CHECK (entry_type IN (
        'deposit', 'wallet_spend', 'earned_revenue', 'stars_payment',
        'refund', 'reversal', 'referral_grant', 'test_grant', 'admin_adjustment'
    )),
    currency TEXT NOT NULL DEFAULT 'IRT',
    amount BIGINT NOT NULL,
    balance_after BIGINT NOT NULL DEFAULT 0,
    idempotency_key TEXT UNIQUE,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_financial_ledger_user ON financial_ledger(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_financial_ledger_order ON financial_ledger(order_id);

ALTER TABLE bot_messages
    ADD COLUMN IF NOT EXISTS priority INT NOT NULL DEFAULT 10,
    ADD COLUMN IF NOT EXISTS sensitive BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS target_user_id UUID;

CREATE INDEX IF NOT EXISTS idx_bot_messages_priority_due
    ON bot_messages(priority, due, id)
    WHERE NOT failed;

INSERT INTO system_settings(key, value) VALUES
    ('support_contact', '{"url":"","label":"پشتیبانی","email":""}'::jsonb)
ON CONFLICT DO NOTHING;
