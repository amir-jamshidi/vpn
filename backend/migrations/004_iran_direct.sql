-- AtlasVPN Migration 004: Per-Subscription Iran Direct Routing (VIP Split Tunneling)

ALTER TABLE subscriptions
    ADD COLUMN IF NOT EXISTS iran_direct BOOLEAN NOT NULL DEFAULT FALSE;
