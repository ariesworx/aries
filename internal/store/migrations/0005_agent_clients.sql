-- What a session's client said at its handshake: its version (aries's
-- release, or '' when it gave none the store records) and the protocol
-- it spoke (0 for a row written before this migration, or a session
-- that has not said). `ariesd upgrade --check` reads them to name the
-- sessions a release would refuse. They ride on the registry's rows,
-- which the Sessions limit and agent_keep already bound.
ALTER TABLE agents ADD COLUMN client_version VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE agents ADD COLUMN proto INTEGER NOT NULL DEFAULT 0;
