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

## v0.11.0 (unreleased)

- Protocol 13, accepting 12: v0.10.0's `aries` keeps working against a
  v0.11.0 server, v0.8.0's and v0.9.x's (protocol 11) are refused, and
  `aries` v0.11.0 needs a v0.11.0 server; upgrade `ariesd` first, then
  the clients. `start` takes `force` and `reason` (`StartArgs.Reason`).
  Project migrations 0005 and 0006 (each session's client, then
  per-session inbox acknowledgements): `ariesd upgrade` takes a dump
  first, and v0.10.0's `ariesd` refuses the schema after them. No
  control migration.
- `start --take` refuses a live claim held by another harness unless
  `--force` is given with a reason (PR 470). The holder gets
  `claim.lost`, and its later writes are refused naming the taker. A
  protocol 12 client is not refused. The journal names principals by
  handle. `ARIES_PRIVATE_KEY` is read natively (decision 104).
- The guard denies printing the session key and reading `~/.ssh`.
  A presence test (`-n`, `-z` or `-v` in `[`, `[[` or `test`, and
  `${NAME:+word}` as that test) is allowed; printing, comparing, a
  substring, a length, an assignment and passing the value on stay
  denied (PR 469). Claude Code's coarse rules deny
  `Read(//**/.ssh/**)` and `Read(//proc/**/environ)`. Cursor, Gemini
  CLI and Codex adapters ship with their hooks off until the cloud
  image pins a release that accepts the new `--hook` values. Setup
  pages for each harness, and `aries doctor`.
- Inbox acknowledgements are capped by `limits: acks_per_item`
  (default 64). The ack that reaches it marks the item read for every
  session and deletes the rows; nothing is refused. A new session
  counts read an item another session acked before it started (PR 471).
- The end-to-end suite over HTTPS runs beside the rest (`e2e-https`).
  `test` waits for `go-test` and `e2e-https` and fails unless both
  succeeded, so `lint` and `test` stay the required checks (PR 451).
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
