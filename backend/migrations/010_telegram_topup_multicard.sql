-- Support wallet top-up orders (days=0, gb=0) in bot_orders and keep payments intact on subscription deletion

ALTER TABLE bot_orders
    ADD COLUMN IF NOT EXISTS order_kind TEXT NOT NULL DEFAULT 'subscription';

-- Relax days/gb check constraints to allow 0 for wallet top-up orders
DO $$
DECLARE
    con record;
BEGIN
    FOR con IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'bot_orders'::regclass
          AND contype = 'c'
          AND (pg_get_constraintdef(oid) LIKE '%days%' OR pg_get_constraintdef(oid) LIKE '%gb%')
    LOOP
        EXECUTE format('ALTER TABLE bot_orders DROP CONSTRAINT %I', con.conname);
    END LOOP;
END $$;

ALTER TABLE bot_orders
    ADD CONSTRAINT bot_orders_kind_check CHECK (
        (order_kind = 'topup' AND days = 0 AND gb = 0)
        OR (order_kind = 'subscription' AND days BETWEEN 1 AND 90 AND gb BETWEEN 1 AND 300)
    );
