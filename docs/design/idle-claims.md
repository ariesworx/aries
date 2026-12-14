# Idle claims: letting a stalled session's claim lapse

Design, 14 December 2026, decided the same day (ar-zihdauo2). Built: see
[As built](#as-built).

## The problem

`aries mcp` renews every claim its session took once a minute
(`internal/mcpserver`, `RenewEvery`) for as long as its process lives.
A Claude Desktop session that stops mid-turn keeps that process: on a
model API error, at a usage limit, or when a person walks away. So it
keeps renewing. The issue stays in progress and out of everyone's
`ready` for as long as the session stays open, with no handoff and
perhaps with work that was never pushed. Until now, step 6 of the
project's workflow covered this by hand: stop early with a partial
handoff. A session that has stalled cannot do that.

## What lapses, and how

`aries mcp` keeps renewing only while its session is at work.

- **At work** means the session made an aries tool call, or its
  harness's hooks saw it at work, within the **idle window**: the
  server's `mcp_idle`, 30 minutes by default.
- **Past the window**, `aries mcp` sends no renewal. The claim's
  15-minute lease runs out. The server's reaper ends the claim, returns
  the issue to `open` and tells the session in its inbox with
  `claim.lost`. That inbox item says "start it again before writing to
  it; if another holds it, stop work on it". When the session resumes,
  `prime` lists the issue under "lost claim" with the same advice.
  Every tool result's `inbox: N new` line points it at the item.
- **Work again** renews again at the next tick, within a minute. If the
  lease has not yet run out, the claim is kept and nothing is said. The
  issue is lost only after at least the window plus the lease with no
  work: 45 minutes by default.
- **Presence goes too.** A session renewing nothing also drops out of
  `who` once its registry row is no longer touched, which is right for
  a session that has stopped.
- **Its outbox is still delivered.** When the session is idle and its
  outbox holds writes made while the server was away, the renewal tick
  still opens a connection. The new connection sends those writes first
  and renews nothing, so a stalled session's queued handoff still
  arrives once the server is back.

Nothing new is stored on the server and no event is added. The lapse is
the existing lease running out, with its existing history
(`claim.lapsed` on a late handoff, the takeover line in `start` and
`show`).

## What counts as activity

The decision was A of these:

| | Activity | Cost |
|---|---|---|
| **A** (chosen) | Any aries tool call, and a heartbeat that the hooks `aries setup claude-code` already installs touch: the guard's PreToolUse (Bash, Edit, Write, NotebookEdit) and the usage hook on Stop and SubagentStop | No new hook. A long stretch of only reads (Read, Grep) with no edit, command, aries call or end of a turn does not count. In practice a session goes no more than minutes like that |
| B | A new PostToolUse hook on every tool | Exact, but it starts a process for every tool call and changes what setup writes, the repository's `.claude/settings.json` among it |
| C | Aries tool calls only | No hooks, but an agent can go an hour without one, so the window would have to be hours |

**The heartbeat** is an empty file per session in aries's data
directory, `activity/SESSION`. Its modification time is the last time
the session was seen at work (`internal/activity`). The file:

- is created only by the guard's hook, 0600 in a 0700 directory, with
  nothing written into it. The usage hook at the end of a turn sets the
  time of a heartbeat that is already there and creates none;
- is created only in an aries project, one with a `.aries.yaml`, since
  those are the sessions `aries mcp` renews for. Outside one (a
  directory added to the session, `/tmp`), the hooks set only a
  heartbeat already there, so work there still counts. Where `-C` names
  the session's checkout (`--global --dir`), the guard judges by it, as
  it does for its policy;
- is touched and read only while the data directory and `activity/` are
  the user's alone (owned by them, with no access for group or others),
  by the same check as the outbox's. A heartbeat that is a symbolic
  link, is anything but a regular file, or that others may write is
  neither touched nor read;
- is read, when it is dated after now (a clock stepped back, a file set
  ahead), as touched when `aries mcp` first saw that date. With no touch
  since, it goes stale one window later, though its date is still
  ahead. A touch gives a new date, which counts from when it is seen;
- is touched by the guard's hook after the hook has printed its
  decision, and the hook ignores any failure, so a heartbeat never slows
  or changes a decision. The guard package itself is unchanged and
  opens no connection;
- is matched to `aries mcp` by the hook payload's `session_id`, which is
  the `CLAUDE_CODE_SESSION_ID` that `aries mcp` takes as its session;
- is removed by `aries mcp` when it starts, once it has gone untouched
  for 7 days.

**Only the guard creates the heartbeat.** The guard sees every shell
command and file edit, so a session with the guard is marked at work by
each of them, the start of a long foreground command included. Without
the guard, only the end of a turn would mark the session. Then a turn
that ran commands for longer than the window, with no aries call, would
lose its claim mid-work. `aries setup claude-code --global` without
`--dir` installs the usage hooks but not the guard. A session set up
that way never gets a heartbeat, and renews as before. With `--dir DIR`
it installs the guard too, and is held to the window.

**Until a session's heartbeat has been seen, it renews as before.** That
covers a harness without these hooks (Codex, Gemini CLI, Cursor), a
Claude Code project where setup was not run or ran with `--global` and
no `--dir`, and
a session named by `ARIES_SESSION`, whose id is not the hook payload's.
Their claims renew while the process lives. Only a session whose guard
has proven it reports its work is held to the window.

**After `/clear`.** Claude Code starts a new session id when the
conversation is cleared, and its hooks then report that id. `aries mcp`
keeps the process's id, or picks up the new one where it reads a
recorded id. This was not tried in a cloud session. Where it keeps the
old id, the old heartbeat goes stale, but the process's own tool calls
still count as work. A cleared conversation that makes no aries call for
the window lets the old claims lapse, which is right: it no longer knows
it holds them.

**The heartbeat is the agent's to write.** It lives in the user's data
directory, and an agent with a shell can touch it. That lets an agent
keep its own claims alive, and nothing else: it cannot touch another
principal's claims, and it gains nothing it could not have by making an
aries call every few minutes. The window is a liveness signal for
well-behaved sessions, not a security boundary.

## A long foreground command

A command the agent waits on makes no tool call while it runs. Claude
Code gives a foreground Bash call 2 minutes unless the call asks for
more, and by default it may ask for at most 10 minutes. The guard's
PreToolUse touches the heartbeat when the call starts. The least window
a server may set is 15 minutes, and the lease adds 15 more after the
last renewal, so with those defaults a foreground command never costs a
claim. `BASH_MAX_TIMEOUT_MS` can raise the most a call may ask for. A
command allowed to run longer than the window plus the lease, 45
minutes by default, can lose the claim. The server's operator can raise `mcp_idle` for such
work.

A session that ends its turn to wait on a background task, with no tool
call, for longer than the window loses its claim. It is told
(`claim.lost`, `prime`) and starts the issue again. The workflow already
says to wait in the foreground.

## The setting

`mcp_idle` is a server limit: `limits: mcp_idle` in ariesd's config,
from `15m` to `1d`, default `30m`, with a row in
[server.md's Limits table](../server.md#limits). The server sends it on
every renewal, in a new result field, `ClaimsResult.idle`. A client
ignores a result field it does not know, so this needs no protocol
bump. `aries mcp` ignores a value outside the bounds or one that does
not parse. Against an older server, which sends none, it takes `30m`.

The alternative was a setting on the client (`.aries.yaml` or a
variable). It was set aside because it is per machine, and the operator
who sees issues held by stalled sessions would have nothing to set.

## What is unchanged

- **Claims a person takes from a terminal:** 8 hours, `aries away`, no
  renewer. They have nothing to stop.
- **Claims an agent takes with the `aries` command in a shell,** without
  MCP: no renewer either, so the window does not apply.
- **The lease, its reaper and `claim.lost`:** only the reaper's message
  is reworded.

## As built

14 December 2026, as decided by the maintainer the same day:

- Mechanism: in `aries mcp` alone (`Server.atWork`, `Renew`). The server
  only sends `mcp_idle` on each renewal (`proto.ClaimsResult.Idle`, a
  result field, so no protocol bump). The bounds and default are
  `proto.DefaultMCPIdle`, `MinMCPIdle` and `MaxMCPIdle`, shared by the
  server's validation and the client.
- Activity: option A. The heartbeat is `internal/activity`. It is
  created and touched by `aries guard --hook` (Claude Code's form only),
  touched when it is already there by `aries usage --hook` on Stop and
  SubagentStop (created in an aries project only), and read by `aries mcp`
  through `mcpserver.Options.Heartbeat` (`cli`'s `mcpHeartbeat`). Both
  check the directories with `offline.Private`. Without a heartbeat, the
  session renews as before.
- Review changes on the PR, the same day:
  - Only the guard creates the heartbeat (`activity.Touch` against
    `Mark`), for `--global` without `--dir`.
  - An idle session still dials for its outbox (`Renew`).
  - The directories' owner and mode are checked. A heartbeat dated
    after now counts from when `aries mcp` first saw that date
    (`futureBeat`), so a stall costs at most one window.
  - The hooks create it only in an aries project, and outside one set
    only a heartbeat already there. The guard judges by `-C` where it is
    given.
  - Windows device names are refused as session ids.
  - The server sends `mcp_idle` whole (`30m`, `1h30m`, `1d`).
- Setting: `limits: mcp_idle`, default `30m`, from `15m` to `1d`.
- Claims from the CLI: unchanged.
- Wording: the reaper's `claim.lost` and `prime`'s "lost claim" line
  say to start the issue again before writing to it.
