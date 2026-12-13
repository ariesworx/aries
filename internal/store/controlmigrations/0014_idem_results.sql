-- An idempotent write's stored request and result are read only within
-- the idempotency window, so the daemon clears them once past it
-- (Control.PruneResults), keeping the key, as a project's 0011 does
-- (decided by the maintainer, 13 Dec 2026). This index holds only the
-- events that still keep a result, oldest first.
CREATE INDEX events_idem_kept ON events (at) WHERE idem_result IS NOT NULL;
