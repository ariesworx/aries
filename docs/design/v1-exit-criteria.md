# v1.0 exit criteria

Draft, 3 December 2026, for the maintainer. It decides nothing.

[Decision 93](aries.md#14-decisions) holds v1.0.0, the production
release, as long as possible. Until then every release is a minor
version, and a security fix is a patch of the newest one. The
[README](../../README.md) and [SECURITY.md](../../SECURITY.md) say
Aries is not ready for production use, and no document says what lets
that sentence go. This is that list.

Read on `main` at `1b91970`, the merge of
[pull request 391](https://github.com/ariesworx/aries/pull/391).
v0.10.0 is the current tag. The
[v0.11.0 notes](../releases/v0.11.0.md) are unreleased. A planning
survey dated 2 December 2026 was read for this draft and is not part
of the repository. `docs/design` has no `production-review.md`. The
[v0.9.1 notes](../releases/v0.9.1.md#removals) say the public
repository no longer holds the production review. This draft does not
recover it.

A criterion is something that can be checked: a test, a recorded run,
a measured result, or a sentence in a named document. **Must** is
decided scope, or a gap that leaves "production" untrue. **Should**
is recommended and is the maintainer's to cut. **Done** means the
tree already has it. **Partly built** means the mechanism or the rule
exists and the check does not. **Not built** means neither does.

The tag is v1.0.0 only when every Must is done, or the maintainer has
moved it. Cutting a minor along the way does not flip the status line.

## Identity and privacy

**I1. Organization memory.** Must. Done.

Guidance written once, in the control store, and read by the projects
an org admin or a server admin names. v0.10.0 ships it: control
migration 0008, the `org-admin` role, the audience, the read-only
`org` tool, and pinned notes in `prime` for a granted project
([v0.10.0](../releases/v0.10.0.md),
[organization-memory.md](organization-memory.md)). Decision 93 pulled
it forward. The audience starts empty. The grant, the real dump, and
a confined server are D2.

**I2. The server workflow floor (W5).** Must. Done.

A project may add to the server workflow and may not loosen a
required line. A new issue is created under the floor. v0.10.0 ships
`aries admin workflow set FILE --server` and the merge at create
([v0.10.0](../releases/v0.10.0.md#the-server-workflow-floor),
decision 95, [aries.md §21](aries.md#21-a-projects-workflow-the-flow-aries-enforces)).
An issue created before the floor was set is unchanged.

**I3. A handle in the logs ariesd writes.** Must. Done on `main`,
unreleased.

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
not have it. Three gaps in that change are filed on their own: a
client machine name is logged as given
([#394](https://github.com/ariesworx/aries/issues/394)), a trust
rule's name stays on an audit target
([#395](https://github.com/ariesworx/aries/issues/395)), and a name
evicted from the journal's 256-name cache can reappear in later free
text
([#397](https://github.com/ariesworx/aries/issues/397)).

**I4. A handle in the project event log.** Must. Not built.

Decision 97: an opaque handle in every log before v1.0.0, and a
display name shown to those who may list principals
([enterprise review, question 10](enterprise-review.md#open-questions-for-the-maintainer)).
The project's event log still holds principal names. Replacing those
is §15.6 depth 3 and is a migration (the v0.11.0 notes and pull
request 391). Filed as
[#392](https://github.com/ariesworx/aries/issues/392).

How we know: a migration, and a test that a new event stores the
handle. The release notes say what happens to names already written.
The shape of that migration is an open question. §17.12 question 13
recommends not erasing history now
([§17.12](aries.md#1712-decisions-for-the-maintainer)).

**I5. A release promises keys alone.** Must. Done.

v1.0.0 authenticates by keys: the HTTPS key proof, or SSH when an
operator turns it on. Sign-in at an identity provider and service
principals by workload token stay on `main`, off unless configured,
and are not part of what a release promises (decision 91). The README
status block and every release's supported-platforms table say so.
The criterion fails if the v1.0.0 notes promise a real provider.

**I6. An agent principal with a key of its own, on a server of many
projects.** Must. Partly built.

v0.9.1 refuses a human gate by the principal's kind, which the server
reads, and adds the kind `agent`
([v0.9.1](../releases/v0.9.1.md#read-first)). The tests prove the
refusal. The same notes: the fix protects nothing until agents have
principals of their own, and no one has yet signed an agent in with a
key of its own on a server of many projects. An agent that uses a
person's key is that person.

How we know: a recorded sign-in, named in the notes of the release
that is current when it happens.

**I7. The `names` read of §17.7.** Should. Not built.

[§17.7](aries.md#177-hiding-who-a-person-is) describes a `names` read:
up to 200 names, the display names the caller may see, so a member's
`who` and `list` can show a display name beside a handle. whois
covers a server admin (I3). A member-facing read is a new operation
(pull request 391, [identity.md](identity.md) slice N1). Filed as
[#393](https://github.com/ariesworx/aries/issues/393).

How we know: the op, a test of who may see a display name, and the
protocol bump rule 10 requires for a new op.

## Data lifecycle and operations

**D1. Delete a project, and export a whole project.** Must. Not built.

Archive stops a project and keeps the schema.
[docs/server.md](../server.md#managing-access) (1 December 2026):
delete, which drops the schema and the project's row, is not built,
and "comes in the release after the next minor." The
[v0.9.0 notes](../releases/v0.9.0.md#not-in-this-release) say deleting
a project and a whole-project export are decided and not built. No
decision number is named. v0.10.0's
[Not in this release](../releases/v0.10.0.md#not-in-this-release)
still carries that line. [§17.7](aries.md#177-hiding-who-a-person-is)
recommends building project delete before any rewrite of history.

`export-bd` is the bd JSONL export. It is not this.

How we know: a command that drops the schema and the row, an export
of one project's schema, and a test of each. The guide's "not built
yet" sentence is replaced by the commands.

**D2. `ariesd upgrade` takes a real dump, and the dump is read back.**
Must. Partly built.

v0.9.0 shipped the dump and its tests. v0.9.1 was the first release
that migrates and therefore takes one. v0.10.0 migrates the control
store again (0008). Each of those notes records the real run as not
verified: a dump on a real server, under AppArmor in enforce mode,
with a migration pending. v0.10.0 also records the dogfood grant
(`aries admin memory grant` for that server's project) and
organization memory on a confined server as not run. On the
p5-machine runners, `ariesd upgrade --check` takes no dump
([v0.9.0, Not verified](../releases/v0.9.0.md#not-verified)).

How we know: the notes name the server, the migration, that the dump
was taken and read back, that the grant ran, and that the profile did
not deny the dump. This draft does not know whether that upgrade has
been run since the v0.10.0 tag.

**D3. Restore an upgrade dump into a fresh server.** Must. Partly
built.

[docs/server.md, Restore](../server.md#restore) records a restore on
15 October 2026: Ubuntu 24.04 in a container, two projects, the whole
database and one schema, and the same in the Docker test server. Not
run: a restore on a new machine, and one on a confined server. No note
records a restore of the dump `ariesd upgrade` takes.

How we know: a note of one restore of an upgrade dump into a server
that did not make it, and what was checked (`ariesd status`, a project
listing, a read of an issue that was in the dump).

**D4. Lines the current docs still call not run.** Must. Not built.

Before the tag, the v1.0.0 notes dispose of each line below. A
disposal is a recorded run (date and where) or a sentence that the
line stays unverified and is accepted for the production release. A
line another criterion already covers (D2, D3, I6) is disposed there.

This is the draft's reading of lines a current document still states.
A later note has already closed others: ACME against Let's Encrypt, in
[v0.8.0](../releases/v0.8.0.md#what-the-release-candidate-ran); the
security review's findings other than L-5, in the v0.6.0 and v0.7.0
notes; the eight soaks, in
[v0.9.0](../releases/v0.9.0.md#what-the-release-candidate-ran).
Whether every historical "Not verified" bullet, including ones no
current page repeats, needs its own row is an open question.

| Line | Where it is still stated |
|---|---|
| Outbox and cache on Windows | [v0.9.0 supported platforms](../releases/v0.9.0.md#supported-platforms), which v0.10.0 leaves unchanged; the README status block |
| A real network partition, rather than the soak's cut connections | [README stage 5](../../README.md#roadmap); [v0.5.0](../releases/v0.5.0.md#not-verified). The partition soak has passed. That soak cuts dials |
| A cloud provider's own image | [README stage 3a](../../README.md#roadmap); [server.md](../server.md#what-was-run-and-where). The 2 December survey says the dogfood server covers this. The README does not |
| AppArmor enforced across a cold boot | [v0.5.0](../releases/v0.5.0.md#not-verified). p5-machine loads the profiles in enforce mode on GitHub runners ([v0.9.0](../releases/v0.9.0.md#what-the-release-candidate-ran)). No note of a reboot was found |
| A managed Postgres | [server.md](../server.md#managed-services); [v0.5.0](../releases/v0.5.0.md#not-verified) |
| A standby's failover | [server.md](../server.md#standby-and-failover): a restart of Postgres was run; a failover was not |
| Observability against a hosted backend or real traffic | [README stage 3b](../../README.md#roadmap) |
| The sweep and recorded briefs against live trials | [v0.9.0, Not verified](../releases/v0.9.0.md#not-verified), `aries-5dax5unw` |
| A migration on a server with many or large projects | [v0.8.0, Not verified](../releases/v0.8.0.md#not-verified) |
| The v0.9.1 installer fixes on a server an older installer set up | [v0.9.1, Not verified](../releases/v0.9.1.md#not-verified) |
| Encrypting a dump, and point-in-time recovery | [server.md](../server.md#encrypt-a-dump-before-it-leaves), [Point-in-time recovery](../server.md#point-in-time-recovery) |

**D5. Windows, stated one way or the other.** Should. Not built.

`aries` is built for Windows. The outbox and the cache have not run
there (D4). `aries dispatch` runs on macOS and Linux
([v0.9.0](../releases/v0.9.0.md#supported-platforms)).

How we know: either a recorded Windows run of the outbox and the
cache, or a sentence in the v1.0.0 notes that Windows is a client
without offline mode. D4's row for Windows can point at that sentence.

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
bump. v0.10.0 speaks protocol 12 and accepts 11. Pull request 391 does
not change the protocol. The surface review's question 5, settle at
one version spoken alone, is history: decision 93 replaced it.

What is not written is one place that says which numbers v1.0.0
speaks, that a 1.x release keeps the previous protocol, and that the
names in P1 stay kept. The range will move again if I4 or I7 lands as
a new op or a new argument.

How we know: that section in the v1.0.0 notes, with the three numbers.

**P3. A second pass over the public surface.** Should. Not built.

[surface-review.md](surface-review.md) is 15 October 2026, protocol 8.
The protocol is 12. Briefs, prices by tier, `control invite`,
organization memory and the floor have landed since. Decision 88
accepted that review's fifteen recommendations.

How we know: a dated note that re-checks commands, flags, settings,
`limits:`, MCP tools and the documents that may gain fields and may
not lose them, or a sentence that the 15 October review plus the
release notes since are the freeze.

## Security and supply chain

**S1. The v0.9.1 fixes are in the release a server runs.** Must. Done
in the tree. The running server is an open question.

v0.9.1, pull requests 374, 375, 377, 379 and 380: a human gate is
decided by the principal's kind; `install-server.sh` does not run a
file `aries` can replace, as root; a workload provider's failure is
logged on one line, which closes CodeQL's `go/log-injection` alert 4
([v0.9.1](../releases/v0.9.1.md), [CHANGELOG](../../CHANGELOG.md)).
`govulncheck ./...` finds nothing, as the v0.9.0 and v0.9.1 notes say.

**S2. The weekly `vuln` workflow is green after that fix.** Must.
Partly built.

[`.github/workflows/vuln.yml`](../../.github/workflows/vuln.yml) runs
Mondays at 06:00 UTC. The last completed scheduled run is
[46481857727](https://github.com/ariesworx/aries/actions/runs/46481857727),
30 November 2026, conclusion failure. No later run is recorded. The
v0.9.0 notes say Go 1.27.4 fixes advisory GO-2026-6859 and that
`govulncheck` is clean on that candidate. The next Monday after this
draft is 7 December 2026.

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
reviewed surface. L-5 is S4, not this list.

**S4. A rate on new HTTPS connections and TLS handshakes from one
address (L-5).** Should. Not built.

[security-review-v1.md](security-review-v1.md#l-5-low-no-rate-on-new-connections)
rates it low, measured, and defers it (`aries-bt467whn`). Every
release's "Not in this release" from v0.6.0 through v0.10.0 still
carries it. The 2 December survey called it Must. This draft marks it
Should because the review rates it low and no release has taken it.

How we know: a limit in `server.Limits`, a `limits:` setting, a
refusal with a fix, and the row in the Limits table
([docs/server.md](../server.md#limits)). The finding's disposition
says fixed.

**S5. Secret scanning with push protection, and Dependabot security
updates.** Should. Not built, as of the 2 December survey.

That survey found all three off on the public repository, and private
vulnerability reporting on. This draft did not re-read the settings.

How we know: the repository settings, and a sentence in the v1.0.0
notes or SECURITY.md that says they are on. Confirming they are still
off is an open question.

**S6. Signed macOS and Windows installers.** Should. Not built.

[packaging.md](packaging.md) proposes an icon and signed installers.
Nothing in it is built (`aries-j3x2mda6`). It needs the maintainer's
decisions on certificates and the release workflow. AGENTS.md rules 3
and 4: agents do not handle release signing keys, and a dependency is
a person's to add. Decision 90 holds supply-chain slices after SC1
until v1.0.0 ships. Whether S6 is that deferral is an open question.

How we know: a release asset named in the notes, or a sentence that
signed installers wait.

Slice SC1 (the dependency allowlist, the link sets, the cooldown test,
tools pinned by `go.sum`) is built
([supply-chain.md](supply-chain.md), As built 16 October 2026). It is
not reopened here.

## Observability

**O1. Sextant has started.** Must. Done.

Decision 100 starts Sextant before v1.0.0 and narrows decision 93 for
Sextant alone. X0 is built. The README records X1 (cost, tokens, hours,
unpriced tokens, without amortized cost) and X3 (alert rules and a
dashboard, without the rules that wait on flow).
[sextant.md §5](sextant.md#5-slices).

**O2. Flow metrics (X2) and a release of Sextant's own (X5).** Should.
Partly built.

X2 and X5 are the slices the README still calls planned. X4, a
stand-in for a person, is a 1.x protocol change and is out of scope.
Decision 100's question was whether X0 starts before v1.0.0. Whether
X2 and X5 must finish before the tag is an open question.

How we know: the series and the release asset, or a sentence in the
v1.0.0 notes that both follow 1.0.

## Docs and support

**U1. The support window is stated for 1.0.** Must. Partly built.

[SECURITY.md](../../SECURITY.md#supported-versions) supports only the
newest minor, and a fix ships as a patch of it. The table names 0.9.x.
v0.10.0 is the current release, so the table lags the rule above it.
Nothing says what v1.0.0 supports: the newest minor only, or 1.x and
the last 0.x minor. Which window is an open question.

How we know: SECURITY.md's table matches the release just tagged, and
the v1.0.0 notes state the window in one paragraph.

**U2. The status line flips with the tag.** Must. Not built.

The README status block and SECURITY.md's scope say Aries is not ready
for production use before v1.0.0. That stays true until the Musts are
met.

How we know: at the tag, both say v1.0.0 is the production release,
and both point at the support window in U1.

**U3. The roadmap rows that the notes have superseded.** Should. Not
built. This pull request does not edit the README.

The roadmap still says a later minor brings ACME against a real CA.
[v0.8.0](../releases/v0.8.0.md#what-the-release-candidate-ran) records
that run, with v0.7.0's installer, against Let's Encrypt. The status
line says "stage 5 of 7 done" while the table marks stage 6 in
progress and stages 3, 3a and 3b built. The "Before v1.0.0" row still
names organization memory and W5, which v0.10.0 shipped, and
pseudonymous names in every log, which I3 and I4 split.

How we know: those rows match the notes, in the same change as U2.

**U4. The glossary in the user guide, held by a test.** Should. Not
built.

[domain-review.md](domain-review.md#7-recommendations-ranked) R4, decided
the same day ([§8](domain-review.md#8-questions-for-the-maintainer)):
put the glossary in `docs/concepts.md`, and a test fails when a
glossary term no longer appears in the code. `docs/concepts.md` has
no glossary heading. `area:` labels were to be tried only after it.

How we know: the section, and the test, in the same change.

**U5. A stable period on the dogfood server.** Should. Not built.

The 2 December survey's readiness row asks for a stable period whose
length the maintainer sets. No document sets one.

How we know: the v1.0.0 notes name the length and the dates the server
ran the candidate. Whether this is Must is an open question.

**U6. What stays experimental is labeled, and is not required.**
Should. Partly built.

[docs/cli.md](../cli.md#commands) says `dispatch`, `outcome` and `guard`
are not kept by the v1.0.0 freeze. SECURITY.md names the same three,
with sign-in, as outside the reviewed surface. The 2 December survey
recommends leaving the rest labeled and out of the tag unless the
maintainer says otherwise:

| Item | Status in the docs |
|---|---|
| Merges under dispatch rule 4, and the notices | Not in v0.9.0. M1, the read-only classifier, is built |
| `aries prs merges --queue`, the server setting, the freeze lock, the stored opener (M2 to M4) | [v0.8.0](../releases/v0.8.0.md#not-in-this-release), `aries-6tu2ypf2` |
| Refusing `start` on an issue with an open blocker | Same notes, `aries-ktuazwkx` |
| The dispatcher's live trials | [v0.9.0](../releases/v0.9.0.md#not-verified), `aries-5dax5unw` |
| The guard for Codex and Gemini | [v0.7.0](../releases/v0.7.0.md#not-in-this-release) |
| Token capture for Codex and Gemini CLI | [README stage 3](../../README.md#roadmap): held until their formats can be checked |
| Lessons | Decision 101. Designed, not built. Organization lessons stay out of `prime` and `start` until a second project and an injection test exist ([organization-memory.md](organization-memory.md#later)) |

How we know: the v1.0.0 notes repeat this list, or name the items the
maintainer has promoted into the tag.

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

These are parked by a decision or a release note. They are not
criteria.

- **The hash chain over the event log**, until after v1.0.0.
  [organization-memory.md](organization-memory.md#out-of-scope) says
  v0.10.0 adds no hash column, chain or verification op. The v0.10.0
  and v0.9.1 notes repeat it. Pull request 391 leaves it deferred.
  Filed as [#396](https://github.com/ariesworx/aries/issues/396),
  which says not to schedule it before v1.0.0 has shipped. Enterprise
  review question 9 answered tamper evidence as developed separately,
  and not yet.
- **Sign-in against a real provider, its security review, and a guide
  per provider** (N0, `aries-sqjvkqdz`). Decision 91 moves them to
  1.x. [v0.5.0, Coming in 1.x](../releases/v0.5.0.md#coming-in-1x).
- **A remote MCP endpoint** (T3), **GitHub's sign-in and the device
  grant** (N6), and **the Claude Desktop extension** (N7). Decision
  90. The same Coming in 1.x list.
- **Stage 6's G3 to G5** (formulas and swarms, capabilities across
  projects, reservations). Decision 81. The README leaves them in 1.x.
  G0 to G2 are built.
- **Bearings.** Decision 93 holds it behind v1.0.0. Decision 100 does
  not move it. It is developed separately. This draft says nothing
  else about it.
- **Supply-chain slices after SC1.** Decision 90 holds them until
  v1.0.0 ships. SC1 is built (S6).
- **Sextant X4**, a stand-in for a principal. [sextant.md](sextant.md#5-slices)
  says it needs a 1.x protocol change.
- **`aries upgrade --to`.** Decision 88, item 10, in 1.x.
- **Microsoft's government and classified clouds as a test target.**
  Decision 86: configurable, and not tested.
  [v0.5.0, Not verified](../releases/v0.5.0.md#not-verified).
- **Claims made while offline.** The stage 5 design's first cut makes
  none ([aries.md §18](aries.md#18-working-without-the-server-the-stage-5-design)).
  The README states that they are not built. That is the cut, not a
  gap in it.

## Proposed sequencing

Releases stay minor versions until the tag. A migration is the release
that takes the real dump, if D2 has not already been recorded for
v0.10.0. Dates are not set here.

**v0.11.0, already started.** Pull request 391 is on `main`. The notes
say there is no protocol change and no migration. Cutting it closes
I3. It does not close I4
([#392](https://github.com/ariesworx/aries/issues/392)), and it does
not take a dump. It does not take the hash chain
([#396](https://github.com/ariesworx/aries/issues/396)). S2 can be
recorded as soon as the Monday run is green. It does not need a
release.

**The v0.10.0 upgrade, whenever it is run.** D2 and D3. The grant is
the step the v0.10.0 notes leave after the upgrade. If that upgrade
has already happened, the notes record it and this row is done. This
draft does not know.

**The next minor that migrates.** I4
([#392](https://github.com/ariesworx/aries/issues/392)), once its
shape is answered. D1
fits the same release if the maintainer wants delete and export in the
migration that operators are about to run. A new op, including I7 if
it is taken, raises the protocol in whichever minor it joins. v0.11.0
did not, so the next change to an argument or an op is the bump.

**The minor after that, or the same one if it stays small.** D4's
dispositions, written down even where the run is "accepted unverified."
U1's paragraph, drafted. P3 and U4 if they stay Should and are wanted
before the names freeze. S4 if it is promoted. I6 needs no release. It
needs a server of many projects and a key.

**v1.0.0.** Every remaining Must is done or has been moved. Q1 is in
the notes, on the tagged commit. U2 flips the status line and U1's
window is what SECURITY.md says. P2's three protocol numbers are the
ones that commit speaks. U5, if it becomes a requirement, has already
elapsed.

## Open questions

1. **I4's migration
   ([#392](https://github.com/ariesworx/aries/issues/392)).** Do new
   events store a handle, and names already written stay, or does the
   migration rewrite them? §17.12 question 13 recommends not erasing
   history, and recommends project delete first when a contract
   requires data gone. Decision 97 and enterprise question 10 say a
   person's name in the log, forever, is not acceptable. A client's
   machine name is logged as given
   ([#394](https://github.com/ariesworx/aries/issues/394)). #392
   leaves that out of this migration.
2. **Which decision records project deletion and the whole-project
   export?** v0.9.0 says "decided" and names none. The server guide's
   "release after the next minor" (1 December 2026) names no release.
   v0.10.0 still excludes both.
3. **L-5.** Should, as here, or Must, as the 2 December survey had it?
4. **The support window.** Newest minor only, as SECURITY.md says
   today, or 1.x and the last 0.x minor?
5. **U5.** Is a stable period on the dogfood server a Must, and how
   long is it?
6. **Sextant.** Decision 100 required the start, which has happened.
   Do X2 and X5 have to finish before the tag?
7. **U6.** Confirm that none of the merge-rule slices, the blocker
   refusal, the live trials, the guard for Codex and Gemini, token
   capture for those CLIs, or lessons is a v1.0 dependency.
8. **Windows.** A run of the outbox and the cache, or a sentence that
   Windows is a client without offline mode?
9. **GitHub settings.** Are secret scanning, push protection and
   Dependabot security updates still off, and is turning them on a
   criterion?
10. **The dogfood server.** The README still says stage 3a has not run
    on a cloud provider's machine. The 2 December survey says that
    server covers it. What does the server run now, and have the
    v0.10.0 dump, the grant, and an agent key of its own been done?
    This draft marks none of those done.
11. **D4's reach.** Is the Must the lines a current guide or the latest
    notes still state, which is the list above, or every "Not verified"
    bullet back to v0.5.0, including ones no current page repeats?
12. **CLA 1.1.** Decision 84 adopted CLA 1.0 without counsel's review
    and says a reviewed agreement would be version 1.1. The v0.9.1
    notes say 1.1 is not in that release. Nothing says whether 1.1 is
    in or out of v1.0.
13. **A public roadmap.** The 2 December survey found no milestone and
    no `area:` labels, and at that time no open GitHub issues. The
    repository now has open issues for the pull request 391
    follow-ups,
    [#392](https://github.com/ariesworx/aries/issues/392) through
    [#397](https://github.com/ariesworx/aries/issues/397). Whether it
    should also carry a v1.0 milestone and `area:` labels is still
    open. Domain review: those labels only after the glossary (U4).
    This draft adds no criterion for the milestone or the labels until
    you say so.
14. **S6 and decision 90.** Do signed installers wait with the
    supply-chain slices after SC1, or are they a separate Should?
15. **P3.** Is a second surface review required, or is a sentence that
    the 15 October review plus the release notes are the freeze enough?
