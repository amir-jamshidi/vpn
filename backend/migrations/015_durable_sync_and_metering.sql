-- 015_durable_sync_and_metering.sql
-- Additive migration: backend-owned durable sync queue with leases/revisions/tombstones,
-- named installation profiles, non-destructive stats checkpoints, and distributed worker leases.

CREATE TABLE IF NOT EXISTS node_sync_jobs (
    id BIGSERIAL PRIMARY KEY,
    node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    subscription_id UUID,
    action TEXT NOT NULL CHECK (action IN ('full_sync', 'add_user', 'remove_user', 'kill_on', 'kill_off')),
    desired_revision BIGINT NOT NULL DEFAULT 1,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'leased', 'done', 'failed')),
    attempts INT NOT NULL DEFAULT 0,
    max_attempts INT NOT NULL DEFAULT 8,
    due_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    lease_owner TEXT NOT NULL DEFAULT '',
    leased_until TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_node_sync_jobs_due
    ON node_sync_jobs(status, due_at, id)
    WHERE status IN ('pending', 'leased');

CREATE INDEX IF NOT EXISTS idx_node_sync_jobs_node
    ON node_sync_jobs(node_id, desired_revision DESC);

CREATE TABLE IF NOT EXISTS subscription_tombstones (
    subscription_id UUID NOT NULL,
    node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    xray_uuid UUID NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    acked_at TIMESTAMPTZ,
    PRIMARY KEY (subscription_id, node_id)
);

CREATE TABLE IF NOT EXISTS subscription_profiles (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    subscription_id UUID NOT NULL REFERENCES subscriptions(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    xray_uuid UUID UNIQUE NOT NULL DEFAULT gen_random_uuid(),
    sub_token TEXT UNIQUE NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    revoked_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_subscription_profiles_sub ON subscription_profiles(subscription_id);

ALTER TABLE subscriptions
    ADD COLUMN IF NOT EXISTS provisioning_state TEXT NOT NULL DEFAULT 'ready' CHECK (provisioning_state IN ('pending', 'ready', 'failed')),
    ADD COLUMN IF NOT EXISTS provisioned_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS frozen_credit_seconds BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS support_ref TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS recovery_code_hash TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS is_trial BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE IF NOT EXISTS node_stats_checkpoints (
    node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    epoch_id TEXT NOT NULL,
    metric_key TEXT NOT NULL,
    last_value BIGINT NOT NULL DEFAULT 0,
    last_seq BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (node_id, epoch_id, metric_key)
);

CREATE TABLE IF NOT EXISTS traffic_batches (
    node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    epoch_id TEXT NOT NULL,
    seq BIGINT NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (node_id, epoch_id, seq)
);

CREATE TABLE IF NOT EXISTS worker_leases (
    loop_name TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    leased_until TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
