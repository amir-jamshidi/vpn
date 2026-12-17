-- AtlasVPN Migration 003: Online User Tracking, Device Limit, Per-Route Latency, Auto-Failover

ALTER TABLE subscriptions
    ADD COLUMN IF NOT EXISTS last_online_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS online_ip_count INTEGER NOT NULL DEFAULT 0;

ALTER TABLE node_routes
    ADD COLUMN IF NOT EXISTS last_latency_ms INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_checked_at TIMESTAMPTZ;

INSERT INTO system_settings (key, value, updated_at)
VALUES ('auto_failover', '{"enabled": true}'::jsonb, NOW())
ON CONFLICT (key) DO NOTHING;
