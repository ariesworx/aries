# v1.0 exit criteria

3 December 2026. The maintainer answered the open questions the same
day. Those answers are recorded in the criteria, the sequence, and
the out-of-scope list. This file is not a numbered decision in
[§14](aries.md#14-decisions). [Decision 103](aries.md#14-decisions)
(9 December 2026) records D1: archive and whole-project export in
v0.11.0, and deletion later, before v1.0.0.

[Decision 93](aries.md#14-decisions) holds v1.0.0, the production
release, as long as possible. Until then every release is a minor
version, and a security fix is a patch of the newest one. The
[README](../../README.md) and [SECURITY.md](../../SECURITY.md) say
Aries is not ready for production use. This is the list of what lets
that sentence go.

Read on `main` at `1b91970`, the merge of
[pull request 391](https://github.com/ariesworx/aries/pull/391).
v0.10.0 is the current tag. The
[v0.11.0 notes](../releases/v0.11.0.md) are unreleased. A planning
survey dated 2 December 2026 was read for the first draft and is not
part of the repository. `docs/design` has no `production-review.md`.
The [v0.9.1 notes](../releases/v0.9.1.md#removals) say the public
repository no longer holds the production review. This document does
not recover it.

A criterion is something that can be checked: a test, a recorded run,
a measured result, or a sentence in a named document. **Must** is
decided scope, or a gap that leaves "production" untrue. **Should**
is recommended. **Done** means it is already true. **Partly built**
means the mechanism or the rule exists and the check does not. **Not
built** means neither does.

The tag is v1.0.0 only when every Must is done. Cutting a minor along
the way does not flip the status line.

With these answers the list is 26 Must (9 done, 7 partly built, 10
not built) and 6 Should (2 partly built, 4 not built).

## Recorded by the maintainer, 3 December 2026

- The dogfood server is a GCP virtual machine and runs v0.10.0.
- Its upgrade dump has been taken. Reading that dump back is D3,
  during the 30 days of U5.
- `aries admin memory grant aries` has been run.
- The agent principal `navigator` signs in with its own key over
  HTTPS. The v0.11.0 notes are where that sign-in is written down.
- Secret scanning, push protection, validity checks, and Dependabot
  security updates are on for this repository. Dependabot alerts were
  already on.

## Identity and privacy

**I1. Organization memory.** Must. Done.

Guidance written once, in the control store, and read by the projects
an org admin or a server admin names. v0.10.0 ships it: control
migration 0008, the `org-admin` role, the audience, the read-only
`org` tool, and pinned notes in `prime` for a granted project
([v0.10.0](../releases/v0.10.0.md),
[organization-memory.md](organization-memory.md)). Decision 93 pulled
it forward. The dogfood grant has been run (above). The dump is D2.
Organization memory on a server confined by AppArmor is still the
line in v0.10.0's
[Not verified](../releases/v0.10.0.md#not-verified), and D4 carries it.

**I2. The server workflow floor (W5).** Must. Done.

A project may add to the server workflow and may not loosen a
required line. A new issue is created under the floor. v0.10.0 ships
`aries admin workflow set FILE --server` and the merge at create
([v0.10.0](../releases/v0.10.0.md#the-server-workflow-floor),
decision 95, [aries.md §21](aries.md#21-a-projects-workflow-the-flow-aries-enforces)).
An issue created before the floor was set is unchanged.

**I3. A handle in the logs ariesd writes.** Must. Done.

The stderr log and the audit stream name a principal `p_` and 16 hex
digits, an HMAC-SHA-256 under `telemetry: principals_key:`, and a
session `s_`. Spans and exported log records already used that
stand-in. `aries admin principal whois` resolves a handle for a
server admin and returns the display name. With no key the field is
`unavailable` and the name is not written
([v0.11.0 notes](../releases/v0.11.0.md),
[§15.6, As built](aries.md#156-identity-beyond-one-key-at-a-time-investigation-12-oct-2026),
[§16.4](aries.md#164-what-is-measured), decision 97, pull request 391).
There is no protocol change and no migration. The v0.10.0 tag does
not have it. Two leftovers are filed and are not part of this
criterion: a trust rule's name stays on an audit target
([#395](https://github.com/ariesworx/aries/issues/395); fixed for
v0.12.0 by `ar-xf5egwfn`, which writes the rule's stand-in, `t_`, on
the target and in `signin.granted`'s `trust_rule`), and a name
evicted from the journal's 256-name cache can reappear in later free
text
([#397](https://github.com/ariesworx/aries/issues/397); fixed for
v0.12.0 by `ar-jz4qf6iw`: with `control_schema` the journal scrubs
every principal the control store knows, and keeps 5,000 names seen
as fields, not 256). Machine names are I4.

**I4. Handles in the event log, and machine names.** Must. Built for
v0.12.0, not v0.11.0, after D1 (`ar-dbg3klgz`, three pull requests;
[§15.6, As built: handles and machines](aries.md#156-identity-beyond-one-key-at-a-time-investigation-12-oct-2026),
[v0.12.0 notes](../releases/v0.12.0.md#handles-and-machines)).

Decision 97: an opaque handle in every log before v1.0.0
([enterprise review, question 10](enterprise-review.md#open-questions-for-the-maintainer)).
The project's event log still holds principal names. The maintainer
decided that the migration rewrites names already stored to handles,
and that machine names are part of the same work.
`record_machine` is the setting §17.7 names for what an event stores
as the client's machine
([§17.7](aries.md#177-hiding-who-a-person-is)). Filed as
[#392](https://github.com/ariesworx/aries/issues/392) and
[#394](https://github.com/ariesworx/aries/issues/394). §17.12
question 13 had recommended not erasing history now
([§17.12](aries.md#1712-decisions-for-the-maintainer)). The rewrite
is the decision. On 3 December 2026 the maintainer decided it lands
in v0.11.0, after D1.

How we know: a migration that leaves a stored principal as a handle,
including a row written before it, with a test of both; `record_machine`
decides what the event stores for the machine; the v0.11.0 notes say
so, and say D1 landed first.

**I5. A release promises keys alone.** Must. Done.

v1.0.0 authenticates by keys: the HTTPS key proof, or SSH when an
operator turns it on. Sign-in at an identity provider and service
principals by workload token stay on `main`, off unless configured,
and are not part of what a release promises (decision 91). The README
status block and every release's supported-platforms table say so.
The criterion fails if the v1.0.0 notes promise a real provider.

**I6. An agent principal with a key of its own, on a server of many
projects.** Must. Done.

v0.9.1 refuses a human gate by the principal's kind, which the server
reads, and adds the kind `agent`
([v0.9.1](../releases/v0.9.1.md#read-first)). On the dogfood server,
`navigator` signs in with its own key over HTTPS (recorded above).
The v0.11.0 notes are where that sign-in is written down. An agent
that uses a person's key is still that person.

**I7. The `names` read of §17.7.** Should. Not built.

[§17.7](aries.md#177-hiding-who-a-person-is) describes a `names` read:
up to 200 names, the display names the caller may see, so a member's
`who` and `list` can show a display name beside a handle. whois
covers a server admin (I3). A member-facing read is a new operation
(pull request 391, [identity.md](identity.md) slice N1). Filed as
[#393](https://github.com/ariesworx/aries/issues/393). It is not
required for the tag.

How we know: the op, a test of who may see a display name, and the
protocol bump rule 10 requires for a new op.

## Data lifecycle and operations

**D1. Archive a project, export a whole project, and delete one
behind safeguards.** Must. Partly built: the read-only archive and
the export landed in v0.12.0, not v0.11.0 (11 December 2026, decision
103's As built); delete is not built.

Amended 9 December 2026 by [decision 103](aries.md#14-decisions)
(ar-z7ik3wum). v0.11.0 ships archive and a whole-project export, not
delete. Delete comes in a later minor, before v1.0.0.

Archive already stops a project and keeps the schema, but serves it to
no one ([docs/server.md](../server.md#managing-access)). In v0.11.0 an
archived project is read-only: its members and server admins can read
and export it, and every write, every `start` and every outbox replay
is refused, with a fix that names `aries admin project activate
PROJECT`. `aries admin project list` leaves it out unless `--all`.
Activate restores it fully. Archive and activate stay with server
admins, and each is in the control store's event log. `ariesd
upgrade` migrates archived schemas with active ones, so I4's rewrite
reaches them too. The export is one project's whole schema, active or
archived, taken by `ariesd` on the server as `ariesd upgrade` takes
its dump. `export-bd` is the bd JSONL export. It is not this.

Delete, which drops the schema and the project's row, needs all five
of decision 103's safeguards: a fresh export; the project archived
through a cooling-off period; the operator typing the project's name;
a second server admin's approval; and the purge as a separate step,
which the server logs. §17.7's ordering of delete before any rewrite
of history no longer holds: I4 follows the v0.11.0 work, not delete.

How we know: for v0.11.0, decision 103 in §14; an archived project
that serves reads and export and refuses writes, `start` and outbox
replays with the fix; a list that hides it without `--all`; an
activate that restores it; an export of one project's schema, active
or archived; a test of each. The guide's "not built yet" sentence is
replaced by the commands. The v0.11.0 notes list them, and I4's notes
say this landed first. Before v1.0.0, a delete command with each of
the five safeguards and a test of each, named in that release's
notes.

**D2. `ariesd upgrade` takes a real dump, and the dump is read back.**
Must. Partly built.

v0.9.0 shipped the dump and its tests. The dogfood server's upgrade
dump has been taken (recorded above). The read-back is D3, during
U5. v0.10.0's notes still say the real run was not verified at the
tag ([Not verified](../releases/v0.10.0.md#not-verified)). The grant
those notes also list has been run (I1).

How we know: the v0.11.0 or v1.0.0 notes name the server and the
dump, and D3's note says the dump was read back. A confined server is
D4, not this criterion.

**D3. Restore an upgrade dump into a fresh server.** Must. Partly
built.

[docs/server.md, Restore](../server.md#restore) records a restore on
15 October 2026: Ubuntu 24.04 in a container, two projects, the whole
database and one schema, and the same in the Docker test server. Not
run there: a restore on a new machine, and one on a confined server.
No note yet records a restore of the dump `ariesd upgrade` took. That
drill happens during the 30 days of U5.

How we know: a note of one restore of that dump into a server that
did not make it, dated inside U5's window, and what was checked
(`ariesd status`, a project listing, a read of an issue that was in
the dump).

**D4. Lines the current docs still call not run.** Must. Not built.

The v1.0.0 notes dispose of each line a current guide, the README, or
the latest release notes still state. A disposal is a recorded run
(date and where) or a sentence that the line stays unverified and is
accepted for the production release. Before the tag, one sweep walks
every "Not verified" bullet from v0.5.0 through the last minor and
confirms each was closed by a later note, is in the table, or no
longer applies. A gap the sweep finds is added to the table.

Lines another criterion already covers are disposed there: the dump
and its read-back (D2, D3), the agent sign-in (I6), Windows (D5),
live trials (U6).

| Line | Disposition |
|---|---|
| Outbox and cache on Windows | D5. The v1.0.0 notes state an online client, with no offline mode and no `aries dispatch` |
| A real network partition, rather than the soak's cut connections | Open. [Roadmap stage 5](../roadmap.md#stages). The partition soak has passed. That soak cuts dials |
| A cloud provider's own image | Done. The dogfood server is a GCP virtual machine (recorded above). [Roadmap stage 3a](../roadmap.md#stages) says so |
| AppArmor enforced across a cold boot | Open. [v0.5.0](../releases/v0.5.0.md#not-verified). p5-machine loads the profiles in enforce mode on GitHub runners ([v0.9.0](../releases/v0.9.0.md#what-the-release-candidate-ran)). No note of a reboot was found |
| Organization memory while AppArmor confines the server | Open. [v0.10.0, Not verified](../releases/v0.10.0.md#not-verified). The grant has been run |
| A managed Postgres | Open. [server.md](../server.md#managed-services) |
| A standby's failover | Open. [server.md](../server.md#standby-and-failover): a restart of Postgres was run; a failover was not |
| Observability against a hosted backend or real traffic | Open. [Roadmap stage 3b](../roadmap.md#stages) |
| The sweep and recorded briefs against live trials | Out of 1.0 (U6). [v0.9.0, Not verified](../releases/v0.9.0.md#not-verified), `aries-5dax5unw` |
| A migration on a server with many or large projects | Open. [v0.8.0, Not verified](../releases/v0.8.0.md#not-verified) |
| The v0.9.1 installer fixes on a server an older installer set up | Open. [v0.9.1, Not verified](../releases/v0.9.1.md#not-verified) |
| Encrypting a dump, and point-in-time recovery | Open. [server.md](../server.md#encrypt-a-dump-before-it-leaves), [Point-in-time recovery](../server.md#point-in-time-recovery) |

Already closed, so the sweep does not reopen them: ACME against
Let's Encrypt, in
[v0.8.0](../releases/v0.8.0.md#what-the-release-candidate-ran); the
security review's findings other than L-5, in the v0.6.0 and v0.7.0
notes; the eight soaks, in
[v0.9.0](../releases/v0.9.0.md#what-the-release-candidate-ran). L-5
is S4.

How we know: the v1.0.0 notes dispose of each line in the table, by a
recorded run (date and where) or by a sentence that the line stays
unverified and is accepted for the production release. Before the
tag, one sweep of every "Not verified" bullet from v0.5.0 through the
last minor confirms each was closed by a later note, is in the table,
or no longer applies. A gap that sweep finds is added to the table
and disposed the same way.

**D5. Windows is an online client.** Must. Not built.

`aries` is built for Windows. The outbox and the cache have not run
there. `aries dispatch` runs on macOS and Linux
([v0.9.0](../releases/v0.9.0.md#supported-platforms)).

How we know: the v1.0.0 notes state that Windows is an online client,
without offline mode and without `aries dispatch`. D4's Windows row
points here.

**D6. The outbox and cache tests run on Windows in CI.** Should. Not
built.

How we know: a `windows-latest` job runs the outbox and cache tests.
D5 does not wait on this job.

## Protocol and compatibility

**P1. Names ariesd reports stay put.** Must. Done.

From v0.5.0 on, an instrument, a span, a log event and a field keep
their names, and a value keeps its meaning. Additions are allowed.
`TestNamesKept` holds the tree to the golden files.
[docs/server.md](../server.md#names-that-are-kept), decision 88, and
decision 93, which starts the promise at v0.5.0.

**P2. The v1.0.0 notes state the protocol range and the 1.x rule.**
Should. Partly built.

The rule is written. From v0.5.0 every new op or new argument field
raises `Proto` and `ProtoMax` and keeps `ProtoMin` at the previous
version (AGENTS.md rule 10, decision 93). New result fields need no
bump. v0.10.0 speaks protocol 12 and accepts 11. Pull request 391
does not change the protocol. The surface review's question 5, settle
at one version spoken alone, is history: decision 93 replaced it.

What is not written is one place that says which numbers v1.0.0
speaks, that a 1.x release keeps the previous protocol, and that the
names in P1 stay kept. A new op in v0.11.0 joins protocol 13, which
`start`'s `force` already raised. D1's archive and export add no op or
field (decision 103). Delete's ops raise the protocol of the later
minor that carries them, and I7 would raise it in whichever later
minor takes it.

How we know: that section in the v1.0.0 notes, with the three numbers.

**P3. A second pass over the public surface.** Must. Not built.

[surface-review.md](surface-review.md) is 15 October 2026, protocol 8.
The protocol is 12. Briefs, prices by tier, `control invite`,
organization memory and the floor have landed since. Decision 88
accepted that review's fifteen recommendations.

How we know: a dated review, done before the final release candidate
that starts U5. It covers commands, flags, settings, `limits:`, MCP
tools, documents that may gain fields and may not lose them, and the
ariesd interfaces Sextant reads (O3).

## Security and supply chain

**S1. The v0.9.1 fixes are in the release a server runs.** Must. Done.

v0.9.1, pull requests 374, 375, 377, 379 and 380: a human gate is
decided by the principal's kind; `install-server.sh` does not run a
file `aries` can replace, as root; a workload provider's failure is
logged on one line, which closes CodeQL's `go/log-injection` alert 4
([v0.9.1](../releases/v0.9.1.md), [CHANGELOG](../../CHANGELOG.md)).
The dogfood server runs v0.10.0, which is after that patch.
`govulncheck ./...` finds nothing, as the v0.9.0 and v0.9.1 notes say.

**S2. The weekly `vuln` workflow is green after that fix.** Must.
Partly built.

[`.github/workflows/vuln.yml`](../../.github/workflows/vuln.yml) runs
Mondays at 06:00 UTC. The last completed scheduled run is
[46481857727](https://github.com/ariesworx/aries/actions/runs/46481857727),
30 November 2026, conclusion failure. No later run is recorded. The
v0.9.0 notes say Go 1.27.4 fixes advisory GO-2026-6859 and that
`govulncheck` is clean on that candidate. The next Monday is
7 December 2026.

How we know: a completed `vuln` run on `main` after that fix, with
conclusion success.

**S3. What v0.6.0 through the handle work added is reviewed, or named.**
Should. Partly built.

[security-review-v1.md](security-review-v1.md) covers the v0.5.0 HTTPS
listener and key proof. Its
[Not reviewed](security-review-v1.md#not-reviewed) list sends sign-in,
tokens, DPoP and the workload exchange to 1.x. [SECURITY.md](../../SECURITY.md#scope)
already says a report about sign-in, service principals, the
dispatcher, the guard or the outcome record may be handled as
hardening. It does not mention organization memory, the workflow
floor, briefs, `control invite`, or the journal handles.

How we know: either a review of those additions, with dispositions, or
a list in SECURITY.md and the v1.0.0 notes of what stays outside the
reviewed surface. L-5 is S4. U6 names what stays experimental.

**S4. A rate on new HTTPS connections and TLS handshakes from one
address (L-5).** Must. Done.

[security-review-v1.md](security-review-v1.md#l-5-low-no-rate-on-new-connections)
rates it low, measured, and defers it (`aries-bt467whn`). Every
release's "Not in this release" from v0.6.0 through v0.10.0 still
carries it. Kept in v0.11.0, it is built in v0.12.0 (`ar-wwud3rhz`):
`https_new_conns_per_minute` and `https_new_conn_burst`, a bucket of
new connections per address charged before the TLS handshake, past
which a connection is refused `busy` with a fix, a few times, and then
closed unanswered.

How we know: a limit in `server.Limits`, a `limits:` setting, a
refusal with a fix, the row in the Limits table
([docs/server.md](../server.md#limits)), and the finding's disposition
saying fixed. The v0.12.0 notes name it (amended from v0.11.0, which
kept it).

**S5. Secret scanning, push protection, validity checks, and Dependabot
security updates.** Must. Done.

On 3 December 2026 this repository enabled secret scanning, push
protection, validity checks, and Dependabot security updates.
Dependabot alerts were already on. Private vulnerability reporting
was already on.

How we know: those settings, as of that date. The v1.0.0 notes can
repeat the date. They do not have to for this criterion to be met.

Slice SC1 (the dependency allowlist, the link sets, the cooldown test,
tools pinned by `go.sum`) is built
([supply-chain.md](supply-chain.md), As built 16 October 2026). It is
not reopened here.

## Observability

**O1. Sextant has started.** Must. Done.

Decision 100 starts Sextant before v1.0.0 and narrows decision 93 for
Sextant alone. X0 is built. The roadmap records X1 (cost, tokens, hours,
unpriced tokens, without amortized cost) and X3 (alert rules and a
dashboard, without the rules that wait on flow).
[sextant.md §5](sextant.md#5-slices). X2, X5, and a release of
Sextant are out of scope. They follow 1.0.

**O3. The ariesd interfaces Sextant reads are frozen at 1.0.** Must.
Partly built.

Sextant reads ariesd through the ops `aries` already sends. The poll
sends `prices` and `cost`
([sextant.md](sextant.md#5-slices), As built). Those ops exist. Nothing
yet says a Sextant release after 1.0 keeps working against a v1.0.0
server. X4, a stand-in for a person, stays a 1.x protocol change and
is out of scope.

How we know: the v1.0.0 notes name the ops, and say a later Sextant
keeps working against them. P3 reviews the same list.

## Docs and support

**U1. The support window is stated for 1.0.** Must. Partly built.

[SECURITY.md](../../SECURITY.md#supported-versions) supports only the
newest minor, and the table names 0.9.x while v0.10.0 is current.
The window for 1.0 is decided: the newest 1.x minor is supported, and
the previous minor and the last 0.x minor get security fixes for 90
days.

How we know: SECURITY.md and the v1.0.0 notes say that, in one
paragraph, and the table matches the release just tagged.

**U2. The status line flips with the tag.** Must. Not built.

The README status block and SECURITY.md's scope say Aries is not ready
for production use before v1.0.0. That stays true until the Musts are
met.

How we know: at the tag, both say v1.0.0 is the production release,
and both point at the support window in U1. The README also links
this document (U8).

**U3. The roadmap rows that the notes have superseded.** Should. Not
built. This pull request does not edit the README.

The roadmap still says a later minor brings ACME against a real CA.
[v0.8.0](../releases/v0.8.0.md#what-the-release-candidate-ran) records
that run, with v0.7.0's installer, against Let's Encrypt. The status
line says "stage 5 of 7 done" while the table marks stage 6 in
progress and stages 3, 3a and 3b built. Stage 3a is done on the
dogfood server (D4). The "Before v1.0.0" row still names organization
memory and W5, which v0.10.0 shipped, and pseudonymous names in every
log, which I3 and I4 split.

How we know: those rows match the notes and this list, in the same
change as U2 and U8.

**U4. The glossary in the user guide, held by a test.** Should. Not
built.

[domain-review.md](domain-review.md#7-recommendations-ranked) R4, decided
the same day ([§8](domain-review.md#8-questions-for-the-maintainer)):
put the glossary in `docs/concepts.md`, and a test fails when a
glossary term no longer appears in the code. `docs/concepts.md` has
no glossary heading. `area:` labels are tried only after it. U8 does
not add them.

How we know: the section, and the test, in the same change.

**U5. Thirty days of the final candidate on the dogfood server.**
Must. Not built.

The final release candidate runs on the dogfood server for 30 days.
The 30 days start over only when that candidate changes for a store
fix, a protocol fix, or an auth fix. D3, the restore of the upgrade
dump, happens during the 30 days. The run passes only if, through
those 30 days, the server loses no data, no authentication check is
bypassed, the process does not crash in a loop, and a backup is taken
every night.

How we know: the v1.0.0 notes name the day the candidate went on the
server, the day the 30 days ended, every restart and why it did or
did not start the window over, the date of D3 inside the window, and
that the four pass conditions held.

**U6. What stays experimental is named, and stays out.** Must. Partly
built.

[docs/cli.md](../cli.md#commands) says `dispatch`, `outcome` and `guard`
are not kept by the v1.0.0 freeze. SECURITY.md names the same three,
with sign-in, as outside the reviewed surface. The maintainer decided
the rest of this list stays experimental and out of 1.0. The blocker
refusal is the exception: it is U7.

| Item | Where it stands |
|---|---|
| Merges under dispatch rule 4, and the notices; M2 to M4 (`aries prs merges --queue`, the server setting, the freeze lock, the stored opener) | Out of 1.0. M1, the read-only classifier, is built. [v0.8.0](../releases/v0.8.0.md#not-in-this-release), `aries-6tu2ypf2` |
| The dispatcher's live trials | Out of 1.0. [v0.9.0](../releases/v0.9.0.md#not-verified), `aries-5dax5unw` |
| The guard for Codex and Gemini | Out of 1.0. [v0.7.0](../releases/v0.7.0.md#not-in-this-release) |
| Token capture for Codex and Gemini CLI | Out of 1.0. [Roadmap stage 3](../roadmap.md#stages) |
| Lessons | Out of 1.0. Decision 101. Organization lessons stay out of `prime` and `start` until a second project and an injection test exist ([organization-memory.md](organization-memory.md#later)) |
| Refusing `start` on an issue with an open blocker | In 1.0. U7. `aries-ktuazwkx` |

How we know: the v1.0.0 notes repeat this table.

**U7. `start` refuses an issue with an open blocker.** Must. Not built.

[v0.8.0](../releases/v0.8.0.md#not-in-this-release) lists it
(`aries-ktuazwkx`). It is in 1.0.

How we know: a test that `start` is refused while a blocker is open,
and the v1.0.0 notes name it as in the release.

**U8. A public v1.0 milestone, and this document as the roadmap.**
Must. Not built.

A GitHub milestone named v1.0 on this repository holds
[#392](https://github.com/ariesworx/aries/issues/392),
[#393](https://github.com/ariesworx/aries/issues/393),
[#394](https://github.com/ariesworx/aries/issues/394),
[#395](https://github.com/ariesworx/aries/issues/395), and
[#397](https://github.com/ariesworx/aries/issues/397), plus one issue
for each other Must whose status in this document is not built.
[#396](https://github.com/ariesworx/aries/issues/396), the hash
chain, is tracked and is not on the milestone. It is out of scope
until after v1.0, and closing it is not required to close v1.0. The
README links this document as the roadmap. There is no second copy of
the tracker. `area:` labels wait on U4.

This pull request does not open the milestone or the issues.

How we know: the milestone, the issues, and the README link.

## Quality gates

**Q1. The candidate that is tagged has run the soaks and p5-machine.**
Must. Partly built.

v0.9.0 records all eight soaks, 10 minutes each under `-race` on
Ubuntu 24.04, amd64 and arm64, and the installer with AppArmor on the
p5-machine runners. The
[v0.10.0 notes](../releases/v0.10.0.md#what-the-release-candidate-ran)
say neither workflow has run on that release. The v0.11.0 notes have
no such section. CONTRIBUTING.md: a release candidate runs all of it.

How we know: the v1.0.0 notes' "What the release candidate ran" names
the workflow runs, on the commit that is tagged, and both passed.
`deploy/docker/smoke.sh` is nightly and is not part of the gate. The
notes say whether it ran.

## Out of scope for v1.0

These are parked. They are not criteria, except where a sentence in
the v1.0.0 notes is the record of the parking. That sentence is part
of the notes U2's tag writes.

- **The hash chain over the event log**, until after v1.0.0.
  [organization-memory.md](organization-memory.md#out-of-scope) says
  v0.10.0 adds no hash column, chain or verification op. The v0.10.0
  and v0.9.1 notes repeat it. Pull request 391 leaves it deferred.
  Filed as [#396](https://github.com/ariesworx/aries/issues/396),
  which says not to schedule it before v1.0.0 has shipped. It is
  tracked, and it is not on the v1.0 milestone (U8). Closing it is
  not required to close v1.0. Enterprise review question 9 answered
  tamper evidence as developed separately, and not yet.
- **Sign-in against a real provider, its security review, and a guide
  per provider** (N0, `aries-sqjvkqdz`). Decision 91 moves them to
  1.x. [v0.5.0, Coming in 1.x](../releases/v0.5.0.md#coming-in-1x).
- **A remote MCP endpoint** (T3), **GitHub's sign-in and the device
  grant** (N6), and **the Claude Desktop extension** (N7). Decision
  90. The same Coming in 1.x list.
- **Stage 6's G3 to G5** (formulas and swarms, capabilities across
  projects, reservations). Decision 81. The roadmap leaves them in 1.x.
  G0 to G2 are built.
- **Bearings.** Decision 93 holds it behind v1.0.0. Decision 100 does
  not move it. It is developed separately. This document says nothing
  else about it.
- **Supply-chain slices after SC1, and signed installers.** Decision
  90 holds the slices after SC1 until v1.0.0 ships. Signed macOS and
  Windows installers
  ([packaging.md](packaging.md), `aries-j3x2mda6`) wait with that
  hold. The v1.0.0 notes say they come after 1.0, and that a release
  is verified by signed checksums, as it is today
  ([RELEASING.md](../../RELEASING.md)).
- **Sextant X2, X5, and a release of Sextant.** Not required for the
  tag. Sextant releases after 1.0. O3 freezes the ariesd interfaces
  it reads. X4 stays a 1.x protocol change
  ([sextant.md](sextant.md#5-slices)).
- **`aries upgrade --to`.** Decision 88, item 10, in 1.x.
- **Microsoft's government and classified clouds as a test target.**
  Decision 86: configurable, and not tested.
  [v0.5.0, Not verified](../releases/v0.5.0.md#not-verified).
- **Claims made while offline.** The stage 5 design's first cut makes
  none ([aries.md §18](aries.md#18-working-without-the-server-the-stage-5-design)).
  The README states that they are not built. That is the cut, not a
  gap in it.
- **CLA 1.1.** Decision 84 adopted CLA 1.0 without counsel's review
  and says a reviewed agreement would be version 1.1. The v0.9.1
  notes leave 1.1 out of that release. Done before v1.0 after all:
  counsel reviewed 1.1 and decision 102 adopted it on 7 December
  2026, in v0.11.0, so the v1.0.0 notes say CLA 1.1 is in force.
- **The experimental list in U6**, other than the blocker refusal:
  merge-rule slices past M1, the dispatcher's live trials, the guard
  for Codex and Gemini, token capture for those CLIs, and lessons.

## Proposed sequencing

Releases stay minor versions until the tag. The dogfood server is
already on v0.10.0. Its dump has been taken. Its grant has been run.

**v0.11.0, before the tag.** The unreleased notes on `main` cover the
journal handles (I3) and say there is no migration. Before that
release is tagged it also carries D1's archive and whole-project
export (decision 103), then I4, and S4, the connection rate. On
3 December 2026 the maintainer decided that I4, the rewrite of stored names to handles,
including machine names
([#392](https://github.com/ariesworx/aries/issues/392) and
[#394](https://github.com/ariesworx/aries/issues/394)), lands in
v0.11.0 after D1. The notes record I6: `navigator` signs in with its
own key over HTTPS. Archive and export add no op, so the release
stays at protocol 13 (rule 10). This release does not include delete,
which comes in a later minor before v1.0.0 behind decision 103's
safeguards, or the hash chain
([#396](https://github.com/ariesworx/aries/issues/396)). S2, the
Monday `vuln` run, needs no release.

**Before the final release candidate.** D1's delete, behind decision
103's five safeguards. P3, the second surface
review, including the interfaces O3 freezes. U7, the blocker refusal.
U8, the milestone and the README link to this document. U4, if the
glossary lands before anyone adds `area:` labels. D4's table, filled
in, and the one-time sweep of historical "Not verified" bullets. U1's
paragraph in SECURITY.md. D6, the Windows CI job, is a Should and can
land at any time before the tag. U6's table is already the decision.
The notes repeat it at the tag.

**The final candidate, then 30 days.** U5 starts when that candidate
is what the dogfood server runs. The 30 days start over only for a
store fix, a protocol fix, or an auth fix. D3, restoring the upgrade
dump, happens during those 30 days. Q1's soaks and p5-machine run on
the commit that will be tagged.

**v1.0.0.** Every Must is done. The notes carry U2's status, U1's
window, P2's three protocol numbers, D5's Windows sentence, O3's
freeze, U6's table, the signed-checksum sentence, and the CLA 1.1
sentence (decision 102).
