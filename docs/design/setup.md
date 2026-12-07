# Setting up an agent: the map, `aries doctor` and the cloud path

Design, 7 December 2026, proposed, following the plan the maintainer
approved the same day (ar-fkmvq524, epic ar-nuv4zy53). Nothing in it is built yet; each
slice in [§8](#8-slices) is an issue of its own and gets an **As
built** note here when it lands.

## 1. The problem

Setting `aries` up for an agent takes about a dozen pieces, each kept
in a different place by a different person, and when one is missing
the agent sees a symptom, or nothing. Seen in one week of cloud
sessions:

- A session started outside the checkout had no `aries` MCP tools.
  Claude Code reads `.mcp.json` only from the directory a session
  starts in, and the repository's SessionStart hook lives in the
  checkout's `.claude/settings.json`, which that session does not read
  either. Nothing said so.
- The session looked for a key, found none, and reported that it had
  no identity. It had one: a wrapper around `aries` wrote the key from
  an environment variable to a file, but only on the first run of
  `aries`. The identity was invisible until then.
- The server allowed key sign-in only, and that too was found by hand.
- Claude Code's auto-mode classifier refused `aries lock acquire`, the
  CI log reads, and a worker's message to its coordinator; the
  repository's guard policy refused every `gh api` call, the read-only
  CI reads the workflow expects among them.
- A `.aries.yaml` that is never committed must be found: outside a
  checkout `aries` finds none and needs `-C`, and `aries admin key add
  FILE` reads a relative FILE from that `-C` directory, not the shell's.

Each piece is documented somewhere. What is missing is one check that
walks them in order and names the first broken one with its fix, one
short way to set up a cloud environment, and a fallback for an agent
whose tools did not load.

## 2. The map

### 2.1 The pieces

| Piece | Where it lives | Who sets it | How it fails | What is seen today |
|---|---|---|---|---|
| `aries` on `PATH` | the install (`install.sh`, a package, the setup script) | the person, or the environment's setup script | missing, or an older release than the server | the harness's "command not found" for the MCP server; the guard hook's deny; `version` refusal (exit 3) |
| `.aries.yaml` | the top of the checkout, untracked in this repository; a linked worktree reads the main worktree's | a project admin prints it, each person keeps it | not found from the start directory; a mode others can write | `.aries.yaml not found here or in any parent directory` from a command; the SessionStart hook prints nothing |
| Transport and auth | `server.url` (HTTPS) or `server.host` (SSH) in `.aries.yaml`; `transports:` and `login:` on the server | the operator | unreachable host, a proxy or firewall, a transport the server has off, key sign-in off | `unavailable` with the dial error; `auth` with "no key known" |
| Identity | `ARIES_KEY_FILE`, `key:`, `~/.ssh` defaults, ssh-agent; a sign-in under the data directory (`aries login`, `--workload`) | the person; an admin adds the public key or the invitation | no key, a key the server does not know, an ended key or sign-in, a mode others can read | `auth` refusals naming the keys offered; a wrapper's key file that does not exist yet |
| Membership | the control store | a project admin | a principal that is not a member, or is disabled | `auth` or `denied` at the handshake |
| MCP entry | `.mcp.json` (project), `~/.claude.json` (user scope), each harness's file ([agents.md](../agents.md#set-up-an-agent)) | `aries setup AGENT --write`, or by hand | not in the start directory's scope; no `-C` outside a checkout; two scopes defining `aries` | no `aries` tools, silently; Claude Code's "Conflicting scopes" warning, which is harmless |
| MCP approval | Claude Code's project approval, Codex's trust, Gemini's folder trust, Cursor's toggle | the person, once per project | not yet approved | the tools are absent until the prompt is answered |
| SessionStart hook | `.claude/settings.json` and each harness's hook file | `aries setup` | not in scope from the start directory | no `prime` in context, silently |
| Guard policy and snapshot | `.aries/guard.yaml` on the default branch; the session's snapshot in the data directory | the project; the hook takes the snapshot | policy missing, `origin/main` not fetched, a deny the workflow did not expect | a deny with its fix; a context line "policy not applied" |
| Claude Code permissions | `permissions` in settings, and the auto-mode classifier | the person, the project, the harness | a refusal no rule in the repository explains | "denied" with no fix aries controls |
| Git identity | `GIT_AUTHOR_*` in the environment, git config | the person or the environment | committer overridden, no author | a failing contributor agreement check; Unverified commits |
| gh | `gh` on `PATH`, its sign-in, the network | the person or the environment | absent, signed out, GraphQL refused in a cloud session | the forge's error |
| Clock | the machine | the system | skew beyond a sign-in's or a DPoP proof's tolerance | `auth` refusals that do not name the clock |

### 2.2 By environment

| Environment | How it differs |
|---|---|
| A laptop | Everything is the person's: their `~/.ssh` or `aries login`, their `.aries.yaml`, the project's committed setup files. Failures are rare and visible, since the person ran `aries` first. |
| A worktree | `.aries.yaml` comes from the main worktree; the setup files are committed so they are there; the guard's snapshot reads `origin`'s default branch. A worktree whose main checkout has no `.aries.yaml` fails as "not found". |
| A Claude Code cloud session | A fresh container per session, as root, from the environment's settings and setup script. The setup script cannot read the environment's variables, so it cannot write a key; a session on several repositories starts in their parent and reads no project `.mcp.json` or hooks; GitHub is reached through `gh api` REST alone; the classifier decides what no rule allows ([agents.md](../agents.md#agents-in-claude-code-cloud-sessions)). |
| A CI job | No person, no `~/.ssh`: a workload sign-in (`aries login --workload KIND`) as a service principal, or a key in a secret; no MCP and no hooks ([ci.md](../ci.md#github-actions)). |
| Codex, Gemini CLI, Cursor | Their own MCP files, trust prompts and hook formats, all written by `aries setup AGENT`; a harness started from the desktop may not see the shell's variables ([agents.md](../agents.md#where-each-harness-gets-the-variable)). |
| Claude Desktop | One user-level entry per checkout, `aries -C DIR mcp`, with no hooks. |
| A local coordinator | A person's machine running a coordinator agent that starts cloud workers: a principal of its own, distinct from the workers' and the person's; whatever transport reaches the server from there (HTTPS, or SSH through IAP); and the cloud tools that start sessions. Only docs change for it (slice 5). |

## 3. `aries doctor`

A CLI command, never an MCP tool (rule 12): it is most needed when the
tools are missing. `aries doctor [--json]`, with `-C DIR` as every
command takes it. It opens no write, prints no key, token, DSN or
environment value (rule 2), and every line that fails carries one fix
(rule 11). It builds and runs on Linux, macOS and Windows (rule 14);
checks that read a harness's files read that system's paths.

### 3.1 Output

One line per step: `ok`, `FAIL`, `warn`, `skip` (a step the chain did
not reach) or `note`, the step's name and what was found, and under a
`FAIL` or `warn` a `fix:` line. The exit code is
1 when any step failed and 0 otherwise. `--json` prints one document
with a `steps` array of `{step, status, found, fix}`. For example:

```text
ok    version     aries v0.11.0 (/usr/local/bin/aries, the one on PATH)
ok    start       /home/user, in Claude Code (cloud session 3f1c…)
FAIL  config      .aries.yaml not found in /home/user or above; /home/user/app/.aries.yaml is one directory down
      fix: start the session in /home/user/app, or run aries -C /home/user/app …; for the MCP entry, aries setup claude-code --global --dir /home/user/app --write
skip  reach       (needs config)
…
warn  mcp         aries is defined at user scope (aries -C /home/user/app mcp) and in /home/user/app/.mcp.json
      fix: none needed: Claude Code's "Conflicting scopes" warning is harmless when both run aries for the same checkout
```

### 3.2 The chain

Each step needs the one before, so the chain stops at its first
failure, and the steps after it print `skip` with what they need.

| Step | Checks | Fails with | Fix |
|---|---|---|---|
| `version` | this binary's version; the `aries` on `PATH` is this one | another `aries` first on `PATH` (warn) | name the one to keep, or `aries upgrade` |
| `start` | the start directory, and the harness from its variables (`CLAUDECODE`, `CLAUDE_CODE_REMOTE`, `ARIES_HARNESS`, `GEMINI_CLI`, and the like) | never fails | |
| `config` | `.aries.yaml` from `-C` or the start directory, where the search stopped and why (top of a repository, home directory) | not found; a `.aries.yaml` one directory down is named | start there, or `-C DIR`; the MCP entry's `--dir` |
| `config-file` | a regular file, the user's own, writable by no one else; valid | the loader's own refusal | the loader's own fix (`chmod go-w`, the key it names) |
| `transport` | HTTPS or SSH, from `server.url`, `server.host` and `ARIES_TRANSPORT` | a transport the file does not name | the loader's fix |
| `reach` | DNS, TCP, TLS (with `server.ca`), the proxy from `HTTPS_PROXY`; over SSH the pinned host key | each as `unavailable` says it today, with the layer that failed | the layer's fix: the host in `.aries.yaml`, the network's allow list, the proxy |
| `offer` | over HTTPS, `/.well-known/aries`: the transports, `auth` methods and login providers the server offers, against what this client would use | key sign-in off and no sign-in here; a version the server refuses | `aries login`, or `aries login --workload KIND`; `aries upgrade` |
| `credential` | what would be presented, in the order `aries` uses ([cli.md](../cli.md#your-key-is-your-identity)): a sign-in kept here (provider, id, its end), `ARIES_KEY` ([§5](#5-aries_key)), `ARIES_KEY_FILE`, `key:`, the default identities, ssh-agent; each file skipped and why; a fingerprint, never the key | nothing to present; a key file others can read; a sign-in that has ended; `ARIES_KEY` and `ARIES_KEY_FILE` both set | `aries login`; the variable to set, by name; `chmod 600 PATH` |
| `accepted` | the handshake: the principal, the project, membership, the protocol | the server's refusal, quoted, with its own fix | the server's fix, for the person ("ask a project admin to add PRINCIPAL") |
| `clock` | the server's time against this machine's: the HTTPS `Date` header, or `who`'s `now` over SSH | skew over a minute (warn), over five (fail) | correct the machine's clock |

No step needs a protocol change: the welcome, `/.well-known/aries`,
the `Date` header and `who` already carry what each reads.

### 3.3 The agent's environment

These steps read files and variables, not the server, so each runs
after a chain failure too and is reported on its own (maintainer, 7
December). With no harness detected, `doctor` checks Claude Code's
files when the directory has them and says which harness it assumed.

| Step | Checks | Fails or warns with | Fix |
|---|---|---|---|
| `mcp` | an `aries` entry this harness reads from the start directory: project scope there, user scope, or the desktop app's; with `-C DIR` when the start directory is not in a checkout | none in scope (fail); one without `-C` outside a checkout (fail); both scopes (warn, harmless) | `aries setup AGENT --write` in the checkout, or `--global --dir DIR` |
| `approval` | the harness's record that the project's server is approved or trusted, where it keeps one | not yet approved (warn) | approve it when the harness asks; Cursor: turn it on in its settings |
| `hook` | the SessionStart hook in a file this harness reads from the start directory | none in scope (warn) | as for `mcp` |
| `loaded` | whether this session's tools loaded cannot be read from outside the agent; `doctor` says how to tell | always a `note` | the agent looks for tools named `mcp__aries__*` |
| `guard` | `.aries/guard.yaml` on `origin`'s default branch; this session's snapshot; and which of the commands the project's workflow expects of an agent the policy refuses, from the list in [§3.4](#34-the-known-refusals) | no snapshot for this session (warn); an expected command refused (warn) | fetch `origin` and start a new session; the policy's deny and its own fix |
| `permissions` | Claude Code's `permissions.deny` and `allow` rules that match the same commands; that the classifier may still refuse | a deny rule (warn); the classifier is named, never checked | the rule's file; the docs' list ([§3.4](#34-the-known-refusals)) |
| `git` | `GIT_AUTHOR_NAME` and `GIT_AUTHOR_EMAIL`, or `user.*`; no committer override in a harness that signs as committer | no author (warn); a committer override in a cloud session (warn) | set the author in the environment; unset the committer |
| `gh` | `gh` on `PATH` and signed in, read by `gh auth token` exit status alone, never its output | absent or signed out (warn) | install `gh`, or `gh auth login`; in a cloud session, the harness's GitHub connection |

### 3.4 The known refusals

Refusals that come from outside `aries`, which `doctor` and the docs
name and nothing writes rules for (maintainer, 7 December: setup
writes no permission allow rules):

- Claude Code's auto-mode classifier has refused `aries lock acquire`,
  the CI log reads through `gh api`, and a cloud worker's message to
  its coordinator session.
- A project whose guard policy denies `gh api` outright refuses the
  read-only reads of a pull request's checks and logs that a worker's
  workflow expects; [agents.md](../agents.md#the-guard-claude-code)
  gives the allowed form.
- A cloud session reaches GitHub through REST alone: `gh pr` and
  GraphQL are refused.

## 4. `prime` and the SessionStart hook

The hook already never fails and always prints one document in the
harness's format. Three changes:

1. **A failed connection reports the chain.** When `prime` cannot
   connect and has no cached copy to show, the hook's one-line note is
   `doctor`'s failing step and its fix, quoted as today, instead of the
   bare error.
2. **Silence only where `aries` is not wanted.** Outside an Aries
   repository the hook says nothing, unless there is evidence it was
   wanted: an `aries` MCP entry this harness reads, or a `.aries.yaml`
   one directory down. Then it says what `doctor`'s `config` step says.
3. **The fallback.** `prime`'s `tools:` line gains one clause: if the
   `aries` tools are not loaded, run `aries doctor`, and with it
   passing use the `aries` CLI with `--json`; with it failing, stop and
   tell the person its fix. The pointer block `aries setup` writes says
   the same, and the `hint:` line on stderr is unchanged. The line stays
   inside the prime budget, which its test counts.

`doctor` does not become a second hook: one SessionStart hook per
harness is what `aries setup` writes and checks, and `prime --hook`
runs `doctor`'s chain only when it fails.

## 5. `ARIES_KEY`

The private key itself in an environment variable, read by `aries`
directly, with no file and no wrapper (maintainer, 7 December). It is
for an environment that can hold a secret in a variable but has no step
that can write a file from one, as a Claude Code cloud environment.

- **Form.** An unencrypted OpenSSH private key, either as the PEM text
  or as its base64, since a settings page may not keep newlines. A
  value that is neither is refused with a message that does not echo
  it.
- **Order.** It is the key named first: with no sign-in kept, `aries`
  offers that key and no other, as `ARIES_KEY_FILE` does. Both set is
  refused, naming both variables; it wins over `key:`.
- **Never seen again.** Never printed, never in argv, never in a log or
  span; `doctor` and `whoami` say "from `ARIES_KEY`" and the
  fingerprint.
- **Never passed on.** `aries` removes `ARIES_KEY` from the environment
  of every process it starts: git, gh, gcloud, the credential helpers,
  a dispatched run, a command under `aries lock run`, anything else it
  executes. One function builds a child's environment, and a test holds
  every place `aries` starts a process to it, as
  `internal/credential`'s test holds its argv.
- **What it does not hide.** The harness started `aries` with the
  variable, so the agent's own shell has it too, as it could read a
  0600 key file. The defense is the principal's: its own, with no more
  rights than the workers need, and a key with an end, rotated before
  it.

## 6. The cloud path

One way, documented in slice 5 and tested by setup's and `doctor`'s
tests under a temporary home directory:

1. **Principal.** An agent principal for the environment, owned by the
   person, with a key that has an end
   ([agents.md](../agents.md#agents-in-claude-code-cloud-sessions)).
2. **Variables.** `ARIES_KEY` holding the key, and the git author.
3. **Network.** The server's host allowed.
4. **Setup script**, with no secret in it: install `aries`, write the
   checkout's `.aries.yaml` (it holds no secret), then `aries setup
   claude-code --global --dir CHECKOUT --write`, which writes the
   user-scope MCP entry and hooks as `aries -C CHECKOUT …`, so the tools
   and `prime` load wherever the session starts. Last, `aries -C
   CHECKOUT doctor`, whose output the setup log keeps and whose failure
   does not stop the setup.
5. **The session.** Started on the one repository where possible; on
   several, the user-scope entry still loads the tools.

`--dir` writes the same entry Claude Desktop's setup does, at user
scope, and `--check` and `--remove` read it the same way. Nothing in
the path is specific to one organization (rule 1).

## 7. Toward sign-in

The project's direction is to sign people and workloads in through
their identity provider (`aries login`, workload sign-in) and to move
away from SSH keys over time. This design is built so that move
changes the credential and nothing else:

- `doctor`'s `credential` and `offer` steps cover sign-ins from the
  start: a kept sign-in, its provider and its end, and a server that
  offers login but not keys.
- `ARIES_KEY` is a bridge for environments with no workload token to
  exchange. Where a platform issues one (GitHub Actions, Google Cloud,
  Azure today), the recipe is `aries login --workload KIND` and no key.
  When a cloud agent environment issues one, its recipe becomes the
  same, and `ARIES_KEY` stays only for servers that still take keys.
- The setup script, the MCP entry, the hooks and `doctor` do not change
  with the credential.

## 8. Slices

| # | Issue | Change | Tests |
|---|---|---|---|
| 1 | ar-fkmvq524 | this note | `go test ./scripts/` |
| 2 | ar-3nzpitph | `aries doctor`: §3 | each step's cases; the connect steps end to end; every failing step has a fix; no output carries a key, a token or a variable's value |
| 3 | ar-duwvb3no | `prime` and the hook: §4; the pointer block | the hook's output per case; the prime budget |
| 4 | ar-a5ytllsd | `ARIES_KEY` (§5) and `setup --global --dir` (§6) | key forms and refusals; the environment of every child process; setup's files under a temporary home, with `--check` and `--remove` |
| 5 | ar-33zmcm2n | `docs/setup.md`, by environment, with every `doctor` failure and its fix; the no-tools fallback in `AGENTS.md` and `docs/agents.md` | a test in `scripts/` holds the page's table to `doctor`'s steps |

Slices 3 and 4 need 2; slice 5 needs 3 and 4.
