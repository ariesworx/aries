# Codex CLI

Setup, the worker key, the session variables and the guard for an
OpenAI Codex CLI agent. The shared rules are in [Agents](agents.md).
Names in the commands (`alice`, `alice-cloud-worker`) are examples.

Checked against [Codex hooks](https://learn.chatgpt.com/docs/hooks),
[MCP](https://learn.chatgpt.com/docs/extend/mcp) and the
[shell environment policy](https://learn.chatgpt.com/docs/config-file/config-advanced)
on 10 Dec 2026, and against Codex source `exec_env.rs` and
`mcp_tool_call.rs` at `8f0967ec`. `aries setup codex` is
`internal/agentsetup`.

## Setup

Install the CLI from the project's own instructions
(`npm install -g @openai/codex`). Sign in to ChatGPT with the CLI's
own command, as a person. That sign-in is the vendor's. It is not an
Aries principal.

From a checkout that has a [`.aries.yaml`](cli.md#connect-a-repository):

```sh
aries setup codex
aries setup codex --write
```

| File | Holds |
|---|---|
| `.codex/config.toml` | `[mcp_servers.aries]` (`aries mcp`, `ARIES_HARNESS=codex`) and `[shell_environment_policy.set]` with `ARIES_AGENT = "codex"` |
| `AGENTS.md` | the pointer block. Codex and Junie share this file |
| `.codex/hooks.json` | SessionStart, matcher `startup\|resume\|clear\|compact`, command `aries prime --hook=codex`; and the [guard](#guard), PreToolUse, matcher `Bash\|apply_patch`, command `aries guard --hook=codex` with a fallback, timeout 5 seconds |

Codex reads a project's `.codex/config.toml` only after the project is
trusted, and runs `.codex/hooks.json` only after each hook is trusted
in `/hooks`. A changed hook command is skipped until it is trusted
again. Commit the files. `--global` writes SessionStart into
`~/.codex/hooks.json` and no guard: the guard is a project's, as Claude
Code's is. `--write` refuses, writing nothing, when the `aries` it would
write cannot run `guard --hook=codex`.

The SessionStart sources Codex documents are `startup`, `resume`,
`clear`, `compact` and `fork`. Setup matches the first four. A forked
session does not run this hook until the matcher includes `fork`.

## Sign in

An agent signs in with a key. `aries login` is for a person.

On this repository every cloud harness uses the principal
`edward-cloud-worker`. Each vendor gets its own key on that principal.
The Grok key stays the Grok environment's. An admin registers the
Codex key. An agent cannot.

```sh
ssh-keygen -t ed25519 -N '' -f ~/.ssh/aries_codex
aries admin principal add alice-cloud-worker --kind agent --owner alice
aries admin key add alice-cloud-worker ~/.ssh/aries_codex.pub --expires 90d
```

On this repository the principal already exists. Skip `principal add`
and run `key add` for `edward-cloud-worker`.

Start Codex with `ARIES_KEY_FILE` set to that private key. Hooks do
not read the MCP entry
([Where each harness gets the variable](agents.md#where-each-harness-gets-the-variable)).
`aries setup codex --global --write --key-file PATH` writes it into
the home MCP entry only.

Codex can exclude variables whose names contain `KEY` when
`shell_environment_policy.ignore_default_excludes` is false. The
default is true, so `ARIES_KEY_FILE` still reaches a shell command.
The MCP server's `env` table is separate from that policy.

`aries whoami` names the principal and the key file.

## Session and harness

| Name | Where | What aries reads |
|---|---|---|
| `CODEX_THREAD_ID` | shell commands. Injected even when `include_only` is set | the session id. A thread's own id |
| `CODEX_SESSION_ID` | shell commands | not read. Subagents share it. It is the root session |
| `_meta.threadId` | each MCP tool call | the same thread id, when the shell variable is absent. `_meta.sessionId` is the root session and is not read |
| `ARIES_AGENT` | `[shell_environment_policy.set]`, value `codex` | a marker for a Codex that set no `CODEX_THREAD_ID` |
| `ARIES_HARNESS` | the MCP entry, value `codex` | the harness name |

The MCP process does not receive `CODEX_THREAD_ID` at startup. The
thread id arrives on the tool call. `aries mcp` reconnects when that
id changes.

A hook's stdin `session_id` is the root session, and a subagent's hook
uses the parent's. `aries prime --hook=codex` takes that id for the
hook's own connection. Shell commands and MCP tool calls use the
thread id, so `aries who` can show the hook's prime under the root
session and the tools under the thread.

`ARIES_SESSION`, when set, wins.

## Guard

`aries setup codex` writes `aries guard --hook=codex` as a PreToolUse
hook in the project's `.codex/hooks.json`, matched to `Bash` and
`apply_patch`. `Bash` covers shell commands and unified exec
(`exec_command`). A patch's `tool_name` is `apply_patch`, which `Edit`
and `Write` also match, and `tool_input.command` is the patch text.
`write_stdin` does not run `PreToolUse` again for a command that
already passed. Hosted tools such as web search, and MCP tools, are not
checked.

It uses the same policy file, the same snapshot and the same fixes as
[Claude Code's guard](agents.md#the-guard-claude-code). A shell command
is read as Claude Code's `Bash`. Each file a patch adds, updates,
deletes, or moves to (`*** Add File:`, `*** Update File:`,
`*** Delete File:`, `*** Move to:`) is checked as a file write, so a
`path:` rule, the policy file and the session's snapshot are denied to
a patch as they are to `Write`.

It only denies. A denial is `hookSpecificOutput.permissionDecision`
`deny` with `permissionDecisionReason`, the reason and the fix, and no
other field. An allow would be Codex's own approval and an ask is
ignored, so neither is printed: a command the policy allows, asks
about or does not decide prints nothing, and Codex's sandbox and
approval policy decide it. A command the guard cannot read is therefore
not asked about in Codex.

The snapshot is taken by `aries prime --hook=codex` under the hook's
`session_id`, the root session, which every PreToolUse call of that
session gives. A session that did not run SessionStart (the hook not
yet trusted, or a `fork`) takes it at its first guard call, from
`origin` of the default branch, never from the worktree.

Codex runs a call whose hook fails, times out or prints what it cannot
parse. The hook catches what it can: aries's output is kept only when
aries exits 0 and it is empty or one JSON object. Otherwise, an
`aries` that is missing, fails or predates `guard --hook=codex` (v0.10.0
reads `--hook` as a boolean and exits 2), the fallback runs. In a
repository with `.aries/guard.yaml` or `.aries.yaml`, at the hook's
directory, the repository's top or its main worktree's, it denies with
the fix. In one with neither, it prints nothing. A timeout still lets
the call run: there is no documented fail-closed switch, and Codex
calls the hook a guardrail. Without a snapshot, a repository that uses
the guard denies every shell command, and a patch gets the built-in
denies.

Codex's sandbox and approval policy stay Codex's. Trust the new hook
in `/hooks` after setup writes it. A command hook in a cloud
orchestration is not supported. Local Codex is the place this hook runs.

The hook's output shape, and that Codex runs a hook's command through
a POSIX shell, follow the plan above as read on 10 Dec 2026; a session
in Codex has not run them yet.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| No aries tools | The project is not trusted, or `.codex/config.toml` was not read | Trust the project. `aries setup codex --check` |
| SessionStart never runs | The hook is not trusted, or the session source is `fork` | Trust it in `/hooks`. `fork` is outside the matcher setup writes |
| `prime` names a person | `ARIES_KEY_FILE` is unset where Codex started | Export it in that environment and start Codex again |
| `who` shows two sessions for one thread | The hook's prime used the root `session_id`, and the tools used `CODEX_THREAD_ID` | Expected with the current hook. Tool calls share the thread id |
| Every shell command is denied, "aries guard did not run" | The `aries` on `PATH` is missing or older than `guard --hook=codex` | `aries upgrade`, then `aries setup codex --write` and trust the hook in `/hooks` |
| Every shell command is denied, "could not read its policy" | The session has no snapshot of the policy, and `origin`'s could not be read | Start a new session. `aries guard --check` shows what is wrong with `.aries/guard.yaml` |
| The guard does not run | The PreToolUse hook is not trusted, or setup ran with `--global` | Trust it in `/hooks`. Run `aries setup codex --write` in the project |
| `ARIES_KEY_FILE` missing inside a command | `ignore_default_excludes` is false | Set it back to true, or put the variable in `[shell_environment_policy.set]` by hand. Setup writes only `ARIES_AGENT` there |
