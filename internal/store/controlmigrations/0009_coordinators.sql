-- The role @coordinators (docs/design/messages.md §3.1). One row per
-- principal per project, beside members rather than a third value of
-- members.role: a principal stays a member or an admin and may also
-- coordinate. Ending the membership deletes the row in the same write.
--
-- No foreign keys. The control schema validates in Go, as 0001 does for
-- members. Upgrade creates the table empty.

CREATE TABLE coordinators (
  principal  VARCHAR(64)  NOT NULL,
  project    CHAR(36)     NOT NULL,
  granted_by VARCHAR(255) NOT NULL,
  granted_at TIMESTAMP(6) NOT NULL,
  rev        BIGINT       NOT NULL,
  PRIMARY KEY (project, principal)
);
CREATE INDEX coordinators_principal ON coordinators (principal);
