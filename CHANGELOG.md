# Changelog

One entry per release, newest first: its date, what matters most, and a
link to its full notes in [docs/releases](docs/releases). The entry is
written when the release is cut ([RELEASING.md](RELEASING.md#cutting-a-release)),
and `scripts/changelog_test.go` fails if a tag has no entry or no notes
file, if the entries are out of order, or if a link does not resolve.

Until v1.0.0, which is held as long as possible, every release is a
minor version (decision 93), except a security fix, which ships as a patch
of the newest minor release ([SECURITY.md](SECURITY.md)). Entries for v0.1.0 to v0.4.0 were written
afterward, from the notes GitHub generated for each release; the project
had another name then, and its notes say Aries and `aries` today.

## v0.13.0 (2027-01-02)

- Protocol 15, accepting 14: v0.12.0's `aries` keeps working against a
  v0.13.0 server at the protocol, though its ES256 sign-ins and Ed25519
  and P-256 keys are refused by default, v0.11.0's (protocol 13) is
  refused, and `aries` v0.13.0 needs a v0.13.0 server; upgrade
  `ariesd` first. Project
  migration 0013 (the log's epoch), no control migration: `ariesd
  upgrade` takes a dump first, and `--rollback --restore-dump` goes
  back in one command (PR 584).
- Breaking, post-quantum by default: only a hybrid key exchange and TLS
  1.3 (PRs 656, 659), and Ed25519 and P-256 signatures, ES256 and ACME
  refused, P-384 and ES384 in their place (PRs 647, 652, 660).
  `key_exchange: any` and `crypto: legacy_signing: allow` opt out,
  warned, until a release by 31 March 2027 removes them; follow
  [Upgrading to 0.13](docs/upgrade-to-0.13.md).
- Event export: a CloudEvents sink in ariesd, the op `events`, and
  `aries-relay`, released for Linux, with NATS and JetStream (PRs 629
  to 636). The `ariesd` image on GHCR (PR 613), a Docker quickstart
  (PR 648), a Helm chart as a preview (PRs 657, 661, 662), and `ariesd
  probe` and `migrations --plan` (PR 655).
- The guard denies writes under `~/.ssh` and to popt's files, reads
  what ssh, scp, sftp, rsync, xargs and env run, and gains glab's
  denies (PRs 588 to 610); rerun `aries setup AGENT --write`. `aries
  doctor` passes with no harness found (PR 651).
- Notes: [docs/releases/v0.13.0.md](docs/releases/v0.13.0.md).

## v0.12.0 (2026-12-16)

- Protocol 14, accepting 13: v0.11.0's `aries` keeps working against a
  v0.12.0 server, v0.10.0's (protocol 12) is refused, and `aries`
  v0.12.0 needs a v0.12.0 server; upgrade `ariesd` first, then the
  clients. Project migrations 0007 to 0012 and control migrations 0009
  to 0014: `ariesd upgrade` takes a dump first, and v0.11.0's `ariesd`
  refuses the schemas after them.
- Messages between sessions, to a session, a role (`@admins`, the new
  `@coordinators`, `@harness:NAME`) or a topic, and subscriptions to
  topics (`send`, `subscribe`, `aries admin coordinator`; PRs 475, 476,
  480, 483, 497). The event log keeps principals' handles and a
  stand-in for each machine (`record_machine:`, default `hash`; PRs
  489 to 491, 493); an archived project is read-only, and `ariesd
  export` dumps one whole (PR 481).
- Breaking: make each CI principal a service before upgrading, since a
  person's principal is refused a ci gate's report from the session
  `ci` (PR 519); `aries` refuses the sessions `cli` and `ci` under an
  agent harness (PRs 496, 508, 522); a claim or lock is renewed and
  released only by its holder (PR 494); a parent closes after its
  children (PR 524); machine names become stand-ins unless
  `record_machine: name`.
- The guard holds an agent's pushes to the checkout's origin and reads
  its policy from origin's server (PRs 488, 495, 516); rerun `aries
  setup AGENT --write`. Over HTTPS, `aries` goes through an HTTP
  `CONNECT` proxy (PR 562), and new connections are rate-limited per
  address (PR 478). `gitlab` and `oidc` workload kinds, a `forge:`
  setting and GitLab in `aries prs merges` (PRs 500, 509, 521).
  `aries land` says `already landed` for a commit reported before.
  The documentation is published as a site, with diagrams in light and
  dark versions chosen by the reader's color scheme (PRs 517, 525, 566).
- Fix: a write whose `COMMIT` went unanswered but applied is measured
  as any committed write; one ariesd cannot resolve is counted by
  `aries.store.commits.unresolved`.
- Notes: [docs/releases/v0.12.0.md](docs/releases/v0.12.0.md).

## v0.11.0 (2026-12-10)

- Protocol 13, accepting 12: v0.10.0's `aries` keeps working against a
  v0.11.0 server, v0.8.0's and v0.9.x's (protocol 11) are refused, and
  `aries` v0.11.0 needs a v0.11.0 server; upgrade `ariesd` first, then
  the clients. `start` takes `force` and `reason`. Project migrations
  0005 and 0006: `ariesd upgrade` takes a dump first, and v0.10.0's
  `ariesd` refuses the schema after them. No control migration.
- Harnesses that share a principal stop stepping on each other: inbox
  items are acknowledged per session, capped by the new `limits:
  acks_per_item` (default 64) (PRs 463, 471), and `start --take`
  refuses a live claim of another harness without `--force --reason`,
  telling the holder (PR 470). Codex's SessionStart hook matches
  `fork`, and its prime hook takes `CODEX_THREAD_ID` (PRs 465, 466).
- The guard denies printing the session key and reading `~/.ssh`,
  allowing a presence test, and Claude Code's coarse rules add
  `Read(//**/.ssh/**)` and `Read(//proc/**/environ)` (PRs 464, 469);
  its hook now fails closed. Rerun `aries setup AGENT --write`.
  Cursor, Gemini CLI and Codex guard adapters ship with their hooks
  off. `aries doctor` and a setup page for each harness are new.
- The journal names principals by handle (decision 97); a server set up
  before needs `/var/lib/aries/telemetry`. `ARIES_PRIVATE_KEY` is read
  as a key (decision 104). Stop the dispatcher before upgrading: run
  slots are each principal's.
- Notes: [docs/releases/v0.11.0.md](docs/releases/v0.11.0.md).

## v0.10.0 (2026-12-03)

- Protocol 12, accepting 11: v0.8.0's and v0.9.x's `aries` keep working
  against a v0.10.0 server, v0.7.0's (protocol 10) is refused, and
  `aries` v0.10.0 needs a v0.10.0 server; upgrade `ariesd` first, then
  the clients. Control migration 0008 adds organization memory: `ariesd
  upgrade` takes a dump first, and v0.9.1's `ariesd` refuses the schema
  after it. No project schema changes.
- Organization memory, on a server of many projects: the person-only
  org-admin role (no keys, principals or upgrades) and a project
  audience (PRs 384, 385); the read-only `org` tool, `aries org` and
  `aries admin memory`, with the MCP schema budget raised from 3,000 to
  3,100, measured at 3,032 (PR 387). `prime` shows pinned notes to a
  granted project only (PR 388). The audience starts empty.
- The server workflow floor: `aries admin workflow set FILE --server`,
  which a project may add to and may not loosen, merged into a new
  issue at create (PRs 388, 389). An issue already created is unchanged.
- Notes: [docs/releases/v0.10.0.md](docs/releases/v0.10.0.md).

## v0.9.1 (2026-12-03)

- A security patch of v0.9.0. Protocol 11, accepting 10, unchanged:
  v0.9.0's `aries` and `ariesd` work against v0.9.1's, in either
  direction, except that `aries admin principal add --kind agent` needs a
  v0.9.1 `aries` and server. Control migration 0007 widens the principal
  kinds: `ariesd upgrade` takes a dump first, and v0.9.0's `ariesd`
  refuses the schema after it.
- A human gate is decided by the principal's kind, which the server reads
  from the control store, not by the session the client sends: an agent
  principal (new, owned by a person, with a key of its own) is refused
  every human gate and CI gate report, and a service every human gate. An
  agent that still uses a person's key is that person (PR 374).
- `install-server.sh` no longer runs a file `aries` can replace as root,
  or follows a link `aries` planted when it makes a directory, and
  `/opt/aries` is made `root:root` first (PRs 375, 377, 379).
- A workload provider's failure is logged escaped on one line, closing
  CodeQL's log-injection alert 4 (PR 380).
- Notes: [docs/releases/v0.9.1.md](docs/releases/v0.9.1.md).

## v0.9.0 (2026-12-02)

- Protocol 11, accepting 10, unchanged: v0.8.0's `aries` and v0.8.0's
  `ariesd` work against v0.9.0's, in either direction, and `aries` needs
  no upgrade to use a v0.9.0 server. No schema change: no migration.
- `ariesd upgrade` dumps the database before a release that migrates it,
  or takes a `--dump FILE` and refuses without one, and `upgrade --check`
  lists the migrations that release would run; new `ariesd migrations`.
  `ariesd control invite` gives a server's only admin a sign-in identity.
- The dispatcher's after-merge sweep reworks PRs that conflict or fail
  their required checks after handoff (experimental, `aries dispatch`).
- Fixes: provider files for sign-in go under `/etc/aries/login/` and the
  refusal says so when AppArmor denies one; `ariesd-serve` may read its
  own AppArmor label (PR 369); Go 1.27.4 (GO-2026-6859).
- Notes: [docs/releases/v0.9.0.md](docs/releases/v0.9.0.md).

## v0.8.0 (2026-10-27)

- Protocol 11, accepting 10: v0.7.0's `aries` keeps working against a
  v0.8.0 server, v0.6.0's is refused, and `aries` v0.8.0 needs a v0.8.0
  server; upgrade `ariesd` first. Migration 4 adds the `briefs` table.
- Briefs stored on the issue they start, through the CLI-only op
  `brief` (`aries dispatch brief --record`), joined to the claim the
  started session takes; a session never briefs itself.
- One close-readiness rule for close, finish and the closing pass, and
  every op held to an offline rule by a test; no behavior change but
  `inbox` with `ack` offline saying it was not queued.
- Notes: [docs/releases/v0.8.0.md](docs/releases/v0.8.0.md).

## v0.7.0 (2026-10-22)

- Protocol 10, accepting 9: v0.6.0's `aries` keeps working against a
  v0.7.0 server, v0.5.0's is refused, and `aries` v0.7.0 needs a v0.7.0
  server; upgrade `ariesd` first. Migration 3 adds a price's tier.
- Prices by prompt length (Haiku 5.5 over 100,000 tokens); ariesd
  instruments for flow, closes, waits and the ready queue; Sextant's
  cost by account, with alert rules and a dashboard.
- Experimental, CLI only: `aries dispatch`, `aries outcome` and `aries
  guard`, a policy hook every Claude Code session can run. Also `aries
  prs merges` (read only), `aries setup pull-job` and a reworked help,
  which deprecates `admin principal add --key` for `--pubkey`.
- Breaking: `aries dispatch run` needs `.aries/guard.yaml`.
- Notes: [docs/releases/v0.7.0.md](docs/releases/v0.7.0.md).

## v0.6.0 (2026-10-20)

- Protocol 9, accepting 8: v0.5.0's `aries` keeps working against a
  v0.6.0 server, and `aries` v0.6.0 needs one; upgrade `ariesd` first.
  No schema change.
- The HTTPS key proof is bound to the TLS session where `ariesd`
  terminates TLS (finding K-2), and `handoff` settles acceptance items.
- Cost per outcome, the gates that hold an issue in `blocked` and
  `show`, `aries watch --events`, and Sextant X0, built from source.
- Breaking: `cache_write` in `aries.usage.tokens` is now the
  five-minute cache write alone, beside `cache_write_1h`.
- Notes: [docs/releases/v0.6.0.md](docs/releases/v0.6.0.md).

## v0.5.0 (2026-10-17)

- The first release as Aries, and a fresh start: new names for every
  binary, file, variable and path, a new release signing key and a new
  license (AGPL-3.0-only). Breaking: nothing carries over from v0.4.0;
  reinstall `aries` and set up a new server.
- Postgres replaces Dolt; the schema and the migrations begin again.
- Many projects on one server, HTTPS as the primary transport (SSH off
  unless turned on), keys that end, gates, dates and locks, work
  offline, and observability. Sign-in, tokens and service principals
  ship off unless configured, reviewed in 1.x.
- A project's workflow: default acceptance items, closed means landed,
  `aries land`, review and approval gates and a close-out checklist.
- The protocol is settled at 8 and spoken alone; from v0.5.0 a protocol
  change keeps accepting the version before.
- Notes: [docs/releases/v0.5.0.md](docs/releases/v0.5.0.md).

## v0.4.0 (2026-10-09)

- Scoped memory with `recall`, `prime` and a secrets lint.
- Prices, `aries cost` and the `cost` tool; `aries log` hours and
  subscription plans with amortized cost.
- Notes: [docs/releases/v0.4.0.md](docs/releases/v0.4.0.md).

## v0.3.0 (2026-10-09)

- Token usage stored and attributed to issues and accounts, captured
  from Claude Code with `aries usage --hook`.
- Files tied to issues, and the live board, `aries tui`.
- A multi-session soak test, and `claim.release` events.
- Notes: [docs/releases/v0.3.0.md](docs/releases/v0.3.0.md).

## v0.2.2 (2026-10-08)

- Seventeen minor findings from the Go review fixed; a test-only fix
  that keeps Dolt's metrics sender from outliving test servers.
- Notes: [docs/releases/v0.2.2.md](docs/releases/v0.2.2.md).

## v0.2.1 (2026-10-08)

- Seven bugs found in the Go review fixed.
- The README split into guides, with deployment examples.
- Notes: [docs/releases/v0.2.1.md](docs/releases/v0.2.1.md).

## v0.2.0 (2026-10-07)

- Claims with leases, epochs and a server reaper; the agents registry
  and `who`; the inbox, server push and structured handoffs.
- Idempotency keys, acceptance checklists and similar issues; `setup
  --all` and SessionStart hooks for every harness; servers behind
  Google Cloud IAP; a one-line install script.
- Security fixes: other principals' text treated as untrusted data,
  only the holder or an admin may change a held issue, and limits plus
  a Dolt account check in the server.
- Notes: [docs/releases/v0.2.0.md](docs/releases/v0.2.0.md).

## v0.1.0 (2026-10-07)

- The first release: the design, the issue store on Dolt, the server
  with its SSH transport, the issue CLI, bd import and export, the MCP
  server, `prime`, `start`, `finish`, `handoff`, `digest`, and signed
  releases with `upgrade`.
- Notes: [docs/releases/v0.1.0.md](docs/releases/v0.1.0.md).
