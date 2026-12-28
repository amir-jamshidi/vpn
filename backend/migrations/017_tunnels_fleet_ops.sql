-- 017_tunnels_fleet_ops.sql
-- Additive migration for Midos Tunnel feature adoption in AtlasVPN:
-- Pooled/reverse/automatic/kernel tunnel links, directional endpoints, durable two-peer jobs,
-- multi-exit route policy groups, monthly link budgets, versioned topology layouts,
-- fleet enrollment/update/readdress jobs, path benchmarks, and allowlisted alert webhooks.
-- Preserves all existing direct routes (node_routes.link_id IS NULL) and disabled-by-default flags.

CREATE TABLE IF NOT EXISTS tunnel_links (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    edge_node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE RESTRICT,
    exit_node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE RESTRICT,
    mode TEXT NOT NULL CHECK (mode IN ('forward', 'reverse', 'automatic', 'kernel')),
    preset TEXT NOT NULL DEFAULT 'balanced' CHECK (preset IN ('balanced', 'low_latency', 'high_concurrency', 'throughput')),
    carrier_count INTEGER NOT NULL DEFAULT 2 CHECK (
        (mode = 'kernel' AND carrier_count >= 1 AND carrier_count <= 8) OR
        (mode = 'automatic' AND carrier_count >= 2 AND carrier_count <= 8) OR
        (mode IN ('forward', 'reverse') AND carrier_count >= 1 AND carrier_count <= 8)
    ),
    kernel_mode TEXT CHECK (kernel_mode IS NULL OR kernel_mode IN ('gre_ipsec', 'esp', 'esp_udp', 'gre', 'fou')),
    loopback_port INTEGER NOT NULL CHECK (loopback_port >= 1024 AND loopback_port <= 65535),
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    revision BIGINT NOT NULL DEFAULT 1,
    state TEXT NOT NULL DEFAULT 'planned' CHECK (state IN ('planned', 'prepared', 'verifying', 'active', 'draining', 'removed', 'failed')),
    observed_active_direction TEXT NOT NULL DEFAULT '' CHECK (observed_active_direction IN ('', 'forward', 'reverse')),
    last_switch_at TIMESTAMPTZ,
    last_switch_reason TEXT NOT NULL DEFAULT '',
    switch_count INTEGER NOT NULL DEFAULT 0,
    config_options JSONB NOT NULL DEFAULT '{}'::jsonb,
    monthly_budget_bytes BIGINT NOT NULL DEFAULT 0 CHECK (monthly_budget_bytes >= 0),
    monthly_used_bytes BIGINT NOT NULL DEFAULT 0 CHECK (monthly_used_bytes >= 0),
    budget_stop_on_cap BOOLEAN NOT NULL DEFAULT FALSE,
    budget_warn_percent INTEGER NOT NULL DEFAULT 80 CHECK (budget_warn_percent >= 1 AND budget_warn_percent <= 100),
    budget_reset_day INTEGER NOT NULL DEFAULT 1 CHECK (budget_reset_day >= 1 AND budget_reset_day <= 28),
    budget_epoch_month TEXT NOT NULL DEFAULT to_char(NOW() AT TIME ZONE 'UTC', 'YYYY-MM'),
    budget_warned_at TIMESTAMPTZ,
    budget_stopped_at TIMESTAMPTZ,
    last_health_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (edge_node_id <> exit_node_id),
    CHECK ((mode = 'kernel' AND kernel_mode IS NOT NULL) OR (mode <> 'kernel' AND kernel_mode IS NULL)),
    UNIQUE (edge_node_id, loopback_port)
);

CREATE INDEX IF NOT EXISTS idx_tunnel_links_edge ON tunnel_links(edge_node_id);
CREATE INDEX IF NOT EXISTS idx_tunnel_links_exit ON tunnel_links(exit_node_id);
CREATE INDEX IF NOT EXISTS idx_tunnel_links_state ON tunnel_links(state);

CREATE TABLE IF NOT EXISTS tunnel_endpoints (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    link_id UUID NOT NULL REFERENCES tunnel_links(id) ON DELETE CASCADE,
    direction TEXT NOT NULL CHECK (direction IN ('forward', 'reverse')),
    position INTEGER NOT NULL DEFAULT 0 CHECK (position >= 0 AND position < 16),
    peer_address TEXT NOT NULL,
    port INTEGER NOT NULL CHECK (port >= 1 AND port <= 65535),
    transport TEXT NOT NULL DEFAULT 'tls' CHECK (transport IN ('tls', 'ws', 'grpc', 'tcp', 'quic', 'kcp', 'ssh', 'stealth', 'dns_udp', 'icmp')),
    options JSONB NOT NULL DEFAULT '{}'::jsonb,
    credential_ref TEXT NOT NULL DEFAULT '',
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (link_id, direction, position)
);

CREATE INDEX IF NOT EXISTS idx_tunnel_endpoints_link ON tunnel_endpoints(link_id, direction, position);

-- Nullable link_id on node_routes: NULL preserves direct Trojan/TLS bridge.
-- ON DELETE RESTRICT forbids dangling references and forbids implicit conversion to NULL on link deletion.
ALTER TABLE node_routes
    ADD COLUMN IF NOT EXISTS link_id UUID REFERENCES tunnel_links(id) ON DELETE RESTRICT,
    ADD COLUMN IF NOT EXISTS last_e2e_revision BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_e2e_direction TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_node_routes_link ON node_routes(link_id) WHERE link_id IS NOT NULL;

-- Pre-computed plans with revision preconditions (HTTP 409 on stale apply).
CREATE TABLE IF NOT EXISTS tunnel_plans (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    link_id UUID REFERENCES tunnel_links(id) ON DELETE CASCADE,
    action TEXT NOT NULL CHECK (action IN ('create', 'update', 'drain', 'rollback', 'delete')),
    base_revision BIGINT NOT NULL DEFAULT 0,
    target_revision BIGINT NOT NULL DEFAULT 1,
    payload_json JSONB NOT NULL,
    preview_json JSONB NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    applied_at TIMESTAMPTZ,
    created_by UUID REFERENCES admins(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tunnel_plans_link ON tunnel_plans(link_id, created_at DESC);

-- Durable two-peer reconciliation jobs with per-node acknowledgments and bounded state machine.
CREATE TABLE IF NOT EXISTS tunnel_jobs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    link_id UUID NOT NULL REFERENCES tunnel_links(id) ON DELETE CASCADE,
    plan_id UUID REFERENCES tunnel_plans(id) ON DELETE SET NULL,
    idempotency_key TEXT NOT NULL UNIQUE,
    action TEXT NOT NULL CHECK (action IN ('apply', 'drain', 'rollback', 'delete', 'readdress')),
    target_revision BIGINT NOT NULL DEFAULT 1,
    state TEXT NOT NULL DEFAULT 'planned' CHECK (state IN ('planned', 'prepared', 'verifying', 'active', 'draining', 'removed', 'failed', 'rolled_back')),
    plan_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    edge_node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE RESTRICT,
    exit_node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE RESTRICT,
    former_peer_node_id UUID REFERENCES nodes(id) ON DELETE SET NULL,
    edge_ack_revision BIGINT NOT NULL DEFAULT 0,
    exit_ack_revision BIGINT NOT NULL DEFAULT 0,
    edge_status TEXT NOT NULL DEFAULT 'pending',
    exit_status TEXT NOT NULL DEFAULT 'pending',
    former_peer_ack BOOLEAN NOT NULL DEFAULT TRUE,
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 8,
    due_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    lease_owner TEXT NOT NULL DEFAULT '',
    leased_until TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tunnel_jobs_due
    ON tunnel_jobs(state, due_at)
    WHERE state IN ('planned', 'prepared', 'verifying', 'draining');
CREATE INDEX IF NOT EXISTS idx_tunnel_jobs_link ON tunnel_jobs(link_id, created_at DESC);

-- Monthly link budget checkpoints keyed by (link_id, counter_epoch) from one authoritative side.
CREATE TABLE IF NOT EXISTS tunnel_budget_checkpoints (
    link_id UUID NOT NULL REFERENCES tunnel_links(id) ON DELETE CASCADE,
    counter_epoch TEXT NOT NULL,
    last_bytes BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (link_id, counter_epoch)
);

-- Multi-exit routing policy groups (pinned, priority failover, weighted new-connection balancing).
CREATE TABLE IF NOT EXISTS tunnel_route_groups (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    edge_node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    listen_port INTEGER NOT NULL CHECK (listen_port >= 1 AND listen_port <= 65535),
    policy TEXT NOT NULL DEFAULT 'pinned' CHECK (policy IN ('pinned', 'failover', 'weighted')),
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (edge_node_id, listen_port)
);

CREATE TABLE IF NOT EXISTS tunnel_route_group_members (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    group_id UUID NOT NULL REFERENCES tunnel_route_groups(id) ON DELETE CASCADE,
    link_id UUID REFERENCES tunnel_links(id) ON DELETE RESTRICT,
    exit_node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE RESTRICT,
    weight INTEGER NOT NULL DEFAULT 100 CHECK (weight >= 1 AND weight <= 1000),
    priority INTEGER NOT NULL DEFAULT 0,
    is_spare BOOLEAN NOT NULL DEFAULT FALSE,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (group_id, exit_node_id)
);

-- Versioned visual topology layout coordinates & viewport (strictly separate from authoritative state).
CREATE TABLE IF NOT EXISTS topology_layouts (
    id TEXT PRIMARY KEY DEFAULT 'default',
    version BIGINT NOT NULL DEFAULT 1,
    nodes_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    viewport_json JSONB NOT NULL DEFAULT '{"x":0,"y":0,"zoom":1}'::jsonb,
    updated_by UUID REFERENCES admins(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO topology_layouts (id, version, nodes_json, viewport_json)
VALUES ('default', 1, '{}'::jsonb, '{"x":0,"y":0,"zoom":1}'::jsonb)
ON CONFLICT (id) DO NOTHING;

-- Node capability, version, fingerprint, and hardware benchmark metadata.
ALTER TABLE nodes
    ADD COLUMN IF NOT EXISTS agent_version TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS xray_version TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS capabilities_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS host_fingerprint TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS last_benchmark_json JSONB NOT NULL DEFAULT '{}'::jsonb;

-- Fleet short-lived single-use enrollment grants bound to expected host & role.
CREATE TABLE IF NOT EXISTS fleet_enrollment_grants (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    token_hash TEXT NOT NULL UNIQUE,
    expected_host TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('iran_edge', 'foreign_exit')),
    region TEXT NOT NULL DEFAULT '',
    node_name TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    enrolled_node_id UUID REFERENCES nodes(id) ON DELETE SET NULL,
    created_by UUID REFERENCES admins(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Resumable fleet installation, canary update, readdress, and uninstall jobs.
CREATE TABLE IF NOT EXISTS fleet_install_jobs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    node_id UUID REFERENCES nodes(id) ON DELETE SET NULL,
    grant_id UUID REFERENCES fleet_enrollment_grants(id) ON DELETE SET NULL,
    kind TEXT NOT NULL CHECK (kind IN ('install', 'update', 'readdress', 'uninstall')),
    current_step TEXT NOT NULL DEFAULT 'inventory',
    steps_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    target_version TEXT NOT NULL DEFAULT '',
    previous_version TEXT NOT NULL DEFAULT '',
    manifest_digest TEXT NOT NULL DEFAULT '',
    proposed_address TEXT NOT NULL DEFAULT '',
    dry_run BOOLEAN NOT NULL DEFAULT FALSE,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'completed', 'failed', 'cancelled', 'rolled_back')),
    last_error TEXT NOT NULL DEFAULT '',
    created_by UUID REFERENCES admins(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_fleet_jobs_status ON fleet_install_jobs(status, created_at DESC);

-- On-demand path tests and host hardware benchmarks (kept separate from route probes and E2E tests).
CREATE TABLE IF NOT EXISTS path_benchmarks (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    source_node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    target_node_id UUID REFERENCES nodes(id) ON DELETE SET NULL,
    link_id UUID REFERENCES tunnel_links(id) ON DELETE SET NULL,
    kind TEXT NOT NULL CHECK (kind IN ('path', 'host')),
    direction TEXT NOT NULL DEFAULT '',
    transport TEXT NOT NULL DEFAULT '',
    region TEXT NOT NULL DEFAULT '',
    auth_ms INTEGER NOT NULL DEFAULT 0,
    ttfb_ms INTEGER NOT NULL DEFAULT 0,
    upload_mbps DOUBLE PRECISION NOT NULL DEFAULT 0,
    download_mbps DOUBLE PRECISION NOT NULL DEFAULT 0,
    loss_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    cpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_mb DOUBLE PRECISION NOT NULL DEFAULT 0,
    sample_count INTEGER NOT NULL DEFAULT 1,
    status TEXT NOT NULL DEFAULT 'completed' CHECK (status IN ('running', 'completed', 'failed')),
    error_message TEXT NOT NULL DEFAULT '',
    details_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_path_benchmarks_source ON path_benchmarks(source_node_id, created_at DESC);

-- Optional allowlisted HTTPS alert webhooks (extends existing Telegram alerts without changing bot sales modes).
CREATE TABLE IF NOT EXISTS alert_webhooks (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    url TEXT NOT NULL,
    secret_ref TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    min_severity TEXT NOT NULL DEFAULT 'warning' CHECK (min_severity IN ('info', 'warning', 'critical')),
    last_status_code INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    failure_count INTEGER NOT NULL DEFAULT 0,
    last_sent_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Seed disabled-by-default feature flags in system_settings (operator can inspect/manage safely).
INSERT INTO system_settings (key, value) VALUES
    ('tunnel_feature_flags', '{"tunnels_enabled":false,"automatic_mode_enabled":false,"experimental_transports_enabled":false,"kernel_links_enabled":false,"proxy_protocol_v2_enabled":false}'::jsonb),
    ('admin_panel_security', '{"private_panel_path":"/","login_challenge_enabled":false,"acme_domain":"","acme_enabled":false}'::jsonb)
ON CONFLICT (key) DO NOTHING;
