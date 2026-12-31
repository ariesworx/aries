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
| `.codex/hooks.json` | SessionStart, matcher `startup\|resume\|clear\|compact\|fork`, command `aries prime --hook=codex`; once [the guard](#guard) is turned on, also PreToolUse, matcher `Bash\|apply_patch`, command `aries guard --hook=codex`, timeout 5 seconds, `onFailure` `block` |
Codex reads a project's `.codex/config.toml` only after the project is
trusted, and runs `.codex/hooks.json` only after each hook is trusted
in `/hooks`. A changed hook command is skipped until it is trusted
again. Commit the files. `--global` writes SessionStart into
`~/.codex/hooks.json` and no guard: the guard is a project's, as Claude
Code's is. Once the guard is turned on, `--write` refuses, writing
nothing, when the `aries` it would write cannot run `guard
--hook=codex`; `--remove` takes a guard hook out either way.
The matcher names every SessionStart source Codex documents:
`startup`, `resume`, `clear`, `compact` and `fork`. Setup leaves the
matcher of a hook already in `.codex/hooks.json` as it finds it, so a
hook written before setup matched `fork` keeps its old matcher: add
`|fork` to it by hand, and check in `/hooks` that it is still trusted.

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
uses the parent's. `aries prime --hook=codex` takes `CODEX_THREAD_ID`
for the hook's own connection when its process has it, and the stdin
`session_id` only when it does not. Shell commands and MCP tool calls
use the thread id, so the hook's prime and the tools share one session
in `aries who`.

`ARIES_SESSION`, when set, wins.

## Guard

Not installed yet. `aries guard --hook=codex` is built, and the setup
writer renders the hook below, but `aries setup codex` writes
SessionStart alone while `CodexGuardHooksEnabled` is false. v0.10.0,
which the cloud image pinned before v0.11.0, reads `--hook` as a
boolean and exits 2 on `--hook=codex`, and with `onFailure: "block"`
Codex reads that exit as a denial of every `Bash` and `apply_patch`
call. The image now pins v0.11.0 (`version=` in
`scripts/cloud-agent-install.sh`), which accepts the flag; the hook is
turned on in a change of its own (issue ar-n3c6rrf4).

The hook is `aries guard --hook=codex` as a PreToolUsehook in the project's `.codex/hooks.json`, matched to `Bash` and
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
a patch as they are to `Write`. A header line is read with white space
at either end taken off, Unicode's included, as Codex's parser reads
it. A shell command that runs `apply_patch` or `applypatch`, such as
`apply_patch <<'EOF' … EOF`, has its patch checked the same way.

It only denies. A denial is `hookSpecificOutput.permissionDecision`
`deny` with `permissionDecisionReason`, the reason and the fix, and no
other field. An allow would be Codex's own approval and an ask is
ignored, so neither is printed: a command the policy allows or does not
decide prints nothing, and Codex's sandbox and approval policy decide
it. A command the guard cannot read (`eval`, a file argument not known
before it runs), which Claude Code's guard asks about, is denied
instead, as in a headless run: under full-auto or never-approve, Codex
would run it unchecked.

The input's `cwd` is the tool's own working directory for a local
command (a shell command's or `exec_command`'s `workdir`), not the
session's, so a relative path is judged from where the command runs.
When that `cwd` is missing or relative, the guard uses the process's
absolute directory, which for a local hook is the session's. A command run
on a remote target keeps the host's `cwd` (`tool_target_is_remote`),
so its relative paths are judged against the host's checkout: a known
gap.

The snapshot is taken by `aries prime --hook=codex` under the hook's
`session_id`, the root session, which every PreToolUse call of that
session gives. A session that did not run SessionStart (the hook not
yet trusted) takes it at its first guard call, from
`origin` of the default branch, never from the worktree. Without a
snapshot, a repository that uses the guard denies every shell command,
and a patch gets the built-in denies.

The hook fails closed through Codex's `onFailure: "block"`. An `aries`
that is missing, crashes, exits other than 0, prints broken JSON or
outlasts the five-second timeout refuses the call. One older than
`guard --hook=codex` (v0.10.0 reads `--hook` as a boolean) exits 2 with
its usage on stderr, which Codex reads as a denial with that text. The
command is the plain one because Codex runs a hook with the user's
`$SHELL -lc`, or `cmd /C` on Windows: a POSIX fallback like Claude
Code's would not parse under fish or cmd. A Codex older than
`onFailure` ignores the key and runs the call when the hook fails.

The hook is turned on, now that `version=` in
`scripts/cloud-agent-install.sh` pins a release that accepts the flag,
by setting `CodexGuardHooksEnabled` (`internal/agentsetup`; issue
ar-n3c6rrf4). Once it
is on, `aries setup codex --write` refuses when the `aries` it would
write cannot run `guard --hook=codex`, and the new hook is trusted in
`/hooks`.

Codex's sandbox and approval policy stay Codex's. A command hook in a
cloud orchestration is not supported. Local Codex is the place this
hook runs.

Read in Codex's source at `rust-v0.175.0` and `main` on 10 Dec 2026
(`codex-rs/hooks`: `events/pre_tool_use.rs`,
`engine/command_runner.rs`; `codex-rs/protocol/src/hooks.rs`;
`codex-rs/apply-patch`), since the hooks page could not be reached from
the session that built it. No Codex session has run the hook yet.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| No aries tools | The project is not trusted, or `.codex/config.toml` was not read | Trust the project. `aries setup codex --check` |
| SessionStart never runs | The hook is not trusted, or the session source is outside its matcher (`fork`, in a hook written before setup matched it) | Trust it in `/hooks`. Add `\|fork` to the matcher |
| `prime` names a person | `ARIES_KEY_FILE` is unset where Codex started | Export it in that environment and start Codex again |
| `who` shows two sessions for one thread | The hook's process had no `CODEX_THREAD_ID`, so its prime used the root `session_id`, and the tools used the thread id | Expected where Codex gives the hook no thread id. Tool calls share the thread id |
| Every call is refused, "PreToolUse hook failed" or `invalid boolean value "codex"` | The `aries` on `PATH` is missing or older than `guard --hook=codex` | `aries upgrade`, then `aries setup codex --write` and trust the hook in `/hooks` |
| Every shell command is denied, "could not read its policy" | The session has no snapshot of the policy, and `origin`'s could not be read | Start a new session. `aries guard --check` shows what is wrong with `.aries/guard.yaml` |
| The guard does not run | `CodexGuardHooksEnabled` is false, the PreToolUse hook is not trusted, or setup ran with `--global` | It is installed once a change of its own sets `CodexGuardHooksEnabled`; the pinned client already reads `--hook=codex`. Then trust it in `/hooks` and run `aries setup codex --write` in the project |
| `ARIES_KEY_FILE` missing inside a command | `ignore_default_excludes` is false | Set it back to true, or put the variable in `[shell_environment_policy.set]` by hand. Setup writes only `ARIES_AGENT` there |
