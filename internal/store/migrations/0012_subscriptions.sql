-- A session's subscriptions to topics (docs/design/messages.md, slice
-- E): a message sent to issue:ID reaches the sessions subscribed to the
-- issue, and one sent to epic:ID those subscribed to the epic or to any
-- of its direct children. A subscription is the session's, and ends with
-- its row in the agents registry: the prune and sessions_per_principal
-- delete that row, and the delete takes its subscriptions with it. A
-- rename of the row's principal carries them with it too, for when
-- forgetting a principal renames its rows to its handle (ar-f47igkxi).
-- Valid on Postgres 16 and later; nothing here needs 18.
CREATE TABLE subscriptions (
  principal VARCHAR(255) NOT NULL,
  session   VARCHAR(255) NOT NULL,
  issue_id  VARCHAR(64)  NOT NULL REFERENCES issues (id),
  at        TIMESTAMP(6) NOT NULL,
  PRIMARY KEY (principal, session, issue_id),
  FOREIGN KEY (principal, session) REFERENCES agents (principal, session) ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE INDEX subscriptions_issue ON subscriptions (issue_id);
