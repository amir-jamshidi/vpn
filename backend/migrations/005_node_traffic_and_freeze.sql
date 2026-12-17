-- AtlasVPN Migration 005: Immutable Per-Node Traffic Accounting & Global Time Freeze

ALTER TABLE nodes
    ADD COLUMN IF NOT EXISTS total_traffic_bytes BIGINT NOT NULL DEFAULT 0;

-- Backfill existing recorded per-node traffic from immutable traffic_logs
UPDATE nodes n
SET total_traffic_bytes = COALESCE(sub.tot, 0)
FROM (
    SELECT node_id, SUM(raw_bytes)::bigint AS tot
    FROM traffic_logs
    WHERE node_id IS NOT NULL
    GROUP BY node_id
) sub
WHERE n.id = sub.node_id AND n.total_traffic_bytes = 0;

INSERT INTO system_settings (key, value, updated_at)
VALUES ('time_freeze', '{"frozen": false, "frozen_at": null}'::jsonb, NOW())
ON CONFLICT (key) DO NOTHING;
