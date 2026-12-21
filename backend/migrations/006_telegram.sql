INSERT INTO system_settings(key,value) VALUES
 ('price_per_gb_toman','8000'),('bot_reward_gb','5'),('bot_referrals','true'),
 ('bot_custom','true'),('bot_support','""') ON CONFLICT DO NOTHING;

-- Existing panel plans stay private unless explicitly published.
ALTER TABLE plans ADD COLUMN bot_visible boolean NOT NULL DEFAULT false;
INSERT INTO plans(name,duration_days,data_limit_bytes,price,bot_visible)
 SELECT format('%s روزه، %s گیگابایت',m*30,m*g),m*30,m*g*1073741824::bigint,
 m*g*(SELECT value::text::bigint FROM system_settings WHERE key='price_per_gb_toman'),true
 FROM generate_series(1,3) m CROSS JOIN unnest(ARRAY[30,50,70,100]) g;

CREATE TABLE bot_accounts (
 user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
 invite uuid UNIQUE NOT NULL DEFAULT gen_random_uuid(),
 inviter uuid REFERENCES users ON DELETE SET NULL,
 state text NOT NULL DEFAULT '',
 discount integer NOT NULL DEFAULT 0 CHECK(discount BETWEEN 0 AND 99),
 discount_version bigint NOT NULL DEFAULT 0,
 pending_gb bigint NOT NULL DEFAULT 0,
 started_at timestamptz NOT NULL DEFAULT now(),
 CHECK(user_id<>inviter)
);
CREATE TABLE bot_admins(telegram_id bigint PRIMARY KEY);
CREATE TABLE bot_cards(
 id bigserial PRIMARY KEY, number text NOT NULL UNIQUE CHECK(number ~ '^[0-9]{16}$'),
 holder text NOT NULL, enabled boolean NOT NULL DEFAULT true, last_used timestamptz
);
CREATE TABLE bot_orders(
 id bigserial PRIMARY KEY, buyer uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 plan uuid, days integer NOT NULL CHECK(days BETWEEN 1 AND 90),
 gb integer NOT NULL CHECK(gb BETWEEN 1 AND 300),
 rate bigint NOT NULL, amount bigint NOT NULL, discount integer NOT NULL, discount_version bigint NOT NULL,
 card bigint REFERENCES bot_cards ON DELETE SET NULL,
 renewal uuid, result uuid, created_at timestamptz NOT NULL DEFAULT now(),
 cancelled boolean NOT NULL DEFAULT false, test_confirmed_at timestamptz
);
CREATE INDEX bot_orders_buyer ON bot_orders(buyer,id DESC);
CREATE TABLE bot_rewards(
 id bigserial PRIMARY KEY, recipient uuid REFERENCES users ON DELETE SET NULL,
 friend uuid UNIQUE REFERENCES users ON DELETE SET NULL,
 gb integer NOT NULL, days integer NOT NULL DEFAULT 0, created_at timestamptz DEFAULT now()
);
CREATE TABLE bot_audit(id bigserial PRIMARY KEY, actor bigint NOT NULL, action text NOT NULL, created_at timestamptz DEFAULT now());
CREATE TABLE bot_updates(id bigint PRIMARY KEY, received_at timestamptz DEFAULT now());
CREATE TABLE bot_messages(
 id bigserial PRIMARY KEY, chat bigint NOT NULL, payload jsonb NOT NULL,
 attempts int NOT NULL DEFAULT 0, due timestamptz DEFAULT now(), failed boolean NOT NULL DEFAULT false
);
CREATE INDEX bot_messages_due ON bot_messages(due,id) WHERE NOT failed;
CREATE TABLE bot_sync(
 node uuid REFERENCES nodes ON DELETE CASCADE,
 subscription uuid NOT NULL, PRIMARY KEY(node,subscription),
 version bigint DEFAULT 1, due timestamptz DEFAULT now()
);
