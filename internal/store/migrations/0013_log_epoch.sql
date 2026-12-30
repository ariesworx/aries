-- The log's epoch (docs/design/event-export.md §4.1): a random id, 32
-- lowercase hex digits, written once when a project's schema is made, so
-- that an event is named for good by project, epoch and seq. A restore
-- from an older dump numbers new events with seqs already handed out;
-- `ariesd control new-epoch` writes a new epoch after one, so a restored
-- log is a new one to a reader. Its row in settings is named log_epoch,
-- and its value is a JSON string. gen_random_uuid's 122 random bits are
-- the id's; its version and variant digits are fixed. A schema that
-- already has an epoch keeps it.
-- Valid on Postgres 16 and later; nothing here needs 18.
INSERT INTO settings (name, value, source, updated_at, rev)
VALUES ('log_epoch', to_json(replace(gen_random_uuid()::text, '-', '')), 'migration',
        (now() AT TIME ZONE 'UTC'), 1)
ON CONFLICT (name) DO NOTHING;
