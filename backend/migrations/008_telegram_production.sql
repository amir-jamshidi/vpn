-- Production payment flow, receipt review, alerts, and notification tracking for Telegram Bot

INSERT INTO system_settings(key, value) VALUES
    ('bot_admin_alerts', 'true'::jsonb),
    ('bot_expiry_alerts', 'true'::jsonb)
ON CONFLICT DO NOTHING;

ALTER TABLE bot_runtime
    ADD COLUMN IF NOT EXISTS payment_mode TEXT NOT NULL DEFAULT 'card';

ALTER TABLE bot_orders
    ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'pending',
    ADD COLUMN IF NOT EXISTS payment_method TEXT NOT NULL DEFAULT 'card',
    ADD COLUMN IF NOT EXISTS receipt_file_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS receipt_text TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS submitted_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS reviewed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS reviewed_by_tg BIGINT,
    ADD COLUMN IF NOT EXISTS reviewed_by_web UUID,
    ADD COLUMN IF NOT EXISTS reject_reason TEXT NOT NULL DEFAULT '';

-- Backfill existing orders cleanly
UPDATE bot_orders
SET status = 'approved',
    payment_method = 'test',
    reviewed_at = COALESCE(reviewed_at, test_confirmed_at)
WHERE test_confirmed_at IS NOT NULL AND status = 'pending';

UPDATE bot_orders
SET status = 'cancelled'
WHERE cancelled AND test_confirmed_at IS NULL AND status = 'pending';

CREATE INDEX IF NOT EXISTS idx_bot_orders_status ON bot_orders(status, id DESC);

ALTER TABLE subscriptions
    ADD COLUMN IF NOT EXISTS warned_traffic_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS warned_expiry_at TIMESTAMPTZ;
