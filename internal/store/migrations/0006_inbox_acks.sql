-- An acknowledgement is one session's. inbox.read_at stays the
-- principal-wide read: items acked before this migration, and items the
-- unread cap marks read. A session's own ack is a row here and does not
-- set inbox.read_at, so another session of the principal still sees the
-- item. Valid on Postgres 16 and later; nothing here needs 18.
CREATE TABLE inbox_acks (
  inbox_id BIGINT       NOT NULL REFERENCES inbox (id) ON DELETE CASCADE,
  session  VARCHAR(255) NOT NULL,
  read_at  TIMESTAMP(6) NOT NULL,
  PRIMARY KEY (inbox_id, session)
);
