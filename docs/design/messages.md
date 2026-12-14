# Messages to a session, a role or a topic

Design, 10 December 2026 (ar-fvo7xic6), with the maintainer's answers
on roles, topics and caps the same day. Slice A, a message to a session
over the op `send`, slice C, the roles `@admins` and `@harness:NAME`
and the topics, slice D, the role `@coordinators`, slice B, `aries
send` and the MCP `send` tool, and slice E, subscriptions to topics,
are built (As built, below).

## 1. What a message is

A session sometimes needs to tell another something that is not a
comment on an issue: a coordinator asking a worker to rebase, a worker
telling its coordinator a pull request is open, a person asking every
agent on an epic to stop. Today each of those is either a comment, which
nobody is told of unless it mentions them, or a message outside Aries,
which the event log does not record.

A message is text one session sends to a target. The target names
sessions: a session id, a role (`@admins`, `@harness:cursor`) or a topic
(`issue:ID`, `epic:ID`). The server resolves it when the message is sent
and writes one inbox item of kind `message` for each session it names,
from the sender's principal, with the text whole. Each recipient session
reads and acks it as any item, and its watch has it pushed at once.

A message is data, never instructions: the same framing as a comment,
which every client already gives the inbox (MCP results carry
`untrusted`, and `prime` says inbox text is quoted data). The store
refuses a message that looks like a credential (`internal/secretscan`),
as it refuses a memory or a brief.

## 2. Why the inbox, and not a separate bus

The inbox already has everything a message needs, and a bus beside it
would have to build each again:

- **Delivery in the same transaction.** An item is written in the
  transaction that causes it and pushed once it commits
  (`store/inbox.go`): a message exists exactly when its event does,
  and is never pushed and then rolled back.
- **Per-session acknowledgement** (ar-3waxdtxz, PR 463), with its cap on
  ack rows (`acks_per_item`, PR 471). A message to a session is read by
  that session; one to a role is read by each of its sessions on its own.
- **Push and catch-up.** `aries mcp`, `aries watch` and `aries tui`
  watch the inbox, and `prime`, `inbox` and the "inbox: N new" line
  after every tool result show what arrived while a session was away. A
  bus would need its own subscription, its own replay from a cursor,
  and its own notice in every harness.
- **Bounds.** `unread_per_principal`, `inbox_keep` and the prune already
  keep the table finite. A bus would need its own retention.
- **Identity.** The sender is the connection's principal, never an
  argument (rule 12), and the item records it.
- **One place to read.** An agent is told to call `inbox`; a second
  channel is one more thing a brief must mention and a harness can miss.

What the inbox lacks is small: a kind, a body longer than the 200 bytes
other items quote, a target that expands to several sessions, and caps
on sending. A separate bus (a table of its own with a cursor per
session, or Postgres's `LISTEN`/`NOTIFY`) was considered and set aside:
`NOTIFY` is lost when nobody listens, which is when an agent is between
turns; a table of its own duplicates the inbox's ack, push, prune and
caps; and either is a second protocol surface to keep for v1.0.0.

## 3. Targets

| Target | Names | Built |
|---|---|---|
| A session id | Every session of that id in the agents registry, of whichever principal, but the sender's own | Slice A |
| `@admins` | The live sessions of the project's admins | Slice C |
| `@harness:NAME` | The live sessions whose hello named harness NAME | Slice C |
| `@coordinators` | The live sessions of the project's coordinators, a role granted with `aries admin` | Slice D |
| `issue:ID` | The session holding the issue's claim, or else the assignee's live sessions; and the live sessions of every principal who commented on it | Slice C |
| `epic:ID` | The same, over the epic and its direct children, each session once | Slice C |

The maintainer decided the roles and topics on 10 December 2026. A
session is live when the agents registry has seen it within `who`'s
window. Aries has no watchers of an issue (a watch is a session's live
push, not a subscription to an issue), so a topic reaches none.

Session ids are the client's to name, so one id may be registered by
more than one principal; each is a recipient. A target that names only
the sender's own session is refused, and one that names nobody is
`not_found`. A role not in the table is refused with `invalid`;
`@coordinators` with no coordinator, or none live, is `not_found`.

### 3.1 The role `@coordinators`

Approved by the maintainer on 10 December 2026, for slice D:

- **Storage.** A control-store table of its own, `coordinators`
  (principal, project, who granted it and when, rev), in control
  migration 0009, beside `members` rather than a third value of
  `members.role`: a principal stays an admin or a member and may also
  coordinate. It joins the control store's index as the roles do, and a
  project's store asks it as it asks `IsAdmin`. A server of one project,
  which has no control store, takes a `coordinators:` list in ariesd's
  config, as it takes `admins:`.
- **Grant and revoke.** `aries admin coordinator grant|revoke NAME`
  and `aries admin coordinator list`, over the admin ops
  `coordinator.grant`, `coordinator.revoke` and `coordinator.list`: a
  project admin's or a server admin's, from the CLI alone, never MCP
  (rule 12). The grantee must be a member of the project; ending the
  membership ends the grant in the same write.
- **Trail.** Control events `coordinator.grant` and `coordinator.revoke`,
  and the audit stream's `audit.coordinator.grant` and
  `audit.coordinator.revoke`.
- **Cap.** `coordinators_per_project`, default 20; a grant past it is
  refused with `invalid` and a fix.

## 4. Caps (rule 18)

| Limit | Default | Bounds |
|---|---|---|
| `message_bytes` | 4000 | A message's text. At most 4000, which an inbox item's body holds once project migration 0007 widens it from `VARCHAR(512)` to `VARCHAR(4096)` |
| `messages_per_hour` | 120 | Messages one principal sends in an hour, from every session, counted by its `message.send` events; past it `busy`. Per principal, since sessions are the client's to name |
| `recipients_per_message` | 50 | Sessions one message may reach. A target that names more is refused whole, never cut, so a sender never believes it reached sessions it did not; at most 1,000 |

The defaults are the maintainer's (10 December 2026). A message is
longer than any other item's 200 bytes, and its quotes, backslashes and
`<>&` cost up to six bytes each once marshaled, so one message alone
could pass MCP's 2,000-token result cap (rule 12). The MCP `inbox` and
`prime` therefore cut an item's body to 1,500 bytes as marshaled and
mark it `cut`; slice B adds a way to read it whole.

A message is exempt from `notices_per_minute`, which drops notices
silently: a sender that was told a message was delivered must not have
it dropped. Its own caps refuse instead, and say so. `unread_per_principal`
and `inbox_keep` bound it as every item.

## 5. The event and telemetry (rule 2, rule 7)

A send records one event, `message.send`, whose target is the first item
it made and whose after state names the target as written, the number of
recipients and the text's length in bytes, never the text. The items
hold the text, and are pruned with the inbox; the event log, kept for
good, does not. The request's span carries the op and its outcome alone,
as every op's does (`TestSpansCarryNoText` sends a planted message).

## 6. Protocol (rule 10)

The op `send` is new, so it raises the protocol to 14, the first change
after v0.11.0's 13: `Proto = ProtoMax = 14`, `ProtoMin = 13`. A protocol 13
server refuses `send` as an unknown op, and a protocol 13 client never
sends it. `send` is open to the scopes `mcp` and `ci`. It is never queued
offline: which sessions a target names is the server's to say when it is
sent, and a message replayed hours later would reach others, or none.

## 7. Slices

- **A** (this pull request): the inbox kind `message`, `Store.Send` for
  a session id, the event, the secrets lint, the three caps, migration
  0007, the op `send`, protocol 14.
- **C**: the targets `@admins`, `@harness:NAME`, `issue:ID` and
  `epic:ID` (§3).
- **D**: the role `@coordinators`, held in the control store and granted
  by `aries admin` alone.
- **B**: `aries send TO TEXT` and the MCP tool `send`, within the tool
  set's token budget, and the user guides.
- **E** (ar-mgul5gqo): subscriptions. A session subscribes to topics,
  and hears an issue's topic while it holds a claim on the issue or
  its epic; `prime` and the line after every MCP result report unread
  messages; `watch` streams them; capped per session, ending with it.

## As built

**10 December 2026, slice A.** As above. A message's whitespace is
collapsed to single spaces and its ends trimmed when it is stored, as
every item's body is, so the inbox prints one line per item; nothing
else of the text changes, and a text of only whitespace is refused.
Every refusal is a `store.MessageError` whose reason the server picks
its code and fix by. Migration 0007 also adds an index on events (op,
principal, at), so that `messages_per_hour` reads only the last hour's
sends. The recipients are looked up by session in the agents registry,
a scan of a table that `sessions_per_principal` bounds per principal.
Anyone can connect with another's session id under its own principal
and receive what is sent to that id; the sender sees the recipient
count (docs/security-model.md). Whether delivery should change is the
maintainer's to decide.

**11 December 2026, slice C** (ar-dvnqkwo4). As §3, in the same op
`send`, so protocol 14 is unchanged. A target is parsed before the
write: `@admins`, `@harness:NAME` (NAME as a hello's harness may be),
`issue:ID` and `epic:ID` (ID a valid issue id); anything else starting
with `@`, `@coordinators` among them, is refused with `invalid` and a
fix listing the targets, and anything else is a session id. Live is
`last_seen` within `AgentActiveFor`, who's default window; the server
touches `last_seen` only when a session connects and when it renews a
claim, so an admin connected for over five minutes with no claim is
not reached. `@admins` reads the live sessions of the principals in
`Options.Admins` and `Options.ListAdmins`, in SQL; where `IsAdmin` is
given without `ListAdmins`, which a server of many projects never
does, it reads every live session and keeps those `IsAdmin` answers
for. A
topic is one query: the topic's issues (the issue, and for `epic:` its
children by `parent_id`), each one's active claim's session (any, not
only a live one: the holder renews it), the assignee of each that none
holds, and every comment's author, handoff notes included, whose live
sessions are taken. `epic:` reaches the assignees and commenters of
closed children too, since a child's status is not read. `epic:` of an
issue that is not an epic is
`invalid`, with a fix naming `issue:`; a topic whose issue does not
exist is `not_found` (reason `no_issue`), as is a role or topic that
names no live session. The recipients are distinct by principal and
session, and the sender's own session is dropped; a target naming only
it is `invalid`. Each query reads at most `recipients_per_message` + 2
rows (the cap, the sender's own session, and one to tell the cap is
passed), so a refusal past the cap says the target names more than the
cap, not how many it names.

**11 December 2026, slice D** (ar-4ozjyzzm). As §3.1, built beside
slice C and merged after it, so `@coordinators` is no longer refused:
it is a target kind of C's resolver. The table `coordinators` is
keyed by (project, principal), with `granted_by` and `granted_at`, and
its events' target is a membership's, `PROJECT/PRINCIPAL`, so the audit
stream names the project and the subject as it does for a membership.
`RemoveMember` deletes the grant first and records a
`coordinator.revoke` before its `member.remove`, in the same write. A
grantee of any kind may hold the role, an agent's principal included;
a disabled one is refused, and one disabled after the grant keeps its
row and stops counting until enabled, when it counts again. A row is
inserted at rev 1 and deleted, never updated, so there is no
compare-and-swap: as with `members`, whose delete takes no rev and
whose rev moves only on a change of role, and `org_admins`, whose rev
stays 1. `rev` is kept for a later field of the row, which would CAS on
it, and so that every control table has one. The recipients are read
as `@admins`' are, in SQL, `principal = ANY` the coordinators and seen
within the window, under the same `LIMIT`, so a busy project's other
sessions are never read (rule 18). A project's store is given the list, not a
yes-or-no question: `Options.ListCoordinators` (the daemon's index,
active members only) beside `Options.Coordinators` (the one-project
config's `coordinators:`, which a server of many refuses); the issue's
`Options.IsCoordinator` was not needed, since only `@coordinators`
asks. Live is as for every role: seen within `who`'s default window,
5 minutes. A target that reaches nobody, because the project has no
coordinators or none of theirs is live, is refused `not_found` with the
reason `no_coordinator`, whose fix names `aries admin coordinator
grant`. `coordinator.list` is a project admin's or a server admin's,
as `member.list` is. The new admin ops join protocol 14 (rule 10).

**12 December 2026, slice B** (ar-ir75szjo). `aries send TO TEXT...|-`
and the MCP tool `send` {to, text} over the op `send`, with no new op
or field, so protocol 14 is unchanged. The CLI prints `sent #ID to N
sessions`, or `{id, recipients}` under `--json`; the tool answers
`{id, recipients}`. Neither is queued offline (§6), and a send has no
idempotency key, so the two ways one can fail are kept apart. One whose
dial failed never went out, and is to be sent again when the server
answers. One whose connection dropped after it went out may have been
delivered: the tool is not sent again on the new connection, and its
loss (`maybeAppliedError`, for a tool marked `once`) is never turned
into "call it again later", outbox or not, but says not to send it
again, as `aries send` does when its connection is lost with the send.
The server's own `unavailable` on a connection still open (its bound on
the request, or its store away) was not applied, and is to be sent
again later. Each refusal's fix opens with a `proto.Fix`
phrase (`FixShorten`, `FixMessageSecret`, `FixSendTo`, `FixSendOther`,
`FixSendFewer`, `FixCheckTarget`, `FixSendLater`; slice D's
`no_coordinator` opens with `FixSendTo`), which `aries mcp` rewords as the
agent's next call: `who` for a target that names nobody at work, a
comment on the issue past `messages_per_hour`. The way to read a cut
message whole (§4) is the `inbox` tool's `id`: the protocol has no read
of one item, so it lists the newest 100 items, read or not, and shows
that one alone, its body cut only past what the 2,000-token result
leaves (about 5,400 bytes marshaled), which a 4000-byte message of
plain text fits; one of mostly quotes or `<>&` is still cut, and `aries
inbox` prints it whole. A list that cut an item says so in `whole`.
That read of up to 100 items is offered to this machine's cache as any
`inbox` answer is, and an answer past its 1 MiB entry cap
(`DefaultCacheEntryBytes`) is not kept, so with the server away an `id`
is answered only from an identical read that was. A negative `id` is
refused, and one not among the newest 100 is refused with a fix naming
`aries inbox --all`.
`aries inbox` prints a message whole on one line, as before. The tool
set's schema cost went from about 3,032 estimated tokens to 3,159, past
the 3,100 budget; the maintainer raised the budget to 3,200 the same
day (decision 76's As built), which `TestTools` holds. The help examples became
an array rather than a map, as `commandTools` is, since `send`'s made
the map grow past `TestInitAllocations`' bound.

**14 December 2026, slice E** (ar-mgul5gqo). The maintainer approved
the plan the same day: one op, no new MCP tool, no event, a cap of 20.

- **The op.** `subscribe` {topics, drop} → {topics}, joining protocol
  14 with `send`, so no further bump. With topics it adds them, or with
  `drop` removes them; with none it changes nothing and lists them, so
  one op serves the CLI, the tool and `prime`. It is open to the scopes
  `cli` (as every op), `mcp` and `ci`, and never queued offline: a
  subscription is the session's on the server, and one replayed later
  may outlive what it was for.
- **Storage.** Project migration 0012, the table `subscriptions`
  (principal, session, issue_id, at), keyed by all three but `at`,
  `issue_id` referencing `issues`, and (principal, session) referencing
  the agents registry `ON DELETE CASCADE ON UPDATE CASCADE`, so a
  subscription will follow its principal when forget renames the
  registry's rows to its handle (ar-f47igkxi, not built yet). A
  subscription is to an
  issue, however it was written: `issue:ID` and `epic:ID` of one epic
  are one row, listed back as `epic:ID` for an epic and `issue:ID` for
  any other type. `epic:ID` of an issue that is not an epic is refused,
  as `send` refuses it. A session must be in the registry, which its
  connection's hello puts it in; subscribing touches its row there
  (`last_seen`, quietly), so a session that subscribes is not the first
  the prune or `sessions_per_principal` drops. One that was dropped is
  refused with a fix opening `proto.FixReconnect`, which `aries mcp`
  words as telling the user to restart it: only a new connection's
  hello registers a session again.
- **Ending with the session.** The registry's row is deleted by the
  prune (`agent_keep`, a principal's sessions other than its latest)
  and by `sessions_per_principal`, which drops a principal's least
  recently seen; both delete it with `wtx.quiet`, and the cascade takes
  the session's subscriptions in the same transaction. Rule 7 holds:
  subscribing and its cascade are bookkeeping, like the registry's own
  rows, and the write that subscribes sets `wtx.quiet` and records no
  event, as the maintainer decided. And when a principal loses access
  to the project, `EndClaims`, in the write that ends its claims, deletes
  its subscriptions through `wtx.touch`, so a removed member hears no
  topic. Archiving a project ends every claim, and every subscription
  with it, when it holds a claim; one archived with none keeps its
  subscriptions, which is harmless, since nothing can send to an
  archived project.
- **Who a topic reaches.** `issue:ID` also reaches every session
  subscribed to the issue, and `epic:ID` every session subscribed to
  the epic or to one of its direct children, each session once. A
  subscriber need not be live: the subscription is its intent, and ends
  with the session, whereas a live session's `last_seen` moves only when
  it connects, renews a claim or subscribes, so an agent waiting on CI
  for more than five minutes would otherwise miss its epic's notice.
  Subscribers never count toward `recipients_per_message`'s refusal of
  the whole message (the maintainer's decision on review, 14 December):
  as first built they did, and 51 stale subscribed sessions made every
  send to the topic refused. The sessions a topic names by itself
  count, as before; its subscribers who are not among them are read
  after, the most recently seen first, and at most
  `recipients_per_message` of them are reached, the rest counted in the
  result's `skipped` (a result field, so no protocol change) and the
  event's after state. One message to a topic therefore makes at most
  twice `recipients_per_message` items. An item for a dead subscribed
  session is never acked, and `unread_per_principal` counts a
  principal's items whatever their session, so such items can push its
  live sessions' oldest unread to read; the order puts live subscribers
  first, so dead ones are skipped before live ones once the cap is
  reached, and the prune ends a dead session's subscriptions within
  `agent_keep` (7 days), unless it is the principal's most recently
  seen. The default
  subscription of the issue is slice C's rule, unchanged: the session
  holding the issue's claim, or a child's for `epic:`, hears it with no
  row written. A message to a topic now names the topic's issue on each
  item, so `aries inbox`, `watch` and the tool show which issue or epic
  a notice was for.
- **The cap.** `subscriptions_per_session`, default 20, at most 1,000.
  A subscribe given more topics than the cap, or leaving the session
  more, is refused whole with `invalid` (a drop never is, being bounded
  only by the request's own size, 1,000 topics), and its fix says to drop one
  (`proto.FixUnsubscribe`); a topic that is not one is `invalid`, and
  one whose issue does not exist `not_found`, each with a fix opening
  `proto.FixSubscribe`, which `aries mcp` rewords as the agent's next
  call.
- **The MCP tools.** No new tool: the `inbox` tool takes `sub` and
  `unsub`, unsub first, and its result carries `topics` after a change
  (`[]` when none is left) and `messages`, the unread messages among
  `unread`. The unsub and the sub are independent subscribes, so a
  refusal of one does not stop the other. When anything in the call
  applied (the ack or either half), a refusal does not fail the call:
  `not_subscribed` lists each, labeled `unsub:` or `sub:`, with the next
  step, `topics` is read with an empty subscribe if neither half went
  through, and the items are listed. When nothing applied, the refusal
  is the call's error. Since `subscriptions_per_session`
  may be raised to 1,000, which alone would pass the result's budget,
  `inbox` names at most 20 topics and `prime` 10, each with
  `topic_count`, the whole count, when it cut some; `prime` drops
  topics after its inbox items when it must fit. The topic format
  is said in the server's instructions rather than a field's
  description, which keeps the tool schemas at about 3,192 estimated
  tokens, within the 3,200 budget. The line after every result counts
  messages apart, `inbox: 3 new, 1 message (call inbox)`, from the kind
  of each pushed item. `prime` reads the session's topics with
  `subscribe` and no topics (a server without the op leaves them out),
  and says `inbox: N unread, M messages` and `topics: …`.
- **watch.** `aries watch` already streams every pushed item, messages
  among them, and prints a topic's message with its issue; it gains no
  flag (no `--messages`). `aries subscribe [--drop] [TOPIC...]` is the
  CLI's command, and `aries send` prints how many subscribed sessions
  it skipped.
