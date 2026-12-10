-- Messages (docs/design/messages.md). Valid on Postgres 16 and later.
--
-- An inbox item's body holds a message whole: message_bytes is at most
-- 4000, and the other kinds still quote at most 200 bytes of their
-- cause. Postgres widens a VARCHAR's limit without rewriting the table
-- or its index.
ALTER TABLE inbox ALTER COLUMN body TYPE VARCHAR(4096);

-- messages_per_hour counts a principal's message.send events of the last
-- hour on every send; events_actor_op is (op, principal, session) and
-- would read all of them before filtering on the time.
CREATE INDEX events_op_principal_at ON events (op, principal, at);
