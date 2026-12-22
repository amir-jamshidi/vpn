-- Preserve historical card number/holder snapshots on orders for accurate monthly accounting reports

ALTER TABLE bot_orders
    ADD COLUMN IF NOT EXISTS card_number TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS card_holder TEXT NOT NULL DEFAULT '';

UPDATE bot_orders o
SET card_number = c.number,
    card_holder = c.holder
FROM bot_cards c
WHERE o.card = c.id AND o.card_number = '';

CREATE INDEX IF NOT EXISTS idx_bot_orders_reviewed_at
    ON bot_orders(reviewed_at DESC)
    WHERE status = 'approved';
