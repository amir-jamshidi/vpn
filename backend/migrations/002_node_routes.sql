-- AtlasVPN Migration 002: Multi-Route (1 Iran Edge -> N Foreign Exits on dedicated ports)

CREATE TABLE IF NOT EXISTS node_routes (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    name TEXT NOT NULL,
    iran_node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    foreign_node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    listen_port INTEGER NOT NULL CHECK (listen_port >= 1 AND listen_port <= 65535),
    traffic_multiplier DOUBLE PRECISION NOT NULL DEFAULT 1.0,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    priority INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (iran_node_id, listen_port)
);

CREATE INDEX IF NOT EXISTS idx_node_routes_iran ON node_routes(iran_node_id);
CREATE INDEX IF NOT EXISTS idx_node_routes_foreign ON node_routes(foreign_node_id);

-- Automatically migrate any existing Iran Edge -> Upstream Foreign Exit link into a primary route
INSERT INTO node_routes (name, iran_node_id, foreign_node_id, listen_port, traffic_multiplier, is_active, priority)
SELECT
    n.name || ' ➔ ' || u.name,
    n.id,
    u.id,
    n.xray_port,
    n.traffic_multiplier,
    TRUE,
    0
FROM nodes n
JOIN nodes u ON n.upstream_node_id = u.id
WHERE n.role = 'iran_edge'
ON CONFLICT (iran_node_id, listen_port) DO NOTHING;
