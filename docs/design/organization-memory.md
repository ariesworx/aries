# Organization memory

**Design, 3 December 2026, proposed for v0.10.0 (aries-iakie56e).**
Nothing in it is built.

Organization memory is guidance written once and read by many projects
on one server. Decision 93 pulled it forward into the minor releases
before v1.0.0, with the project workflow. Decision 95 accepts the
server-wide default workflow (W5, aries-42y6iz35) and says the two
share one scope key in the control store: whichever is designed first
defines the key. This document defines it. W5's floor rule stays the
one [aries.md](aries.md#219-many-projects-and-an-organizations-default)
already accepted; §6 says how that rule uses the key, and does not
replace §21.

v0.10.0 is the first release after v0.9.1 whose binary migrates the
database. v0.9.0's control schema runs through
`0006_trust_rules`. v0.9.1, cut from `main` after that tag, carries
`0007_agent_principals` (the migration behind refusing human gates
from agent and service principals) and leaves the protocol at 11.
v0.10.0 appends `0008` and raises the protocol once, to 12.

Bearings is developed separately and is out of scope. This document
does not specify it.

## 1. Scope and non-goals

### In v0.10.0

- A scope key, `(kind, id)`, with one value: kind `server`, id empty.
  One server is one organization (enterprise review, question 7,
  answered 19 October 2026).
- Organization memories in the control store: create, replace, forget,
  pin, recall, compare-and-swap on `rev`, tombstones, the secrets
  lint, and the same size limits as a project memory.
- An audience: the projects a server admin names. A project outside it
  reads none. A new project joins none. `prime` shows none outside the
  set (design §6, as built 1 December 2026).
- Reads from a project that is in the audience, through the `recall`
  and `prime` the members and their agents already call.
- Writes, grants, revokes, and pins as a person's act from the session
  `cli`, by a server admin, refused to agent and service principals
  the way a human gate is refused after v0.9.1.
- The control `settings` table, addressed by the same scope key, so
  W5's server document has a row to occupy. §6 says what v0.10.0
  enforces of that document.
- Protocol 12. Project schemas gain no migration.

### Later

- W5's create-time merge, when it does not land in the same release.
  The key and the `settings` table are in v0.10.0 either way, so a
  later minor adds behavior on `workflow.set` and no second protocol
  bump. §6 and question 4.
- A lesson as an organization memory of kind `lesson`, with
  provenance, approval, and the cross-project lesson read
  ([lessons.md](lessons.md#10-lessons-across-the-organization), L2f,
  aries-ymuolcla). v0.10.0 has no `kind` column. L2f's migration adds
  it. That revises the sentence in lessons.md that this design would
  build the kind: the column waits until that tier has a second
  project and an injection test, which is the condition decision 101
  already set.
- A scope kind between the server and a project. The check constraint
  admits `server` only. A later migration widens it. v0.10.0 writes
  no such row.
- A role narrower than server admin for who may write (enterprise
  review E6's `policy` role). v0.10.0 uses server admin.
- Search by meaning. Recall stays key, tag, and text, as project
  recall is.
- A propose-then-approve aggregate. The write is the approval. §5.

### Out of scope

- The pseudonymous handle in logs (decision 97, aries-k723g26u). §5
  says what organization memory stores for authorship, and stops.
- A tamper-evident hash chain over the event log. It stays deferred
  until after v1.0.0. v0.10.0 adds no hash column, chain, or
  verification op. The control event log remains the history (rule 7).
- Copying `team` or `project` memories into the organization, a
  backfill of existing projects into the audience, and any change to
  the three project scopes.
- New telemetry instruments and new log-event names. Both are kept
  once recorded (`TestNamesKept`). The control event is the audit
  record. The request line that already names the op gains no body
  and no memory key (rule 2).
- Sextant's series, prices, plans, and anything a project store
  already remembers for one repository.

### Settled, and not reopened here

| Decision | What it already says |
|---|---|
| 93 | Organization memory ships in a minor release before v1.0.0 |
| 95, §21.12 item 10 | The server workflow is a floor. A project adds to it and cannot loosen a required line. It lives in the control store and shares organization memory's scope |
| §21.9 | The floor applies at the next `create` of every project. Nothing is retroactive |
| §6, 1 December 2026 | `team` stays inside its project. Organization memory reaches only the projects an admin names |
| 101 | Raw lessons do not cross projects. Organization lessons stay out of `prime` and `start` until L2f's conditions hold |
| 97 | Names in logs become an opaque handle before v1.0.0. This design does not build that handle |
| v0.9.1 | An agent principal and a service principal decide no human gate, whatever session the client sends |

## 2. Domain model

Memory is a supporting context
([domain-review.md](domain-review.md#23-memory-supporting)): one
aggregate, a memory, keyed by scope and key, written by the project's
store. Organization memory is the same concept with a different
consistency boundary. The project's store cannot hold the one copy
every project reads, and a copy in each schema would drift. The
boundary is the server, so the aggregate lives in the control store,
whose writer is already the server's (`Control.write`, rule 5). It
does not become part of identity. Identity's tables are untouched.

### Language

The word *scope* already means three things (domain review): a
memory's reach, a token's scope (`cli`, `mcp`, `ci`), and a lesson's
`factory` or `project`. This design adds a fourth only as a defined
pair, and uses the other words as follows.

| Term | Meaning here |
|---|---|
| Scope key | The pair `(kind, id)` that addresses server-wide records. v0.10.0 has one key: kind `server`, id `""` |
| Organization memory | A memory record stored at the server scope key. On the wire its scope is `server`, beside `project`, `team`, and `user` |
| Audience | The set of projects allowed to read the server scope key. Membership is a project id, granted or revoked. It does not copy memories |
| Floor | W5's rule for the server workflow document: a project document keeps every required line of the server document. The audience does not apply to it |
| Server admin | A principal `admins:` names who is not disabled (`Control.IsServerAdmin`). A project admin is a member with role `admin`, and is not a server admin |
| Person | A principal of kind `person`, or of empty kind. An agent and a service are not people (`wtx.humanPrincipal`) |

*Key* in this document is a memory key. An SSH key, an idempotency
key, and a primary key are named as those.

### Aggregates and values

**Server scope** is an entity with identity `ScopeKey{Kind: "server", ID: ""}`.
The control store has one. Nobody creates or deletes it. Its
changeable part is the audience.

**Organization memory** is the aggregate. Its identity is
`(scope key, memory key)`.

| Field | Kind | Rule |
|---|---|---|
| `id` | value, 16 characters, the id `newMemoryID` already mints | Stable across forget and revive |
| Scope key | value | `server` / `""` only, in v0.10.0 |
| Memory key | value | The project memory's pattern: 1 to `memory_key_bytes` bytes, letters, digits, and `._:/@+-`, starting with a letter or a digit, compared byte for byte |
| Body | value | 1 to `memory_body_bytes` bytes, safe text, secrets lint |
| Tags | value, a set | At most `tags_per_memory`, each within `memory_tag_bytes`, the project tag pattern, sorted |
| Pinned | value | A pin raises `rev` and leaves `updated_at` |
| Author | value, principal name | The authenticated principal of the first remember. The client does not send it |
| Updated by | value, principal name | The authenticated principal of the last content write |
| `rev` | value | Starts at 1. Rises on every change, including forget and revive |
| Deleted | value | A tombstone. Body, tags, and pin are cleared. The key and `rev` remain until the cap prunes the row |
| Created at, updated at | value | The control store's clock, `wtx.now`, never `time.Now` (rule 19) |

There is no issue link. An issue id belongs to one project; the same
id in another project is a different issue. A memory about one
project's issue stays in that project's schema. A client that sends
`issue` with scope `server` is refused `invalid`, and the fix says to
record that link as a project memory.

There is no owner column. Project `user` scope needs one because the
same key belongs to many principals. The server scope has a single
owner, the organization, so the unique key is `(scope kind, scope id,
memory key)` alone.

**Audience membership** is an entity of the server scope: project id,
who granted it, when, and a `rev`. Granting a project that is already
in the audience returns the existing row and writes no event, the way
`member.set` of the same role does.

**Project memory** is unchanged. `project`, `team`, and `user` stay
columns in that project's `memories` table. `team` remains a
project-local intent (conventions, as against repository facts) and
reaches that project's members. The sentence in
[concepts.md](../concepts.md#memory) that says `team` will reach
further is the first draft. The 1 December note in
[design §6](aries.md#6-memory) already corrected the reach; this
document names the aggregate. The implementation pull request updates
the guide. This one leaves it, because the behavior is not built
(rule 17).

### Invariants

1. The project store refuses scope `server`. The handler routes that
   scope to `Control` before `Store.Remember`. A test calls
   `Store.Remember` with scope `server` and gets `invalid`, so a
   missed route cannot insert a server row into a project schema.
2. A memory key is unique at its scope key, byte for byte, tombstones
   included, until a pruned tombstone is gone.
3. `rev` only rises. Remember with `rev` 0 creates. Remember or forget
   with any other `rev` is a compare-and-swap: `UPDATE … WHERE id = $n
   AND rev = $m`, and a miss is `conflict` naming the stored rev and
   who wrote it (rule 6). A revive of a tombstone continues at the
   next rev.
4. The body, the key, and the tags pass `internal/secretscan` and
   `safetext`, the same checks as a project memory.
5. The author and the updater are the actor of the write. A disabled
   principal has already failed the handshake (decision 20).
6. A write, a pin, a grant, and a revoke are a server admin of kind
   person (empty kind counts as a person), from the session `cli`.
   §5 is the matrix.
7. A read of a memory returns it to a member of a project in the
   audience, and to a server admin. Anyone else gets an empty recall,
   the same shape as a scope with no rows.
8. The audience lists active projects only. A grant of an unknown
   project is `not_found`, as `member.set` of an unknown project is. A
   project that exists and is not active (creating or archived) is
   `invalid`, and the fix says to activate it. A revoke of a project
   that has since been archived succeeds and drops the row.
9. Grant and revoke do not write project schemas. The control
   transaction is the only transaction (rule 5). A project inbox is
   not notified, because that write would be a second store.
10. `org_memories_per_scope` counts by author at the scope key,
    tombstones included (rule 18). At the cap, the author's oldest
    tombstones at that key are deleted in the same write, by
    `updated_at` then id, through the control writer's touch, with no
    event (rule 7). Live memories past the cap are refused `invalid`,
    and the fix says to forget some or raise the limit. Replacing an
    existing key is allowed at the cap. The name is not
    `memories_per_scope`: that key is already `store.Limits`, and
    `server.Limits` inlines both structs into one `limits:` map
    (`TestLimitNames`).
11. A pin is not a content change: `rev` rises, `updated_at` does not,
    and the event is `memory.pin` or `memory.unpin`.
12. The write closure re-reads the row and is safe to run again
    (rule 8). A lost transaction (SQLSTATE 40001 or 40P01, or 23505 on
    the unique key) is retried from the start by `Control.write`.

### What prime and start show

`prime` for a project in the audience includes **pinned** organization
memories, and no unpinned ones. They are ordered before the project's
pinned memories, newest first within the band, and they share the cap
and the data fence `prime` already puts around memories
(`internal/mcpserver/prime.go`: the note that memories are quoted
data). The query reads at most as many pinned rows as `prime` asked
for, so the cost stays bounded as the table grows. Tags are stored so
a later ranking can match them to issue labels; v0.10.0's prime does
not.

`start` does not include organization memories. Its five slots stay
the project memories relevant to that issue. An organization memory
has no issue link, and decision 101 already keeps organization
lessons out of `start`.

A project outside the audience receives neither list. A server admin
recalling from a project outside the audience still receives the
rows, so the admin can read what they are about to grant.

Question 1 asks the maintainer to confirm the pinned-only rule. The
1 December decision says `prime` shows organization memory inside the
set and is silent on pinned against unpinned. Lessons.md keeps
lessons out of `prime` because that surface is read as instructions.
Pinned organization memories are a named set an admin chose to show
every session, which is a smaller surface than every row.

## 3. Storage and migration

### Where the rows live

One control migration, `0008_organization_memory.sql`, appended after
`0007_agent_principals`. No existing migration is edited (rule 9).
Project migrations stay at `0004_briefs`. A project schema a v0.9.x
`ariesd` migrated opens unchanged on v0.10.0.

The dialect is the one `0001` through `0007` use. The statements use
no syntax newer than the oldest server the store opens (Postgres 16;
the pinned server is 18). Keys that compare byte for byte use
`COLLATE "C"`. The store validates; the migration also checks the
scope key so a row outside v0.10.0's one key cannot sit there.

```sql
-- Organization memory and the scope key W5 shares (design,
-- organization-memory.md). scope_kind and scope_id address every
-- server-wide row. v0.10.0 admits one key: kind 'server', id ''.
-- A later kind is a new migration that widens the checks.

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
  author     VARCHAR(255) NOT NULL,
  updated_by VARCHAR(255) NOT NULL,
  created_at TIMESTAMP(6) NOT NULL,
  updated_at TIMESTAMP(6) NOT NULL,
  rev        BIGINT       NOT NULL,
  PRIMARY KEY (id),
  CONSTRAINT org_memories_scope CHECK (scope_kind = 'server' AND scope_id = '')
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
-- records it. No foreign key: the control schema validates in Go, as
-- 0001 does for members.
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
```

`settings` is created empty. W5 writes the row `name = 'workflow'`
when a server admin sets the server document. Until that set, reads
of the server workflow find no row, and a project's workflow behaves
as it does today.

Sizes (`memory_body_bytes` 4,096, `memory_key_bytes` 128,
`tags_per_memory` 20, `memory_tag_bytes` 64) are the project store's
`Limits`, which the daemon already configures. The count is a new
control limit, because `ControlLimits` is a separate struct:

| Limit | Default | Counts |
|---|---|---|
| `org_memories_per_scope` | 1000 | Live memories and tombstones one author holds at one scope key. A new key of `limits:`, on `ControlLimits`. `memories_per_scope` stays the project store's count; the two structs share one `limits:` map, so the keys differ |

The audience needs no separate cap. A project is granted once, and
`projects_per_server` (500) already bounds projects (rule 18). The
implementation records that sentence next to the limit in
`docs/server.md` so a reader sees why there is no
`audience_per_scope`.

### The index

The control index the daemon already keeps in memory gains the set of
project ids in the audience, refreshed in the grant and revoke write
the way memberships are. `prime` and `recall` consult that set and
open a control-store read only when the project is in it, or the
caller is a server admin. Memory bodies stay in Postgres. A body is
up to 4 KiB and there may be a thousand; they do not belong in the
index. W5's workflow document is at most 16 KiB
([§21.10](aries.md#2110-what-changes-on-the-server)) and is a
candidate for the same index when W5 lands. v0.10.0 puts the audience
set in the index, and the workflow document when the set path is
built.

### Backfill

None. Upgrade creates empty tables. No `team` row moves. No existing
project enters the audience. The first `prime` after upgrade matches
the `prime` from before it, until a server admin grants a project and
pins a memory.

### Protocol

`memory.grant` and `memory.revoke` are new ops, and `memory.audience`
is a new read. Rule 10 makes that one bump for the release. Later
changes before v0.10.0 ships join 12. Scope `server` on the existing
`remember`, `recall`, `forget`, and `pin` arguments is a new accepted
value of a field the wire already has; it rides the same bump so a
v0.10 client is refused by a v0.9 server at the handshake, with code
`version` and the fix to run `ariesd upgrade`, rather than failing on
the first of those calls.

| | Speaks | Accepts |
|---|---|---|
| v0.8.0, v0.9.0, v0.9.1 | 11 | 10 and 11 |
| v0.10.0 | 12 | 11 and 12 (`ProtoMin` moves to 11) |

A protocol 11 client keeps working against v0.10.0. It never sends
the new ops. Its `remember` and `recall` omit scope `server`. Its
`prime` result may include pinned organization memories for a project
in the audience: extra elements of a list it already renders, each
with scope `server`, which is a result change and needs no bump. A
protocol 12 client against a v0.9 server is refused at the handshake.
The server is upgraded first, then clients, as
[docs/server.md](../server.md) already says. The old binary's upgrade
health check is answered whatever protocol it speaks
(`server.ProbePrincipal`), so the bump does not fail the upgrade.

v0.7.0 speaks protocol 10. Moving `ProtoMin` to 11 refuses those
clients, which is the step v0.8.0 took with v0.6.0's protocol 9 and
v0.7.0 took with v0.5.0's protocol 8. Question 8 asks the maintainer
to confirm that drop.

`workflow.set`'s `scope` field already exists and v0.10.0 still
refuses `server` until the W5 slice accepts it. Accepting a value the
server used to refuse is behavior on an existing field. If that slice
ships in v0.10.0 it joins protocol 12. If it ships later, clients of
12 already speak every field it needs, and the later release adds no
op and no field, so the protocol stays 12.

### Upgrade and rollback

`ariesd upgrade` asks the staged binary `ariesd migrations`. `0008`
is new against a control schema at 0006 (v0.9.0) or 0007 (v0.9.1), so
the upgrade takes a `pg_dump --format=custom` of the whole database
before it swaps the binary, or checks the dump `--dump` names, and
refuses to continue if it cannot. The dump is the way back. There is
no down migration.

On start, the new `ariesd` runs pending control migrations, each in
one transaction with its `control_migrations` row. A migration that
fails leaves the schema at the previous version. A migration that
succeeds is permanent for that binary: an older `ariesd` refuses the
schema with `ErrSchemaTooNew`. `--rollback` restores the previous
binary and does not touch the database. Returning to v0.9.x means
stop `ariesd`, `pg_restore` the dump the upgrade printed on the
`dump:` line, then `ariesd upgrade --rollback --restart`. Restoring
a dump taken from v0.9.0 also returns the control schema through
0006, including undoing 0007; the dump is the database from before
any of the new binary's migrations.

A direct upgrade from v0.9.0 to v0.10.0 runs 0007 and then 0008 after
the one dump. An upgrade from v0.9.1 runs 0008 only. Project schemas
have nothing to run. `upgrade --check` reports the control schema's
pending names and takes no dump.

The AppArmor admin profile already allows `pg_dump` and `pg_restore`
under `@{ariesd_dumps}`. 0008 adds no path, so the profiles do not
change. The notes for v0.9.0 still say that confined dump has not been
run on a real server; v0.10.0 is the release that exercises it. That
run is the operator's, on the dogfood server, and it is outside the
test suite.

## 4. API and CLI

Writes return `{id, rev}` (rule 13). Lists return the compact memory
summary `recall` already uses, with `scope` set to `server`. Grant and
revoke return the audience row's `rev` and whether it changed.

### Ops

| Op | Args | Who | Token scopes besides `cli` |
|---|---|---|---|
| `remember`, `forget`, `pin` with scope `server` | The args those ops already have. `issue` is refused | Server admin, person, session `cli` | None for scope `server`. Project scopes stay as they are (`remember` and `forget` open to `mcp` and `ci`; `pin` open to `ci`) |
| `recall` with scope `server` | The args `recall` already has, including `prime` | A member of an audience project, or a server admin | `mcp` and `ci`, as `recall` is today |
| `memory.grant` | Project name | Server admin, person, session `cli` | None |
| `memory.revoke` | Project name | Server admin, person, session `cli` | None |
| `memory.audience` | None | Server admin, person, session `cli` | None |

The project name is the form `aries admin member` already takes. The
row stores the project's id. New ops go in the scope table with no
`mcp` or `ci` entry, and `TestEveryOpHasScopes` is updated in the same
change. They are absent from MCP (rule 12).

A server of one project, which has no control schema, refuses scope
`server` and the three new ops with `invalid`. The fix says this
server holds one project, and a project memory is recorded with
`aries remember`.

### CLI

Writes sit under `aries admin`, next to `aries admin workflow`, so a
session that can run `aries remember` cannot reach them by adding a
flag.

```text
aries admin memory show [KEY]
aries admin memory set KEY --body TEXT [--tag T ...] [--rev N] [--pin]
aries admin memory forget KEY [--rev N]
aries admin memory pin KEY | unpin KEY
aries admin memory grant PROJECT
aries admin memory revoke PROJECT
aries admin memory projects
```

`aries recall --scope server` is the member's read, from a checkout
of a project in the audience. From any other project it prints no rows
and exits 0. `aries remember`, `aries forget`, and `aries pin` keep
rejecting scope `server` in the client, as usage, and the message names
`aries admin memory set`, `forget`, or `pin`. The client's check today
says the scope must be `project`, `user`, or `team`
(`internal/cli/memory.go`); `recall` joins `server` to that list, and
the three writes do not. A client that sends the op anyway is refused
by the server with `forbidden` and the same next step.

`set` of the body in force, with the same tags and pin, writes nothing
and returns the current `rev`, as `workflow set` of the document in
force does. `--rev N` refuses a stale rev with `conflict`. Without
`--rev`, a set replaces whatever is stored, which is a person's act at
a terminal, the same choice W0 made for the workflow.

### MCP

The `recall` tool's scope enum gains `server`. The `remember` and
`forget` enums stay `project`, `user`, `team`. A client that sends
scope `server` on those two anyway is refused `forbidden`, and
`internal/mcpserver/errors.go` rewords the fix as the agent's next
step: tell the user a server admin records organization memory with
`aries admin memory set`. The agent is not told to run `aries admin`
itself (rule 12).

`prime` text includes a pinned organization memory as another memory
line inside the existing data fence, with its scope visible. The tool
schema adds one enum value. The budget stays 3,000 estimated tokens
(`TestTools`). Descriptions are not lengthened to explain the server
scope; `recall`'s description stays the one sentence it is. Question 6
covers the budget.

### Errors

Every refusal is a `proto.Error` with a code, a message that names the
cause, and a fix that names the next action (rule 11).

| Case | Code | Fix, in short |
|---|---|---|
| Scope `server` where the server has one project | `invalid` | Record it with `aries remember` in this project |
| Scope `server` on `remember` or `forget` from MCP, CI, or a session other than `cli` | `forbidden` | A server admin runs `aries admin memory set` from their own terminal |
| Caller is not a server admin | `forbidden` | Ask a server admin |
| Caller is an agent or a service principal | `forbidden` | A person records it from their own terminal |
| Stale or colliding `rev` | `conflict` | `recall` the key and send that rev |
| Cap, live rows | `invalid` | Forget some, or raise `org_memories_per_scope` |
| Secret in the key, body, or a tag | `invalid` | Record where the secret is kept, not the secret |
| `issue` set on scope `server` | `invalid` | Link it with a project memory |
| Grant of an unknown project | `not_found` | Name a project this server has |
| Grant of a project that is not active | `invalid` | Activate the project, then grant it |
| Server cannot be reached, for a write | (not queued) | The admin commands are never queued |

### Offline

`memory.grant`, `memory.revoke`, and scope `server` on `remember`,
`forget`, and `pin` are `outbox.Unqueued`, with the admin ops and
`workflow.set`. A queued `recall` of scope `server` is refused, the
way `ready` is refused offline: the audience may have changed, and a
cached body must not be served as current. `prime`'s cache keeps
answering the last `prime`, and already says so. That answer can still
contain a pinned organization memory after a revoke, or lack one after
a grant, until the next live `prime`. That is the cache's existing
bargain, and v0.10.0 does not add a push to invalidate it.

### Events

In the control event log, same transaction as the write (rule 7):

| Op | Target | State |
|---|---|---|
| `memory.create`, `memory.update`, `memory.forget`, `memory.pin`, `memory.unpin` | `memory:<id>` | Before and after: scope key, memory key, body, tags, pin, rev. The colon keeps the target from parsing as an issue id, so a project board never takes it for one. A forget's after state has an empty body |
| `memory.grant` | `audience:<project id>` | After: the project id, who granted, rev |
| `memory.revoke` | `audience:<project id>` | Before: the membership removed |

The idempotency result of `remember` and `forget` stores the id and
the rev only, so the idempotency row holds no more of the body than
the event does. Grant and revoke are idempotent by the row, as
`member.set` is, and take no idempotency key.

The control log is a server admin's. Members read the current memory
through `recall`, not through this log. v0.10.0 adds no `history` of
an organization memory.

## 5. Permissions

The kind is the server's, from the key. The session string is the
client's word. Organization memory uses both checks. `workflow.set`
today checks the session and not the kind; a server-scope write checks
the kind as well, because v0.9.1 established that an agent principal
sending `cli` is still an agent. W5's set of the server document uses
the same two checks (§6). The project's own `workflow.set` is left as
W0 built it.

| Actor | Read memories of an audience project | Read from outside it | Write, pin, grant, revoke |
|---|---|---|---|
| Server admin, kind person, session `cli` | Yes | Yes | Yes |
| Server admin, kind person, any other session | Yes, through `recall` and `prime` | Yes, through `recall` | `forbidden`, fix: run it in your own terminal |
| Server admin, kind agent or service, session `cli` included | Yes, if the principal can connect | Yes | `forbidden`, fix: a person records it |
| Project admin, member, or agent using a person's key, project in the audience | Yes | Empty recall, exit 0 | `forbidden`, fix: ask a server admin |
| Service principal that is a member of an audience project, scopes `mcp` or `ci` | Yes, `recall` | Empty | `forbidden` |
| Stranger, or a principal with no role in the project | The handshake already refuses the project | | |
| Disabled server admin | No (decision 20) | No | No |

An agent that authenticates with a person's key is that person. The
session check is what stops that agent's harness: the harness session
is not `cli`. Closing the remaining gap, a person at a terminal whose
agent can also open a terminal, is the move onto agent principals
(decision 97), which this design relies on and does not complete.

### Human gates

Organization memory creates no gate, passes none, waives none, and
rearms none. It is guidance. The workflow floor is what the server
enforces, and passing a gate stays the human-gate rules v0.9.1
shipped. There is no "approve this memory" gate in v0.10.0. A service
principal that reports a ci check it is named on is unchanged, and
that report does not write a memory.

### Audit

The events in §4 are the audit record: who, the session, the machine,
the op, the target, and the before and after states, on the control
clock. Grant and revoke name the project. A write names the memory's
key and body in the control log, which server admins can already read
for every other control event. The body has passed the secrets lint.
It is not exported on OTLP, and it is not a metric label (rule 2).

### Decision 97

`author`, `updated_by`, and `events.principal` store the principal
name, the same way every control event stores it today. v0.10.0 adds
no display name, no handle column, and no second author. `recall`
returns that name in the `author` and `updated_by` fields `proto.Memory`
already has.

When the handle work replaces names in logs, these columns are in its
set along with every other event. This design does not migrate old
rows and does not special-case new ones. Organization-memory writes
are an admin's acts from a terminal, so the rows accumulate at the
rate of those acts, not at the rate of issue traffic. They still
carry names until the handle lands. Question 9 asks whether that
handle should ship in v0.10.0 ahead of the first granted audience.

Counts of who wrote memories stay the per-author cap inside the store.
v0.10.0 exports no per-person series. Decision 97's rule that
intervention counts stay per issue and per session, never per person,
is about those counts; the cap is an enforcement limit, not a report.

## 6. How W5 builds on it

W5 waits on this key so the two features address one place
([§21.11](aries.md#2111-plan)). The place is the scope key of §2.
Organization memories and the server workflow document are both rows
at `(server, "")` in the control store: many memory rows, and one
`settings` row named `workflow`.

The audience is the memory feature's. The floor is the workflow
feature's, and decision 95 already applies it to every project's next
`create`, including a project that is not in the audience and a
project created after the document was set. Implementing the floor as
a filter on `org_audience` would contradict that decision. A project
can read the shared guidance, follow the shared floor, both, or
neither, and the two grants are different writes.

### The floor

The effective profile of a type is computed at `create` from the
server document and the project document, as §21.9 specifies:

| In the server document | In the project document |
|---|---|
| An item, a check, a review, or an approval marked required | Kept. A project `workflow.set` that drops it is refused `invalid`, and the message names the line |
| Any other line | A default the project replaces by naming the type |
| Close-out lines | Shown before the project's |

The comparison is a pure function of the two documents, with no store
and no clock:

```go
// Floor merges the server document and the project document.
// A project line that drops a required server line returns an error
// naming that line. server may be the zero document, and then project
// is the result.
func Floor(server, project proto.Workflow) (proto.Workflow, error)
```

`Floor` is unit-tested before either caller exists. The callers are
`workflow.set` of a project document, which refuses, and `create`,
which appends the effective profile's items the way W0 appends the
project profile's. The `create` event records both revs,
`workflow: {server, project, type}`, as §21.9 says. A server rev of 0
means no server document has been set, and the event records the
project rev only, as W0 does today.

`aries admin workflow set --server FILE` is the command §21.9 names.
It writes the `settings` row at the scope key, through `workflow.set`
with `scope: server`, which the server refuses until this slice. The
set is a server admin, kind person, session `cli`, the same two checks
as `aries admin memory set`. A project admin's `workflow.set` of the
project document stays authorized as W0 has it, and additionally fails
`Floor` when the file would loosen a required line. The refusal names
the line and the server rev, and the fix says to keep that line.

Both revs are recorded. A later set of either document changes no
existing issue (decision 95, item 14). A `create` queued offline takes
the floor in force when it is replayed, which W0 already says for the
project document; the queued answer keeps the words it has.

### What v0.10.0 wires

The migration creates `settings`. The pure `Floor` and its tests land
with the memory work, so W5 cannot grow a second notion of the key.
Whether `workflow.set` of scope `server` and the `create` merge land
in v0.10.0 or the next minor is question 4. The protocol consequence
is in §3: the later minor needs no bump.

Until the slice lands, `scope: server` on `workflow.set` stays
`invalid`, with the fix it has today. Projects keep the workflow they
have.

## 7. Test plan

Tests are written first, one behavior at a time, and each is seen
failing before the code that makes it pass. Store tests call
`t.Parallel()` and take their database from the package's `pgtest`
pool. `ARIES_REQUIRE_POSTGRES=1` is set for the store, server, and e2e
packages, as a skipped store test proves nothing.

### Pure tests, no database

- `ScopeKey` accepts `server` with an empty id and refuses every other
  kind, a non-empty id, and the memory scopes `project`, `team`, and
  `user`.
- `Floor`: a project document that drops a required item, check,
  review, or approval is refused, and the error names the line; a
  document that adds a line is the merge; a zero server document
  returns the project document; close-out lines of the server document
  come first.
- The permission decision as a function of kind, role, session, and
  audience membership, over the matrix in §5. The store tests then
  bind that function to Postgres; the table itself does not need a
  database.

### Store and migration, against Postgres

- Open a control schema, apply files `0001` through `0007` only, call
  `OpenControl`, and assert the recorded version is 8, the four tables
  exist, `org_audience` and `org_memories` and `settings` are empty,
  and a project schema beside it still records `0004` as its latest.
- The same from a schema stopped at `0006`, the v0.9.0 stamp: versions
  7 and 8 both apply, in order, and the audience is empty.
- Stamp `control_migrations` at version 99 and assert `OpenControl`
  returns `ErrSchemaTooNew`, the test the package already has, still
  passing with 0008 present.
- `Migrations(true)` lists `0008_organization_memory` after
  `0007_agent_principals`. `Migrations(false)` does not.
- Remember, replace, stale rev, tombstone, revive at the next rev,
  prune of the author's oldest tombstone at the cap, refusal when live
  rows fill the cap, secret refused and the text absent from the
  error, issue refused, idempotent retry returning the first id and
  rev.
- Two writes of one new key: one commits, the other conflicts or
  retries and then conflicts. Run the race with `-count=3`.
- Grant is idempotent; revoke of an absent project is `not_found`;
  grant of an archived project is refused; revoke after archive
  deletes the row.
- A write's timestamps come from the control clock. The test starts
  the clock before the write and moves it only forward.
- `Store.Remember` with scope `server` is `invalid` and leaves the
  project `memories` table unchanged.

The upgrade command's dump is the one v0.9.0 tests: a release whose
`ariesd migrations` lists a migration the schema has not run dumps
first. 0008 makes that list longer. The suite does not restore a
production dump; the dogfood server's `ariesd upgrade` is the first
real one, and the design does not claim a test for AppArmor enforcing
that dump.

### API, CLI, and MCP

- e2e, in-process daemon: a server admin grants project A and not B,
  sets and pins a memory. `recall --scope server` and `prime` from A
  return it, inside `prime`'s data fence. From B, recall is empty and
  `prime` has no server-scoped line. A second set of the same body
  reports unchanged.
- A protocol 11 client creates, remembers, and recalls in a project as
  before. It does not send the new ops, and the server still accepts
  it. A client speaking 12 against a server whose maximum is 11 is
  refused at the handshake with code `version`. `TestReleasedClients`
  gains the v0.9.1 client on protocol 11, accepted by a v0.10 server,
  and a protocol 10 client refused.
- CLI: `aries admin memory` from a project admin, from an agent
  principal, from a service principal, and from a person's agent
  session each fails with the code and the fix in §5. `--json` is one
  document.
- MCP: the tool list is unchanged. `recall`'s enum contains `server`;
  `remember` and `forget` do not. `TestTools` stays at or under 3,000
  estimated tokens. A raw `remember` of scope `server` is `forbidden`
  and the reworded fix does not tell the agent to run `aries admin`.
- Offline: the new writes are in the unqueued list `internal/outbox`
  tests hold to every op, and `internal/offline` tests hold the reads.
  Scope `server` recall is refused offline. A cached `prime` still
  renders.

### Permission tests

Table-driven over kind (`person`, `agent`, `service`, empty), role
(server admin, project admin, member, non-member), and session
(`cli`, an agent session, `ci`), against a real control store. Each
row asserts the code and that the refused write left no event. A
grant's event is asserted for the one row that succeeds, including
the actor's principal name, session, and the project id, and the
absence of the memory body on a grant event.

### Docs and the gate

The implementation pull request updates `docs/concepts.md`,
`docs/cli.md`, `docs/agents.md`, the limits table in `docs/server.md`,
and a short as-built pointer in design §6. `go test ./scripts/` holds
those links. This design pull request adds this file and the index
row only, and runs the same package.

Before that implementation pull request: the store and server tests
above with `-race`, `scripts/gate.sh --quick` for the packages
touched, and `-count=3` on the concurrent remember test. The full
gate, including the https e2e transport, stays with CI. The dogfood
upgrade, dump listed and read back, stays with the release operator.

## 8. Questions for the maintainer

1. **What `prime` shows.** Pinned organization memories only, for a
   project in the audience, inside the fence `prime` already draws,
   ordered before the project's pins. Unpinned rows are `recall`
   only. `start` stays project memories.
   *Recommended:* yes. The 1 December decision puts organization
   memory in `prime` for the audience; pinning is how an admin chooses
   the lines every session sees. The alternative, no organization text
   in `prime` until an injection test exists, matches the lesson rule
   and means v0.10.0 is `recall` only.

2. **Who may write.** A server admin, kind person, session `cli`.
   Project admins read and do not write. Agent and service principals
   do not write, session `cli` included. No new role in v0.10.0.
   *Recommended:* yes. E6's `policy` role can narrow this later
   without a new aggregate.

3. **Who may grant a project.** Server admins only. A project admin
   cannot put its own project in the audience.
   *Recommended:* yes, so one list decides which projects read the
   guidance, and a project is not surprised by its own admin. The
   alternative, a project admin opts its own project in and still
   cannot write, is a smaller step and splits the list.

4. **W5 in this release.** The scope key, the empty `settings` table,
   and `Floor` with its tests ship in v0.10.0. The server
   `workflow.set` and the `create` merge ship in v0.10.0 if they are
   ready, and otherwise in the next minor, with no further protocol
   bump.
   *Recommended:* ship the slice in v0.10.0. The floor is the reason
   the key exists in this release. Splitting is safe if the slice
   slips; the table is already there.

5. **The audience after upgrade.** Empty. No existing project is
   granted. The first `prime` matches the previous release until an
   admin grants.
   *Recommended:* yes. Granting every current project would show new
   text in `prime` on the morning of the upgrade, including on a
   server whose admin has not read it. The cost is that the feature
   looks idle until the grant.

6. **The MCP budget.** Add `server` to `recall`'s enum only. Keep the
   schema budget at 3,000. Do not add a tool.
   *Recommended:* yes. One enum value fits. A new tool, or a longer
   description, spends the budget decision 76 left for later tools.

7. **The lesson kind.** No `kind` column in 0008. L2f adds it, with
   provenance, when its own conditions hold. lessons.md's sentence
   that this design builds kind `lesson` is revised in that later
   change.
   *Recommended:* yes. An unused column freezes a taxonomy before the
   lesson tier is allowed into `prime`.

8. **Protocol 12, `ProtoMin` 11.** v0.8.0 and v0.9.x clients keep
   working. v0.7.0's protocol 10 is refused at the handshake, the same
   step each bump since v0.6.0 has taken.
   *Recommended:* yes. Keeping `ProtoMin` at 10 would carry a second
   previous protocol, which no bump since v0.5.0 has done.

9. **Pseudonyms and the first rows.** Store principal names as every
   control event does. Do not add a handle column here. Prefer the
   handle work (aries-k723g26u) in v0.10.0 before the first audience
   is granted, so the new events are born under it; ship organization
   memory anyway if the handle slips, because the writes are an
   admin's and the audience starts empty.
   *Recommended:* yes. Designing the handle is a separate document.

10. **Recall outside the audience.** An empty result, exit 0, for a
    member. `forbidden` would tell that project that guidance exists
    and that it was excluded.
    *Recommended:* empty. Server admins still read the rows, so the
    admin's CLI is how the set is inspected.
