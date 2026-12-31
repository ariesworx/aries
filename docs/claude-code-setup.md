# Claude Code

Setup, the worker key, the session variables and the guard for a
Claude Code agent. The shared rules are in [Agents](agents.md).
Names in the commands (`alice`, `alice-cloud-worker`) are examples.

## Setup

From a checkout that has a [`.aries.yaml`](cli.md#connect-a-repository):

```sh
aries setup claude-code
aries setup claude-code --write
```

| File | Holds |
|---|---|
| `.mcp.json` | the MCP server: command `aries`, args `mcp`, `ARIES_HARNESS=claude-code` |
| `CLAUDE.md` | the pointer block between `<!-- aries:begin -->` and `<!-- aries:end -->` |
| `.claude/settings.json` | SessionStart (`aries prime --hook`), the usage hooks, and the guard |

Commit those files. Claude Code asks each person to approve the
project's MCP server the first time the project opens.

Claude Code loads `.mcp.json`, and the `aries` tools with it, only in
a session started in this checkout. A cloud session opened on more
than one repository starts in their parent directory and loads no
repository's `.mcp.json`. Start it on this one repository, or set the
environment up with `aries setup claude-code --global --dir CHECKOUT
--write` ([One checkout for every
session](agents.md#one-checkout-for-every-session---global---dir)).
`aries setup claude-code --check` says so after the files it finds.
The pointer block says it too. An agent without the tools follows the
block's fallback: run `aries doctor`, and use `aries --json` only
where it says aries works. The proxy, the git author, Postgres tests
and pull requests are in [Agents in Claude Code cloud
sessions](agents.md#agents-in-claude-code-cloud-sessions).

## Sign in

An agent signs in with a key. `aries login` is for a person.

In this example every cloud harness uses one principal,
`alice-cloud-worker`. Each vendor environment has its own key on that
principal, so one vendor's key can be revoked alone. The Grok key is
the one [Agents in Cursor and Grok cloud
sessions](agents.md#agents-in-cursor-and-grok-cloud-sessions) records.
Claude Code gets a different key. An admin registers it. An agent
cannot.

```sh
ssh-keygen -t ecdsa -b 384 -N '' -f ~/.ssh/aries_claude
aries admin principal add alice-cloud-worker --kind agent --owner alice
aries admin key add alice-cloud-worker ~/.ssh/aries_claude.pub --expires 90d
```

Where the principal already exists, skip `principal add`
and run `key add` for `alice-cloud-worker`.

A workstation starts Claude Code with `ARIES_KEY_FILE` set to that
private key. A Claude Code cloud environment uses the same wrapper as
Grok, [`scripts/cloud-aries.sh`](../scripts/cloud-aries.sh): set
`AWX_ARIES_KEY_B64` to the base64 of this key, and
`AWX_ARIES_KEY_FINGERPRINT` to the fingerprint `key add` printed. The
wrapper checks the key and exports it as `ARIES_PRIVATE_KEY`, writing
no key file. The two `AWX_` variables are this repository's wrapper's
input alone, not another name for the key: `aries` itself reads only
`ARIES_PRIVATE_KEY` (or `ARIES_KEY_FILE`), so an environment without
the wrapper sets `ARIES_PRIVATE_KEY` directly
([Variables](setup.md#2-variables)). Hooks do not read the MCP entry, so the variable has to be in the
environment the harness starts in
([Where each harness gets the variable](agents.md#where-each-harness-gets-the-variable)).

`aries whoami` names the principal and the key file.

## Session and harness

| Variable | Set for | What aries reads |
|---|---|---|
| `CLAUDE_CODE_SESSION_ID` | shell commands and `aries mcp` | the session id. `CLAUDE_SESSION_ID` is the older spelling |
| `ARIES_HARNESS` | the MCP entry, value `claude-code` | the harness name |
| `CLAUDECODE` | the agent, and a person's IDE terminal | nothing as a session. It is not a marker |

`ARIES_SESSION`, when it is a session id, wins. The server accepts
`start --force` and a gate's pass only from the session `cli`, so an
agent's command keeps the harness id.

## Guard

Installed. `aries setup claude-code --write` adds a PreToolUse hook,
matcher `Bash|Edit|Write|NotebookEdit`, command `aries guard --hook`,
timeout 5 seconds, `"onFailure": "block"`, and the coarse
`permissions.deny` copy of
[`.aries/guard.yaml`](../.aries/guard.yaml). The command prints aries's
JSON only when aries exits 0 and the output is empty or one JSON
object. Otherwise it denies in a repository that has the policy or a
`.aries.yaml`. A Claude Code deny rule still wins over a hook allow.
A session's policy is read from origin's server at its start; a
checkout with no `remote.origin.url`, or a git configuration that
breaks that read, gets its file writes and pushes denied until a
person repairs it (Troubleshooting, below). The policy and the fixes are in [The
guard](agents.md#the-guard-claude-code).

An agent's worktree goes at `wt/ID` under the main checkout's top
([A worktree](setup.md#a-worktree)), where the guard allows making it,
editing in it, committing, pushing and removing it. Under
`.claude/worktrees`, the path the harness uses for its own subagents,
the guard's `.claude/**` rule refuses `git worktree add` and writes
made from the main checkout (it exempts a real linked worktree only
for a call made inside it), and the coarse copy's `Edit(.claude/**)`
refuses edits there from the main checkout. Push with
`git -C wt/ID push -u origin BRANCH`, or after a `cd wt/ID` in a call
of its own; the guard refuses `git push` after a `cd` in the same
command.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| No aries tools | The session did not start in this checkout, or the MCP server is not approved | Start on this repository alone, then approve `.mcp.json` |
| `prime` names a person | `ARIES_KEY_FILE` is unset for the MCP server or the hooks | Start the harness with the variable set |
| `who` shows the hook and the tools as two sessions | `ARIES_SESSION` was set for one of them | Leave it unset. `CLAUDE_CODE_SESSION_ID` names both |
| Every edit is denied | `aries guard --hook` exited non-zero | `version` and `guard` still run when a cloud key is refused. Read the last line of `~/.cache/aries/cloud-key.log` |
| Every edit and push is denied, and the session's first line begins "aries guard: writes and pushes denied" | The checkout has no `remote.origin.url`; its or your git configuration has a setting the guard does not trust, or one that broke the read of origin while origin answers without it; or origin was too slow or answered with what cannot be used ([The guard](agents.md#the-guard-claude-code)) | Add the origin, or remove the setting the line names or that git's quoted words point to, then start a new session |
| The same, naming a remote such as `remote.alice/fork.url`, or saying origin's url "has no / or :" | A remote whose name holds a `/` or a `:`, which git could take for origin's url; or an origin that is a bare relative path (`aries.git`) or a UNC path written with `\` | Rename the remote (`git remote rename alice/fork alice-fork`), or give origin a url or path with a `/`, then start a new session |
