@AGENTS.md

## Claude Code specifics

- This file only imports `AGENTS.md`; put shared guidance there.
- Claude Code sets `CLAUDE_CODE_SESSION_ID`, so `aries` and `aries mcp` run
  from a session take it as their session id; `ARIES_SESSION` wins if
  set (`internal/client/session.go`).
- This repository commits no `.aries.yaml` (`.gitignore` keeps it out):
  a contributor who dogfoods Aries keeps their own, untracked, at the top
  of their main checkout, and `aries` in a worktree under
  `.claude/worktrees` reads that one. Without it, `aries setup
  claude-code` finds none and refuses. Try setup changes in a scratch
  repository that has one, with `aries -C DIR setup claude-code`; it only
  prints unless given `--write`.
- `aries prime --hook` is Claude Code's SessionStart hook, and
  `--hook=AGENT` the other harnesses'. It always exits 0, prints nothing
  outside an Aries repository, and otherwise prints one JSON document in
  the harness's format (`Agent.HookOutput`), turning any error into a
  one-line note. Keep it that way (`internal/cli/agent.go`).

<!-- aries:begin -->
## Issue tracking: aries
Track work with the `aries` MCP tools, never the `aries` command in a shell: a tool call needs no permission prompt, returns typed results and carries this session's identity. They load only in a session started in this repository's checkout (or set up with `aries setup claude-code --global --dir`). No aries tools? Run `aries doctor`; if aries works, use `aries --json` (`aries help agent`); else stop, relay its fix.
Call `prime` when a session starts, unless its output is already in context; then `start` takes an issue. End with `handoff` and state `done`; use `finish` only where nothing waits on a check, a review or a person.
<!-- aries:end -->
