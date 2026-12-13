-- An idempotent write's stored request and result are read only within
-- the idempotency window (Options.IdemWindow), so the reaper's Prune
-- clears them once past it, keeping the key, so that a result does not
-- keep the names it may hold for good (decided by the maintainer, 13 Dec
-- 2026). This index holds only the events that still keep a result,
-- oldest first, so that each run finds them without reading the log.
CREATE INDEX events_idem_kept ON events (at) WHERE idem_result IS NOT NULL;
