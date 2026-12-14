-- Every principal gets a handle, made once and kept (design §17.7,
-- exit criterion I4, decided by the maintainer 12 Dec 2026): u: and 16
-- hex digits, random, never derived from the name or from telemetry's
-- key, so that deleting or rotating that key leaves the event log's
-- handles resolvable. A colon is in no principal's name, so a handle is
-- never taken for one. A row made before this migration is given one by
-- it, since the default is evaluated for each row; a row made after, by
-- its insert. The digits are SHA-256 of a random UUID's bytes, all
-- core functions a Postgres in FIPS mode allows (md5 it refuses). Two
-- of the 64-bit handles the backfill makes could collide, and the
-- unique index below would then fail the migration, which changes
-- nothing and runs again at the next start: the odds are about n²/2⁶⁵
-- for n principals, accepted.
ALTER TABLE principals ADD COLUMN handle VARCHAR(32) COLLATE "C" NOT NULL
  DEFAULT ('u:' || substr(encode(sha256(uuid_send(gen_random_uuid())), 'hex'), 1, 16));
ALTER TABLE principals ADD CONSTRAINT principals_handle_form CHECK (handle ~ '^u:[0-9a-f]{16}$');
CREATE UNIQUE INDEX principals_handle ON principals (handle);
