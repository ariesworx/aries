# Roadmap

Where Aries stands: what each release brought, which stages are built,
and what comes next. The [README](../README.md) carries the one-line
status; [aries.md §13](design/aries.md#13-plan) holds the plan behind
the stages, and [v1-exit-criteria.md](design/v1-exit-criteria.md) what
has to be true before v1.0.0.

## Status

v0.11.0 is the current release, and Aries is not ready for production
use yet. v1.0.0, the production release, is held as long as possible;
until then releases are minor versions, and a security fix is a patch
of the newest one ([decision 93](design/aries.md#14-decisions)).

- **Works today:** issues, claims, handoffs, the inbox, the live board,
  memory, token cost, people's hours, gates, locks, agent setup, and
  import from bd (beads).
- **Built and passing its gates in the test stack:** many projects on
  one server, observability, work while the server cannot be reached,
  and a project's workflow, where *closed* means *landed*. None of the
  offline work has run on Windows.
- **Transport and identity:** HTTPS is the default transport; SSH is off
  until an operator turns it on. Releases authenticate people and
  services by keys ([decision 91](design/aries.md#14-decisions)).
  Sign-in at a company's identity provider and CI sign-in by workload
  token are built, off unless configured, and not yet security-reviewed.

## Upgrading across recent releases

Each release's notes have the whole of it; these are the points that
decide the order of an upgrade.

- **v0.11.0** speaks protocol 13 and accepts 12: v0.8.0's and v0.9.x's
  `aries` are refused, and every project's schema migrates twice (0005
  and 0006), so the upgrade takes a dump first. `start --take` refuses a
  live claim held by another harness unless `--force` is given with a
  reason, inbox acknowledgements are per session, and the journal names
  principals by stand-ins ([notes](releases/v0.11.0.md)).
- **v0.10.0** speaks protocol 12 and accepts 11: v0.7.0's `aries` is
  refused, and the control store migrates once (0008), so the upgrade
  takes a dump first. It adds organization memory, the org-admin role
  and a project audience, and the server workflow floor, which a new
  issue is created under ([notes](releases/v0.10.0.md)).
- **v0.9.1** is a security patch that keeps protocol 11 and migrates the
  control store once: a human gate is decided by the kind of principal
  that asks, an agent can have a principal of its own, and the server
  installer no longer runs anything `aries` can replace as root
  ([notes](releases/v0.9.1.md)).
- **v0.9.0** keeps protocol 11 and adds no migration. `ariesd upgrade`
  dumps the database before a release that migrates it, `ariesd control
  invite` gives a server's only admin a sign-in, and the dispatcher's
  sweep takes back PRs that break after a handoff, experimental
  ([notes](releases/v0.9.0.md)).

## Stages

| Stage | Delivers | State |
|---|---|---|
| 0 | Concurrency spike of the first store, Dolt | Done |
| 1 | Store, server, version handshake, issue CLI, bd import | Done |
| 2 | MCP server, `start` and `finish`, `digest`, `prime`, `upgrade`, agent setup | Done |
| 3 | Claims with leases, the agents registry, the inbox, event push, handoffs, the live board, token capture | Built, and its soak passes. Left: token capture for Codex and Gemini CLI, held until their formats can be checked against real files |
| 3a | Many projects on one server; keys and memberships in the store; `aries admin` | Built; its gate passes in the test stack and on an Ubuntu 24.04 VM under systemd, and it runs on a cloud provider's machine ([§15](design/aries.md#15-projects-and-access)) |
| 3b | Observability: OpenTelemetry metrics, traces and logs, health endpoints, an audit stream, and tested Collector, alert and dashboard examples | Built ([§16](design/aries.md#16-observability)). Not yet verified against a hosted backend or real traffic |
| 4 | Team and personal memory; prices, plans, hours and `aries cost` | Done |
| 5 | Working without the server: outbox, cache, conflicts, `aries away` | Built, and its partition soak passes in the test stack ([§18](design/aries.md#18-working-without-the-server-the-stage-5-design)). Not run on Windows or on a real network partition; claims made offline are not built |
| 6 | Gates, dates, locks, formulas, swarm, cross-project work | In progress: human and CI gates, dates and locks (slices G0 to G2) are built; G3 to G5 come in 1.x ([§20](design/aries.md#20-coordination-across-agents-and-projects-the-stage-6-design)) |
| 7 | Scheduled digests, GitHub sync, compaction, vectors | Not started |

Beside the stages, **a project's workflow**
([§21](design/aries.md#21-a-projects-workflow-the-flow-aries-enforces)):
default acceptance items (W0), close means landed (W1), `aries land`
(W2), review and approval (W3) and the close-out checklist (W4) are
built, in v0.5.0; the server-wide default (W5) shipped in v0.10.0.

## Releases

Releases are minor versions, v0.5.0, v0.6.0 and on, and a security fix
is a patch of the newest one, until v1.0.0, which is held as long as
possible ([decision 93](design/aries.md#14-decisions)). From v0.5.0 on,
a release that changes the protocol keeps accepting the one before it,
and the names a dashboard or an alert relies on are kept. The
[changelog](../CHANGELOG.md) has one entry per release.

| Release | State | Brings |
|---|---|---|
| [v0.5.0](releases/v0.5.0.md) | Released 17 Oct 2026 | The rename to Aries, Postgres in place of Dolt, many projects, observability, working offline, gates and locks, a project's workflow, HTTPS as the primary transport, authentication by keys, and a hardening pass with a security review ([security-review-v1.md](design/security-review-v1.md)) |
| [v0.6.0](releases/v0.6.0.md) | Released 20 Oct 2026 | Protocol 9: the key proof bound to the TLS session where `ariesd` terminates TLS, and `handoff` settling acceptance items; cost per outcome; Sextant's exporter, built from source |
| [v0.7.0](releases/v0.7.0.md) | Released 22 Oct 2026 | Protocol 10, which no longer accepts v0.5.0's `aries`: prices by prompt length; the guard; and the dispatcher and outcome record, experimental |
| [v0.8.0](releases/v0.8.0.md) | Released 27 Oct 2026 | Protocol 11, which no longer accepts v0.6.0's `aries`: briefs stored on the issue they start, joined to the claim |
| [v0.9.0](releases/v0.9.0.md) | Released 2 Dec 2026 | Protocol 11 unchanged and no migration: a dump before a release's migrations, `ariesd control invite`, and the dispatcher's sweep, experimental |
| [v0.9.1](releases/v0.9.1.md) | Released 3 Dec 2026 | A security patch, protocol 11 unchanged and one control migration: human gates decided by the principal's kind, agent principals, and an installer that never runs what `aries` can replace as root |
| [v0.10.0](releases/v0.10.0.md) | Released 3 Dec 2026 | Protocol 12, which no longer accepts v0.7.0's `aries`, and control migration 0008: organization memory, the org-admin role and a project audience, and the server workflow floor merged into a new issue |
| [v0.11.0](releases/v0.11.0.md) | Released 10 Dec 2026; current | Protocol 13, which no longer accepts v0.8.0's and v0.9.x's `aries`, and project migrations 0005 and 0006: claim courtesy on `start --take`, per-session inbox acknowledgements, pseudonymous stand-ins in the journal ([decision 97](design/aries.md#14-decisions)), and guard adapters for Cursor, Gemini CLI and Codex that ship switched off |
| [v0.12.0](releases/v0.12.0.md) | In progress, unreleased | Protocol 14, which no longer accepts v0.10.0's `aries`: messages between sessions (`send`, `subscribe`) and the coordinator role's admin ops |
| A later minor release | Planned, unreleased | ACME against a real CA (it has run only against a test CA) and the security review's other deferred findings ([Not in v0.6.0](releases/v0.6.0.md#not-in-this-release)) |
| 1.x | Planned | Sign-in against a real identity provider, with its security review; a remote MCP endpoint; GitHub's sign-in; a Claude Desktop extension; and stage 6's G3 to G5 ([Coming in 1.x](releases/v0.5.0.md#coming-in-1x)) |

## Sextant and Bearings

**Sextant**, cost and flow of the agents' work as series a dashboard
draws and an alert watches, starts before v1.0.0
([decision 100](design/aries.md#14-decisions)). Built: its exporter
(X0); cost by account, tokens, hours and unpriced tokens (X1, without
amortized cost); and alert rules and a dashboard (X3, without the rules
that wait on flow). Planned in
[sextant.md](design/sextant.md#5-slices): flow (X2) and a release of its
own (X5). [Running Sextant](sextant.md) covers what is built.

**Bearings**, an orchestrator for enterprise use, is developed
separately.
