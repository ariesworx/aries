-- An inbox item's body holds a message whole (docs/design/messages.md):
-- message_bytes is at most 4000, and the other kinds still quote at most
-- 200 bytes of their cause. Postgres widens a VARCHAR's limit without
-- rewriting the table or its index. Valid on Postgres 16 and later.
ALTER TABLE inbox ALTER COLUMN body TYPE VARCHAR(4096);
