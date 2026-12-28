-- 014_security_and_audit.sql
-- Additive migration: session revocation, MFA readiness, audit logging,
-- separated bridge secrets, explicit bind addresses, and failover tracking.

ALTER TABLE admins
    ADD COLUMN IF NOT EXISTS token_version BIGINT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS mfa_secret TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS mfa_enabled BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE IF NOT EXISTS admin_sessions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    admin_id UUID NOT NULL REFERENCES admins(id) ON DELETE CASCADE,
    csrf_token TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_admin_sessions_admin ON admin_sessions(admin_id, expires_at DESC);

CREATE TABLE IF NOT EXISTS admin_audit_logs (
    id BIGSERIAL PRIMARY KEY,
    admin_id UUID REFERENCES admins(id) ON DELETE SET NULL,
    action TEXT NOT NULL,
    target_type TEXT NOT NULL DEFAULT '',
    target_id TEXT NOT NULL DEFAULT '',
    details JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_admin_audit_created ON admin_audit_logs(created_at DESC);

ALTER TABLE nodes
    ADD COLUMN IF NOT EXISTS bridge_secret TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS desired_revision BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS applied_revision BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_sync_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS last_sync_error TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS listen_bind_ip TEXT NOT NULL DEFAULT '0.0.0.0',
    ADD COLUMN IF NOT EXISTS allow_direct_exit BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS consecutive_failures INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS consecutive_successes INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS failover_cooldown_until TIMESTAMPTZ;

ALTER TABLE node_routes
    ADD COLUMN IF NOT EXISTS consecutive_failures INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS consecutive_successes INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_e2e_ok BOOLEAN,
    ADD COLUMN IF NOT EXISTS last_e2e_checked_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS failover_cooldown_until TIMESTAMPTZ;
