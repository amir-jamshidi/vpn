-- 001_initial_schema.sql
-- Scalable VPN Platform Schema (Control Plane + Multi-Node Data Plane + Future Telegram Bot & Gaming Protocols)

CREATE EXTENSION IF NOT EXISTS "pgcrypto";

-- 1. Admins
CREATE TABLE IF NOT EXISTS admins (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    username TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'superadmin',
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    last_login_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 2. End Users (decoupled from subscriptions; ready for Telegram Bot & Wallet)
CREATE TABLE IF NOT EXISTS users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    display_name TEXT NOT NULL,
    telegram_id BIGINT UNIQUE,
    telegram_username TEXT,
    wallet_balance BIGINT NOT NULL DEFAULT 0,
    note TEXT NOT NULL DEFAULT '',
    is_banned BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 3. Plans (templates for Admin Panel & future Telegram Bot store)
CREATE TABLE IF NOT EXISTS plans (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    data_limit_bytes BIGINT NOT NULL DEFAULT 0, -- 0 = unlimited
    duration_days INT NOT NULL DEFAULT 30,      -- 0 = unlimited
    price BIGINT NOT NULL DEFAULT 0,
    traffic_multiplier DOUBLE PRECISION NOT NULL DEFAULT 1.0,
    max_connections INT NOT NULL DEFAULT 2,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 4. Nodes (Iran Edge Relay servers & Foreign Exit servers)
CREATE TABLE IF NOT EXISTS nodes (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('iran_edge', 'foreign_exit')),
    region TEXT NOT NULL DEFAULT 'IR',
    public_ip TEXT NOT NULL,
    domain TEXT NOT NULL DEFAULT '',
    agent_port INT NOT NULL DEFAULT 8443,
    agent_token TEXT NOT NULL,
    xray_port INT NOT NULL DEFAULT 443,
    protocol TEXT NOT NULL DEFAULT 'vless_reality',
    protocol_config JSONB NOT NULL DEFAULT '{}'::jsonb,
    traffic_multiplier DOUBLE PRECISION NOT NULL DEFAULT 1.0,
    upstream_node_id UUID REFERENCES nodes(id) ON DELETE SET NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    is_killed BOOLEAN NOT NULL DEFAULT FALSE,
    status TEXT NOT NULL DEFAULT 'offline' CHECK (status IN ('online', 'degraded', 'offline', 'killed')),
    last_seen_at TIMESTAMPTZ,
    last_latency_ms INT NOT NULL DEFAULT 0,
    cpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    ram_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    active_connections INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_nodes_role ON nodes(role);
CREATE INDEX IF NOT EXISTS idx_nodes_upstream ON nodes(upstream_node_id);

-- 5. Subscriptions
CREATE TABLE IF NOT EXISTS subscriptions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plan_id UUID REFERENCES plans(id) ON DELETE SET NULL,
    name TEXT NOT NULL,
    sub_token TEXT UNIQUE NOT NULL,
    xray_uuid UUID UNIQUE NOT NULL DEFAULT gen_random_uuid(),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled', 'expired', 'limited', 'revoked')),
    data_limit_bytes BIGINT NOT NULL DEFAULT 0, -- 0 = unlimited
    raw_used_bytes BIGINT NOT NULL DEFAULT 0,
    billed_used_bytes BIGINT NOT NULL DEFAULT 0,
    traffic_multiplier DOUBLE PRECISION NOT NULL DEFAULT 1.0,
    expires_at TIMESTAMPTZ,
    max_connections INT NOT NULL DEFAULT 2,
    note TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_subscriptions_user_id ON subscriptions(user_id);
CREATE INDEX IF NOT EXISTS idx_subscriptions_status ON subscriptions(status);
CREATE INDEX IF NOT EXISTS idx_subscriptions_sub_token ON subscriptions(sub_token);

-- 6. Traffic Logs (time-series snapshots for charts & auditing)
CREATE TABLE IF NOT EXISTS traffic_logs (
    id BIGSERIAL PRIMARY KEY,
    subscription_id UUID NOT NULL REFERENCES subscriptions(id) ON DELETE CASCADE,
    node_id UUID REFERENCES nodes(id) ON DELETE SET NULL,
    uplink_bytes BIGINT NOT NULL DEFAULT 0,
    downlink_bytes BIGINT NOT NULL DEFAULT 0,
    raw_bytes BIGINT NOT NULL DEFAULT 0,
    billed_bytes BIGINT NOT NULL DEFAULT 0,
    applied_multiplier DOUBLE PRECISION NOT NULL DEFAULT 1.0,
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_traffic_logs_sub_time ON traffic_logs(subscription_id, recorded_at DESC);
CREATE INDEX IF NOT EXISTS idx_traffic_logs_recorded_at ON traffic_logs(recorded_at DESC);

-- 7. Node Health Logs (automatic health check history)
CREATE TABLE IF NOT EXISTS node_health_logs (
    id BIGSERIAL PRIMARY KEY,
    node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    status TEXT NOT NULL,
    latency_ms INT NOT NULL DEFAULT 0,
    tunnel_ok BOOLEAN NOT NULL DEFAULT FALSE,
    cpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    ram_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    error_message TEXT NOT NULL DEFAULT '',
    checked_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_node_health_logs_node_time ON node_health_logs(node_id, checked_at DESC);

-- 8. Alert Events (Admin dashboard alerts + ready for Telegram Bot notifications)
CREATE TABLE IF NOT EXISTS alert_events (
    id BIGSERIAL PRIMARY KEY,
    severity TEXT NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    event_type TEXT NOT NULL,
    node_id UUID REFERENCES nodes(id) ON DELETE SET NULL,
    message TEXT NOT NULL,
    notified_telegram BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_alert_events_created ON alert_events(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_alert_events_unnotified ON alert_events(notified_telegram) WHERE notified_telegram = FALSE;

-- 9. Wallet & Payment Transactions (ready for Phase 4 Telegram Bot)
CREATE TABLE IF NOT EXISTS transactions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    subscription_id UUID REFERENCES subscriptions(id) ON DELETE SET NULL,
    type TEXT NOT NULL CHECK (type IN ('deposit', 'purchase', 'renewal', 'refund', 'admin_adjustment')),
    amount BIGINT NOT NULL,
    balance_after BIGINT NOT NULL,
    status TEXT NOT NULL DEFAULT 'completed' CHECK (status IN ('pending', 'completed', 'failed')),
    reference_id TEXT NOT NULL DEFAULT '',
    note TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_transactions_user_id ON transactions(user_id, created_at DESC);

-- 10. System Settings
CREATE TABLE IF NOT EXISTS system_settings (
    key TEXT PRIMARY KEY,
    value JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO system_settings (key, value) VALUES
    ('global_kill_switch', '{"enabled": false, "reason": ""}'::jsonb),
    ('global_traffic_multiplier', '{"multiplier": 1.0}'::jsonb),
    ('subscription_config', '{"public_base_url": "", "brand_name": "AtlasVPN", "update_interval_hours": 12}'::jsonb)
ON CONFLICT (key) DO NOTHING;
