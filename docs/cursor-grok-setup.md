# Cursor and Grok

Setup, the worker key, the session variables and the guard plan for
Cursor and for a Grok Build cloud agent. The cloud steps below give a
Grok Build environment the principal, the key and the MCP server. What
the wrapper does, and this repository's fingerprint, are in
[Agents in Cursor and Grok cloud sessions](agents.md#agents-in-cursor-and-grok-cloud-sessions).
Names in the commands (`alice`, `alice-cloud-worker`) are examples.
On this repository the principal is `edward-cloud-worker`. This
environment has its own key on that principal. Claude Code, Gemini CLI
and Codex each get a key of their own.

The IDE's files are what `aries setup cursor --write` writes:
[`.cursor/mcp.json`](../.cursor/mcp.json),
[`.cursor/rules/aries.mdc`](../.cursor/rules/aries.mdc) and
[`.cursor/hooks.json`](../.cursor/hooks.json). A Grok Build cloud agent
does not read the MCP file. Section 4 is how it gets the server.

## 1. Make a principal and a key

An admin does this on their own machine. An agent cannot add a
principal ([Agent principals](server.md#agent-principals)).

Make an unencrypted ed25519 key. Give the file its own name, not a
default identity such as `id_ed25519`
([Give an agent its own identity](agents.md#give-an-agent-its-own-identity)):

```sh
ssh-keygen -t ed25519 -N '' -f ~/.ssh/aries_cloud_worker
```

Add a principal of kind `agent`, owned by the person who sponsors it,
then register the public key with an end
([Agents in Claude Code cloud sessions](agents.md#agents-in-claude-code-cloud-sessions)):

```sh
aries admin principal add alice-cloud-worker --kind agent --owner alice
aries admin key add alice-cloud-worker ~/.ssh/aries_cloud_worker.pub --expires 90d
```

`key add` prints the fingerprint. The same `SHA256:…` value is the
second field of:

```sh
ssh-keygen -lf ~/.ssh/aries_cloud_worker.pub
```

Record it. The environment's fingerprint secret must match it. The
private key stays on this machine, mode 0600. The server keeps the
public half only.

## 2. Set the environment secrets

Set these on the Grok environment. A variable reaches sessions started
after it is set. The private key is a secret: it belongs in the
dashboard, and stays out of the repository, a commit, an issue and a
log.

The base64 of the private key is `AWX_ARIES_KEY_B64`:

```sh
# Linux
base64 -w0 < ~/.ssh/aries_cloud_worker
# macOS
base64 -i ~/.ssh/aries_cloud_worker | tr -d '\n'
```

A value that is the PEM itself, beginning with `-----BEGIN` after
trimming, is accepted. The key log then says to switch it to base64
([What the environment sets](agents.md#what-the-environment-sets)).

| Name | Required | Holds |
|---|---|---|
| `AWX_ARIES_KEY_B64` | to sign in | the base64 above, or the PEM |
| `AWX_ARIES_KEY_FINGERPRINT` | recommended | the `SHA256:…` fingerprint from the previous step. Unset skips the check; set, the wrapper refuses a different key |
| `GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL` | to commit | the person the work is under. Set the author alone ([a Claude Code cloud session](agents.md#agents-in-claude-code-cloud-sessions)) |

The environment provides no personal key as a default SSH identity.
Leave `~/.ssh/id_ed25519`, and the other default identity names, with
no key
([What the repository installs](agents.md#what-the-repository-installs)).

## 3. Append the dashboard scripts

The dashboard environment already has an install script and a start
script. Append these lines to those scripts.
[`.cursor/environment.json`](../.cursor/environment.json) is these two
lines and nothing else. It is the aries layer. Pointing the environment
at that file alone drops the snapshot the dashboard already has.

Install:

```sh
sh /agent/repos/aries/scripts/cloud-agent-install.sh
```

Start:

```sh
[ ! -x /usr/local/libexec/aries-cloud/start ] || /usr/local/libexec/aries-cloud/start
```

The bracketed test exits 0 when the helper is not in the image yet, so
the start line is safe before the first build that installs it.

The installer then prints that `/usr/local/libexec` is not on `PATH`
and shows an `export` line. Leave that directory off `PATH`. A shell
that runs `/usr/local/libexec/aries` never enters the wrapper, so it
never sees the cloud key. Agents run `/usr/local/bin/aries`
([What the repository installs](agents.md#what-the-repository-installs)).

`.aries.yaml` is not committed. Confirm
`/usr/local/share/aries-client.yaml` names this project: its `project:`
field is the project's UUID
([Connect a repository](cli.md#connect-a-repository)). The wrapper
copies that file into the checkout it selects, when the checkout has
no `.aries.yaml` yet. A `.aries.yaml` already in the checkout is left
alone, so check that file's `project:` too
([What the environment sets](agents.md#what-the-environment-sets)).

## 4. Add the MCP server

A Grok Build cloud agent does not read
[`.cursor/mcp.json`](../.cursor/mcp.json). That file is what the Cursor
IDE loads. In Grok Build's Add MCP server dialog:

| Field | Value |
|---|---|
| Add to | Team mcp.json |
| Name | `aries` |
| Transport | stdio |
| Command | `aries` |
| Args | `mcp` |
| env | `ARIES_HARNESS` = `cursor` |

`aries` on `PATH` is the wrapper. Where the environment lists allowed
commands, include `aries`.

The MCP process starts with working directory `/agent`. The wrapper
passes `-C` for `/agent/repos/<repo>` when that directory is the one
checkout under `repos` whose `.aries.yaml` exists, or for
`ARIES_PROJECT_DIR` when that is set
([MCP in a cloud agent](agents.md#mcp-in-a-cloud-agent)). An
environment whose `aries` is not the wrapper has no aries tools.

Cloud agents do not run `sessionStart`. The rule in
[`.cursor/rules/aries.mdc`](../.cursor/rules/aries.mdc) tells the agent
to call `prime`. [`.cursor/hooks.json`](../.cursor/hooks.json) registers
`sessionStart` (`aries prime --hook=cursor`) and no other hook. The
pinned client, v0.10.0, accepts that flag.

The guard adapter is built. `aries guard --hook=cursor` reads Cursor's
payloads and answers with the same policy as Claude Code's guard, and
the setup writer can put that command on `beforeShellExecution` and on
`preToolUse` for Write and Delete
([Prime, and the guard](agents.md#prime-and-the-guard)). Setup does not
install those hooks, and the committed file does not carry them. The
image pins v0.10.0 (`version=` in
[`scripts/cloud-agent-install.sh`](../scripts/cloud-agent-install.sh)).
That client reads `--hook` as a boolean, so `guard --hook=cursor` exits
2 with `invalid boolean value "cursor" for -hook`. The hook command's
fallback then prints `permission: "deny"` in a repository that has
`.aries.yaml` or `.aries/guard.yaml`, and every shell command and file
write is refused.

Turn the guard hooks on in the same change that bumps that pin to a
release whose `aries guard --hook=cursor` accepts the flag. Set
`CursorGuardHooksEnabled` in `internal/agentsetup` to true, and update
`.cursor/hooks.json` to what `aries setup cursor` then writes.
`TestCursorFilesMatchSetup` holds the committed file to that output and
fails while the constant and the file disagree. Until that release is
the pin, leave the constant false.

## 5. Rebuild, then wait

The image builds from `main`. Install runs
`scripts/cloud-agent-install.sh` from that checkout, and copies the
wrapper and the boot helper beside the script. Those files are on
`main` before you save the environment.

Saving the environment starts a new build. Wait until that build's
snapshot is ready. An agent started while the build runs boots the
previous snapshot.

## 6. Check a fresh agent

On a new agent, after the snapshot is ready:

```sh
aries version
command -v aries
tail -2 ~/.cache/aries/cloud-key.log
aries whoami
```

Then call `prime` through MCP. Together this takes under a minute.

| Check | Passes when |
|---|---|
| `aries version` | `aries v0.10.0`, or a newer release. Install pins the release the README's status line names |
| `command -v aries` | `/usr/local/bin/aries`, the wrapper |
| `tail -2 ~/.cache/aries/cloud-key.log` | `cloud key installed SHA256:…` and `project dir …` |
| `aries whoami` | `principal` is the agent, `key` names `~/.ssh/aries_cloud`, `session` is this run's `bc-` id |
| MCP `prime` | `you` is that same agent principal |

A log line `AWX_ARIES_KEY_B64 is a PEM, not base64` means the secret is
the PEM text. Sign-in still works. Switch the secret to the base64
from step 2. With the current release, the MCP `prime` session is a
generated `m-` id ([Known limitation](#known-limitation)).

## 7. Remove a personal key

When `whoami` names the agent principal and the key file
`~/.ssh/aries_cloud`, remove any personal key secret from the
environment, and any link from that secret onto a default identity
such as `~/.ssh/id_ed25519`. `ARIES_MAIN_DEVELOPMENT_KEY` is one such
secret. Nothing in this repository reads it
([What the repository installs](agents.md#what-the-repository-installs)).

## Session and harness

Checked against [Cursor hooks](https://cursor.com/docs/hooks) on
10 Dec 2026.

| Name | Where | What aries reads |
|---|---|---|
| `CURSOR_CONVERSATION_ID` | a shell command, when the environment has it. The cloud run id is `bc-` and a UUID | the session id |
| `conversation_id` | every hook's input. `sessionStart`'s `session_id` is the same value | the hook stores it for the run. The shell tool is not documented to receive it |
| `CURSOR_AGENT` | the shell, value `1` | a marker, so the command is never the session `cli` |
| `ARIES_HARNESS` | `.cursor/mcp.json` for the IDE, and the wrapper for a cloud shell when `CURSOR_AGENT` is set | `cursor` |

`sessionStart` may return `env`. The hooks page says that env reaches
later hook executions. It does not document the shell tool. Setup's
hook still returns `ARIES_SESSION` there. The cloud wrapper also sets
`ARIES_SESSION` from `CURSOR_CONVERSATION_ID` when it is unset. The
MCP server on a cloud VM does not see the variable. A shell records it
in `~/.cache/aries/cloud-session`, and `aries mcp` reads that file.
Cloud agents do not run `sessionStart` while a cloud agent can still
start read-only.

`ARIES_SESSION`, when set, wins, including a subagent's value on one
command.

## Guard

Not installed. [`.cursor/hooks.json`](../.cursor/hooks.json) registers
`sessionStart` only (`aries prime --hook=cursor`).

The hooks that can enforce a policy, from the hooks page:

| Hook | Sees | Decision | Failure |
|---|---|---|---|
| `beforeShellExecution` | the full command, `cwd`, `sandbox` | `permission` `allow`, `deny` or `ask` | invalid JSON blocks. A crash, timeout or exit other than 0 or 2 allows the call unless `failClosed` is true |
| `preToolUse` | `tool_name` (`Shell`, `Write`, `Read`, …), `tool_input` | `permission` `allow` or `deny`. `ask` is accepted and not enforced. `updated_input` rewrites the call | same failure rule |
| `beforeMCPExecution` | `tool_name`, `tool_input`, `mcp_server_name` | `allow`, `deny` or `ask` | same. The page recommends `failClosed` here. Treat a missing `mcp_server_name` as a deny |

`beforeMCPExecution` does not run during a cloud agent's read-only
start. On a self-hosted worker it runs for MCP servers that worker
starts. `sessionStart` cannot block the session.

The adapter returns deny only, on `beforeShellExecution` with
`failClosed: true`, plus `preToolUse` for writes, using the same policy
file and the same fixes as Claude Code's guard. Cursor's own approval
stays Cursor's. That adapter is separate work (ar-eqpqnj4w). An
`aries` MCP tool is recognized by `mcp_server_name` `aries` and left
alone.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| `aries version` prints `aries v0.8.0`, or `/usr/local/libexec/aries-cloud` is absent | The VM booted an old snapshot, or the scripts were not on `main` when the image was built | Put the scripts on `main`, save the environment, and wait for the new snapshot |
| `whoami` names a person, and the key file is `~/.ssh/id_ed25519` | A personal key is still a default identity, or `aries` on `PATH` is not the wrapper | Install the wrapper, then [remove the personal key](#7-remove-a-personal-key) |
| MCP reports `.aries.yaml not found here or in any parent directory` | The MCP working directory is `/agent`. The wrapper is not installed, or more than one directory under `/agent/repos` has a `.aries.yaml` | Install the wrapper. When several checkouts have a `.aries.yaml`, set `ARIES_PROJECT_DIR` to this one |
| A refusal line in `~/.cache/aries/cloud-key.log` | `AWX_ARIES_KEY_B64` is not the base64 or the PEM of the unencrypted private key, or `AWX_ARIES_KEY_FINGERPRINT` is a different fingerprint | Set both from the key you registered. The line names the computed fingerprint and the expected one, and contains no key |
| Every shell command is denied | `.cursor/hooks.json` runs `aries guard --hook=cursor` against a client that rejects the flag. v0.10.0 exits 2 (`invalid boolean value "cursor" for -hook`), and the fallback denies the call in a repository that has `.aries.yaml` | Take the guard hooks out of `.cursor/hooks.json`. They go back in the same change that pins a release whose `aries guard --hook=cursor` accepts the flag ([above](#4-add-the-mcp-server)) |

## Known limitation

The installed release's MCP tool calls run under a generated `m-`
session rather than the conversation's `bc-` id. The MCP process does
not receive `CURSOR_CONVERSATION_ID`. The wrapper records that id in
`~/.cache/aries/cloud-session`, and the client in this repository reads
it, so a shell command and a tool call share the `bc-` id once that
client is the installed release. Until then the shell still has the
`bc-` id, because the wrapper sets `ARIES_SESSION`.
