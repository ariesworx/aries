-- Organization memory and the scope key the server workflow floor
-- shares (docs/design/organization-memory.md). scope_kind and scope_id
-- address every server-wide row. v0.10.0 admits one key: kind 'server',
-- id ''. A later kind is a new migration that widens the checks.
--
-- kind on an organization memory is 'note' only. 'lesson' waits for the
-- lesson tier, which widens this check. There is no issue column: an
-- issue id belongs to one project.
--
-- No foreign keys. The control schema validates in Go, as 0001 does for
-- members. Upgrade creates the tables empty: no project enters the
-- audience, and no memory is copied in.

CREATE TABLE settings (
  scope_kind VARCHAR(16)  NOT NULL,
  scope_id   VARCHAR(64)  NOT NULL,
  name       VARCHAR(128) NOT NULL,
  value      JSON         NOT NULL,
  source     VARCHAR(32)  NOT NULL,
  updated_at TIMESTAMP(6) NOT NULL,
  rev        BIGINT       NOT NULL,
  PRIMARY KEY (scope_kind, scope_id, name),
  CONSTRAINT settings_scope CHECK (scope_kind = 'server' AND scope_id = '')
);

CREATE TABLE org_memories (
  id         VARCHAR(32)  NOT NULL,
  scope_kind VARCHAR(16)  NOT NULL,
  scope_id   VARCHAR(64)  NOT NULL,
  mem_key    VARCHAR(255) COLLATE "C" NOT NULL,
  body       TEXT         NOT NULL,
  pinned     BOOLEAN      NOT NULL DEFAULT FALSE,
  deleted    BOOLEAN      NOT NULL DEFAULT FALSE,
  kind       VARCHAR(16)  NOT NULL DEFAULT 'note',
  author     VARCHAR(255) NOT NULL,
  updated_by VARCHAR(255) NOT NULL,
  created_at TIMESTAMP(6) NOT NULL,
  updated_at TIMESTAMP(6) NOT NULL,
  rev        BIGINT       NOT NULL,
  PRIMARY KEY (id),
  CONSTRAINT org_memories_scope CHECK (scope_kind = 'server' AND scope_id = ''),
  CONSTRAINT org_memories_kind CHECK (kind IN ('note'))
);
CREATE UNIQUE INDEX org_memories_key ON org_memories (scope_kind, scope_id, mem_key);
CREATE INDEX org_memories_recent ON org_memories (updated_at);
CREATE INDEX org_memories_author ON org_memories (author, scope_kind, scope_id);

CREATE TABLE org_memory_tags (
  memory_id VARCHAR(32)  NOT NULL,
  tag       VARCHAR(255) COLLATE "C" NOT NULL,
  PRIMARY KEY (memory_id, tag)
);
CREATE INDEX org_memory_tags_tag ON org_memory_tags (tag);

-- Projects allowed to read the scope. The project's id, as members
-- records it.
CREATE TABLE org_audience (
  scope_kind VARCHAR(16)  NOT NULL,
  scope_id   VARCHAR(64)  NOT NULL,
  project    CHAR(36)     NOT NULL,
  added_by   VARCHAR(255) NOT NULL,
  added_at   TIMESTAMP(6) NOT NULL,
  rev        BIGINT       NOT NULL,
  PRIMARY KEY (scope_kind, scope_id, project),
  CONSTRAINT org_audience_scope CHECK (scope_kind = 'server' AND scope_id = '')
);
CREATE INDEX org_audience_project ON org_audience (project);

-- The org-admin role. One row per principal, server-wide, not a project
-- membership. members.role stays member or admin.
CREATE TABLE org_admins (
  principal VARCHAR(64)  NOT NULL,
  added_by  VARCHAR(255) NOT NULL,
  added_at  TIMESTAMP(6) NOT NULL,
  rev       BIGINT       NOT NULL,
  PRIMARY KEY (principal)
);
