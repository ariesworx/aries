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

- is created 0600 in a 0700 directory, and nothing is written into it;
- is refused if it is a symbolic link or anything but a regular file:
  it is neither touched nor read;
- is touched by the guard's hook after the hook has printed its
  decision, and the hook ignores any failure, so a heartbeat never slows
  or changes a decision. The guard package itself is unchanged and
  opens no connection;
- is matched to `aries mcp` by the hook payload's `session_id`, which is
  the `CLAUDE_CODE_SESSION_ID` that `aries mcp` takes as its session;
- is removed by `aries mcp` when it starts, once it has gone untouched
  for 7 days.

**Until a session's heartbeat has been seen, it renews as before.** A
harness without these hooks (Codex, Gemini CLI, Cursor), a Claude Code
project where setup was not run, and a session named by `ARIES_SESSION`
(whose id is not the hook payload's) are all unchanged: their claims
renew while the process lives. Only a session whose hooks have proven
they report its work is held to the window.

**The heartbeat is the agent's to write.** It lives in the user's data
directory, and an agent with a shell can touch it. That lets an agent
keep its own claims alive, and nothing else: it cannot touch another
principal's claims, and it gains nothing it could not have by making an
aries call every few minutes. The window is a liveness signal for
well-behaved sessions, not a security boundary.

## A long foreground command

A command the agent waits on makes no tool call while it runs. Claude
Code caps a foreground Bash call at 10 minutes, and the guard's
PreToolUse touches the heartbeat when the call starts. The least window
a server may set is 15 minutes, and the lease adds 15 more after the
last renewal, so a foreground command never costs a claim.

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
- Activity: option A. The heartbeat is `internal/activity`, touched by
  `aries guard --hook` (Claude Code's form only) and by
  `aries usage --hook` on Stop and SubagentStop, and read by `aries mcp`
  through `mcpserver.Options.Heartbeat`. Without a heartbeat, the
  session renews as before.
- Setting: `limits: mcp_idle`, default `30m`, from `15m` to `1d`.
- Claims from the CLI: unchanged.
- Wording: the reaper's `claim.lost` and `prime`'s "lost claim" line
  say to start the issue again before writing to it.
