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

Built, not installed yet. `aries setup gemini` writes SessionStart
only. The cloud image now pins v0.11.0, which accepts
`aries guard --hook=gemini`; the hook is turned on in a change of its
own (issue ar-n3c6rrf4).

`aries guard --hook=gemini` is the same policy file and the same fixes
as [Claude Code's guard](agents.md#the-guard-claude-code), deny only.
It reads a `BeforeTool` payload: `run_shell_command` (arguments
`command` and `dir_path`, the directory it runs in) is checked as a
shell command run in `dir_path`, and `write_file` and `replace`
(argument `file_path`) as file writes. A relative `dir_path` or
`file_path` is resolved against the project's directory
(`GEMINI_PROJECT_DIR`), as Gemini resolves it, or against `cwd` when
that is unset. A denial is `{"decision":"deny","reason":"…"}` on stdout
with exit 0, which Gemini sends the agent as a tool error; the reason
carries the rule and the fix. What the policy allows prints nothing, so
Gemini's own approval decides it. Where Claude Code's guard would ask,
Gemini's has no ask to return: a command the guard cannot read (`eval`,
a file named by a variable, `sh` reading standard input) is denied
with the fix "write it as plain commands, one program each", since
under `--approval-mode=yolo` it would otherwise run unasked. Any other
ask prints nothing and is Gemini's to approve.
Every other tool, the `aries` MCP tools (`mcp_aries_*`) among them, is
left alone. The snapshot of the policy is taken by SessionStart
(`prime --hook=gemini`), or by the first guard call of a session that
did not run it, from `origin` of the default branch, never from the
worktree.

The setup writer renders it as one `BeforeTool` group, matcher
`run_shell_command|write_file|replace`, timeout 5000 ms, beside the
SessionStart groups. The command keeps aries's output only when it
exits 0 with nothing or one JSON object. Otherwise, in a repository
that has `.aries/guard.yaml` or `.aries.yaml` (`GEMINI_PROJECT_DIR`,
its alias `CLAUDE_PROJECT_DIR`, the repository's top or its main
worktree's), the fallback denies with a fix; in one with neither it
prints a `systemMessage` and no decision. The command always exits 0.

Gemini documents no fail-closed switch: any exit but 0 and 2, and a
timeout, run the call. So this guard is a guardrail, not a boundary.

Gemini CLI 0.73.0 runs a hook command with `bash -c` on Linux and
macOS, never the user's `$SHELL`, so the POSIX wrapper above parses
whatever the person's login shell is. Without `bash` on `PATH` the
hook cannot start, and the call runs. On Windows it runs the command
with PowerShell (`ComSpec` when that names PowerShell, else `pwsh.exe`,
else `powershell.exe`). The wrapper is not PowerShell, fails to parse
and exits 1, which Gemini reads as a warning, so **on Windows the guard
never decides** and every call runs under Gemini's approval alone.

v0.10.0 reads `--hook` as a boolean and exits 2 on `--hook=gemini`,
which the fallback would turn into a denial of every shell command and
file write in a repository that has `.aries.yaml`. The hook is turned
on, now that `version=` in `scripts/cloud-agent-install.sh` pins a
release that accepts the flag, by setting `GeminiGuardHooksEnabled`
(`internal/agentsetup`; issue ar-n3c6rrf4). Once it
is on, `aries setup gemini --write` refuses when the `aries` it would
write cannot run `guard --hook=gemini`.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| No aries tools, no hook | The folder is not trusted | Trust the folder when Gemini asks, then rerun `aries setup gemini --check` |
| `prime` names a person | `ARIES_KEY_FILE` is unset where Gemini started | Export it in that environment and start Gemini again |
| A shell command is refused: `an ancestor process is gemini` and `does not take a person's session cli` | `GEMINI_CLI` is unset, so the session fell back to `cli`, which aries refuses under Gemini | Run `aries` from `run_shell_command`, or set `ARIES_AGENT=gemini` |
| `who` shows a new session after `/clear` | SessionStart `clear` stored a new id for the same process | Expected. The next shell command of that run takes the new id |
