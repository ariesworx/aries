# Gemini CLI

Setup, the worker key, the session variables and the guard plan for a
Gemini CLI agent. The shared rules are in [Agents](agents.md). Names
in the commands (`alice`, `alice-cloud-worker`) are examples.

Checked against [Gemini CLI hooks](https://geminicli.com/docs/hooks/)
and the [hooks reference](https://geminicli.com/docs/hooks/reference/)
(reference page updated 9 Dec 2026), the [shell
tool](https://geminicli.com/docs/tools/shell/) and the [file system
tools](https://geminicli.com/docs/tools/file-system/), and against
`aries setup gemini` in `internal/agentsetup`.

## Setup

Install the CLI from the project's own instructions
(`npm install -g @google/gemini-cli`). Sign in to Google with the
CLI's own command, as a person. That sign-in is the vendor's. It is
not an Aries principal.

From a checkout that has a [`.aries.yaml`](cli.md#connect-a-repository):

```sh
aries setup gemini
aries setup gemini --write
```

| File | Holds |
|---|---|
| `.gemini/settings.json` | the MCP server (`aries mcp`, `ARIES_HARNESS=gemini`) and the SessionStart hooks |
| `GEMINI.md` | the pointer block |

The SessionStart hook is one group each for `startup`, `resume` and
`clear`, command `aries prime --hook=gemini`, timeout 15000
milliseconds. Gemini matches a lifecycle source exactly, and it does
not fire SessionStart for compression. Commit the files. Gemini loads
the project's settings, MCP server and hooks only in a trusted folder.

## Sign in

An agent signs in with a key. `aries login` is for a person.

On this repository every cloud harness uses the principal
`edward-cloud-worker`. Each vendor gets its own key on that principal.
The Grok key stays the Grok environment's. An admin registers the
Gemini key. An agent cannot.

```sh
ssh-keygen -t ed25519 -N '' -f ~/.ssh/aries_gemini
aries admin principal add alice-cloud-worker --kind agent --owner alice
aries admin key add alice-cloud-worker ~/.ssh/aries_gemini.pub --expires 90d
```

On this repository the principal already exists. Skip `principal add`
and run `key add` for `edward-cloud-worker`.

Start Gemini with `ARIES_KEY_FILE` set to that private key. The MCP
entry and the hooks are separate processes. Hooks do not read the MCP
entry, so the variable has to be in the environment Gemini starts in
([Where each harness gets the variable](agents.md#where-each-harness-gets-the-variable)).
`aries setup gemini --global --write --key-file PATH` writes it into
the home MCP entry only.

`aries whoami` names the principal and the key file.

## Session and harness

| Variable | Set for | What aries reads |
|---|---|---|
| `GEMINI_SESSION_ID` | hook processes | the session id, when that process has it. The shell tool does not set it |
| `GEMINI_CLI` | `run_shell_command`, value `1` | a marker. The shell is an agent's, never the session `cli` |
| `ARIES_HARNESS` | the MCP entry, value `gemini` | the harness name |

The shell tool's documented environment is `GEMINI_CLI=1`. The session
id arrives on a hook's stdin as `session_id`, and in the hook's own
environment as `GEMINI_SESSION_ID`. `aries prime --hook=gemini` stores
that id for the run. A later shell command of the same Gemini process
reads it, because the run token is the harness process behind the
shell. Two chats inside one Gemini process share that token, and the
stored id is the last SessionStart. `aries mcp` is given no session
id of Gemini's. Once the SessionStart hook has stored one for that
run, a tool call uses it. Until then the session is the run's own id.

`ARIES_SESSION`, when set, wins.

## Guard

Not installed. `aries setup gemini` writes SessionStart only.

The hook that can enforce a policy is `BeforeTool`. Its matcher is a
regular expression on the tool name. The tools to match are
`run_shell_command` (argument `command`), `write_file` and `replace`
(argument `file_path`). A denial is `{"decision":"deny","reason":"…"}`
on stdout with exit 0, or exit 2 with the reason on stderr. The reason
is sent to the agent as a tool error and the turn continues. Any other
exit is a warning and the call runs. The reference documents no
fail-closed switch, so this guard would be a guardrail. MCP tools are
named `mcp_<server>_<tool>`, so a matcher can see an `aries` tool and
should leave those calls alone. The same policy file and the same
fixes as Claude Code's guard, deny only. Gemini's own approval stays
Gemini's.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| No aries tools, no hook | The folder is not trusted | Trust the folder when Gemini asks, then rerun `aries setup gemini --check` |
| `prime` names a person | `ARIES_KEY_FILE` is unset where Gemini started | Export it in that environment and start Gemini again |
| Shell commands are the session `cli` | `GEMINI_CLI` is unset, so this is not Gemini's shell tool | Run `aries` from `run_shell_command`, or set `ARIES_AGENT=gemini` |
| `who` shows a new session after `/clear` | SessionStart `clear` stored a new id for the same process | Expected. The next shell command of that run takes the new id |
