-- Add random public order_code to bot_orders so sequential sales counts are never exposed

ALTER TABLE bot_orders
    ADD COLUMN IF NOT EXISTS order_code TEXT NOT NULL DEFAULT '';

-- Backfill existing orders with unique 6-digit random codes
DO $$
DECLARE
    r record;
    code text;
BEGIN
    FOR r IN SELECT id FROM bot_orders WHERE order_code = '' LOOP
        LOOP
            code := (100000 + floor(random() * 900000))::bigint::text;
            EXIT WHEN NOT EXISTS (SELECT 1 FROM bot_orders WHERE order_code = code);
        END LOOP;
        UPDATE bot_orders SET order_code = code WHERE id = r.id;
    END LOOP;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_orders_order_code
    ON bot_orders(order_code)
    WHERE order_code <> '';
