# Codex CLI

Setup, the worker key, the session variables and the guard plan for an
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
| `.codex/hooks.json` | SessionStart, matcher `startup\|resume\|clear\|compact\|fork`, command `aries prime --hook=codex` |

Codex reads a project's `.codex/config.toml` only after the project is
trusted, and runs `.codex/hooks.json` only after each hook is trusted
in `/hooks`. A changed hook command is skipped until it is trusted
again. Commit the files.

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

Not installed. `aries setup codex` writes SessionStart only.

The hook that can enforce a policy is `PreToolUse`. Match `Bash` for
shell commands and unified exec (`exec_command`). Match `apply_patch`,
`Edit` or `Write` for patches. The input's `tool_name` for a patch
stays `apply_patch`, and `tool_input.command` is the patch text. A
denial is `hookSpecificOutput.permissionDecision` `deny` with
`permissionDecisionReason`, or the older `{"decision":"block","reason":"…"}`,
or exit 2 with the reason on stderr. `permissionDecision: "ask"` is
parsed and then ignored, and the call continues. A `PreToolUse` error,
timeout or malformed response lets the tool run. Codex calls this a
guardrail. There is no documented fail-closed switch. `write_stdin`
does not run `PreToolUse` again for a command that already passed.
Hosted tools such as web search are not on this path.

Use the same policy file and the same fixes as Claude Code's guard,
deny only. Codex's sandbox and approval policy stay Codex's. Trust the
new hook in `/hooks` after setup writes it. A command hook in a cloud
orchestration is not supported. Local Codex is the place this hook runs.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| No aries tools | The project is not trusted, or `.codex/config.toml` was not read | Trust the project. `aries setup codex --check` |
| SessionStart never runs | The hook is not trusted, or the session source is outside its matcher (`fork`, in a hook written before setup matched it) | Trust it in `/hooks`. Add `\|fork` to the matcher |
| `prime` names a person | `ARIES_KEY_FILE` is unset where Codex started | Export it in that environment and start Codex again |
| `who` shows two sessions for one thread | The hook's process had no `CODEX_THREAD_ID`, so its prime used the root `session_id`, and the tools used the thread id | Expected where Codex gives the hook no thread id. Tool calls share the thread id |
| `ARIES_KEY_FILE` missing inside a command | `ignore_default_excludes` is false | Set it back to true, or put the variable in `[shell_environment_policy.set]` by hand. Setup writes only `ARIES_AGENT` there |
