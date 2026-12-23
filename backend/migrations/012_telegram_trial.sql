-- FULL W one-time trial subscription settings, claim tracking, and per-subscription node restriction

INSERT INTO system_settings(key, value) VALUES (
    'bot_trial',
    '{"enabled":true,"hours":24,"mb":500,"max_connections":1,"node_ids":[]}'::jsonb
) ON CONFLICT DO NOTHING;

ALTER TABLE bot_accounts
    ADD COLUMN IF NOT EXISTS trial_claimed_at TIMESTAMPTZ;

ALTER TABLE subscriptions
    ADD COLUMN IF NOT EXISTS allowed_node_ids UUID[] NOT NULL DEFAULT '{}';
