-- An agent is a principal of its own (decision 8): a worker run for a
-- person, its owner, with keys of its own. A human gate is decided by
-- the principal's kind, which the server knows from the key, and not by
-- the session string the client sends. An agent decides none.
--
-- Every principal from before is a person or a service, so the new
-- checks hold for the rows already there. A person still has no owner.
-- A service or an agent has one.
ALTER TABLE principals DROP CONSTRAINT principals_kind;
ALTER TABLE principals ADD CONSTRAINT principals_kind CHECK (kind IN ('person', 'service', 'agent'));
ALTER TABLE principals DROP CONSTRAINT principals_service_owner;
ALTER TABLE principals ADD CONSTRAINT principals_kind_owner CHECK ((kind IN ('service', 'agent')) = (owner IS NOT NULL));
