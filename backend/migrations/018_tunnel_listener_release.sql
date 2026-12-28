-- Keep job history and release the listener only after both peers confirm removal.
CREATE UNIQUE INDEX IF NOT EXISTS idx_tunnel_links_reserved_loopback
    ON tunnel_links (edge_node_id, loopback_port) WHERE state <> 'removed';

ALTER TABLE tunnel_links DROP CONSTRAINT IF EXISTS tunnel_links_edge_node_id_loopback_port_key;
