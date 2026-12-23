CREATE TABLE bot_runtime (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 enabled boolean NOT NULL DEFAULT true,
 last_poll timestamptz,
 owner_id bigint,
 username text,
 support text
);
INSERT INTO bot_runtime DEFAULT VALUES;
ALTER TABLE bot_audit ALTER COLUMN actor DROP NOT NULL;
ALTER TABLE bot_audit ADD COLUMN web_actor uuid;
ALTER TABLE bot_audit ADD CHECK ((actor IS NULL) <> (web_actor IS NULL));
