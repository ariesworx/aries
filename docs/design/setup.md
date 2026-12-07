# Setting up an agent: the map, `aries doctor` and the cloud path

Design, 7 December 2026, proposed, following the plan the maintainer
approved the same day (ar-fkmvq524, epic ar-nuv4zy53). Nothing in it is
built yet; each slice in [§9](#9-slices) is an issue of its own and
gets an **As built** note here when it lands. The maintainer's answers
to the questions its review raised are in
[§8](#8-the-maintainers-answers).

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
- Which ways in the server offered was found by hand.
- Claude Code's auto-mode classifier refused `aries lock acquire`, the
  CI log reads, and a worker's message to its coordinator; the
  repository's guard policy refused every `gh api` call, the read-only
  CI reads the workflow expects among them.
- A `.aries.yaml` that is never committed must be found: outside a
  checkout `aries` finds none and needs `-C`, and `aries admin key add
  NAME FILE` reads a relative FILE from that `-C` directory, not the
  shell's.

Each piece is documented somewhere. What is missing is one check that
walks them in order and names the first broken one with its fix, one
short way to set up a cloud environment, and a fallback for an agent
whose tools did not load.

## 2. The map

### 2.1 The pieces

| Piece | Where it lives | Who sets it | How it fails | What is seen today |
|---|---|---|---|---|
| `aries` on `PATH` | the install (`install.sh`, a package, the setup script) | the person, or the environment's setup script | missing, or an older release than the server | the harness's "command not found" for the MCP server; the guard hook's deny; `version` refusal (exit 3) |
| `.aries.yaml` | the top of the checkout, untracked in this repository; a linked worktree reads the main worktree's | a project admin prints it, each person keeps it | not found from the start directory; a mode others can write (Unix) | `.aries.yaml not found here or in any parent directory` from a command; the SessionStart hook prints nothing |
| Transport and auth | `server.url` (HTTPS) or `server.host` (SSH) in `.aries.yaml`; `transports:` and `login:` on the server | the operator | unreachable host, a firewall or an allow list, a transport the server has off; `aries` connects directly and does not use `HTTPS_PROXY` | `unavailable` with the dial error; `auth` with "no key known" |
| Identity | over HTTPS a sign-in under the data directory (`aries login`, `--workload`), then keys: `ARIES_KEY_FILE`, `key:`, `~/.ssh` defaults, ssh-agent | the person; an admin adds the public key or the invitation | no key, a key the server does not know, an ended key or sign-in, a mode others can read (Unix) | `auth` refusals naming the keys offered; a wrapper's key file that does not exist yet |
| Membership | the control store | a project admin | a principal that is not a member, or is disabled | `auth` or `denied` at the handshake |
| MCP entry | `.mcp.json` (project), `~/.claude.json` (user scope), each harness's file ([agents.md](../agents.md#set-up-an-agent)) | `aries setup AGENT --write`, or by hand | not in the start directory's scope; no `-C` outside a checkout; two scopes defining `aries` | no `aries` tools, silently; Claude Code's "Conflicting scopes" warning, which is harmless |
| MCP approval | Claude Code's project approval, Codex's trust, Gemini's folder trust, Cursor's toggle | the person, once per project | not yet approved | the tools are absent until the prompt is answered |
| SessionStart hook | `.claude/settings.json` and each harness's hook file | `aries setup` | not in scope from the start directory | no `prime` in context, silently |
| Guard policy and snapshot | `.aries/guard.yaml` on the default branch; the session's snapshot in the data directory | the project; the hook takes the snapshot | policy missing, `origin` not fetched, a deny the workflow did not expect | a deny with its fix; a context line "policy not applied" |
| Claude Code permissions | `permissions` in settings, and the auto-mode classifier | the person, the project, the harness | a refusal no rule in the repository explains | "denied" with no fix aries controls |
| Git identity | `GIT_AUTHOR_*` in the environment, git config | the person or the environment | no author; a committer override where the harness signs as committer | a failing contributor agreement check; Unverified commits |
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
| Claude Desktop | One user-level entry per checkout, named `aries-<directory name>` and running `aries -C DIR mcp`, with no hooks. |
| A local coordinator | A person's machine running a coordinator agent that starts cloud workers: a principal of its own, distinct from the workers' and the person's; whatever transport reaches the server from there (HTTPS, or SSH through IAP); and the cloud tools that start sessions. Only docs change for it (slice 5). |

## 3. `aries doctor`

A CLI command, never an MCP tool (rule 12): it is most needed when the
tools are missing. `aries doctor [--json] [--setup]`, with `-C DIR` as
every command takes it. It opens no write, prints no key, token, DSN or
environment variable's value (rule 2), and every line that fails or
warns carries one fix (rule 11). It builds and runs on Linux, macOS and
Windows (rule 14); checks that read a harness's files read that
system's paths, and a fix that is a mode change on Unix (`chmod 600
PATH`, `chmod go-w PATH`) is not given on Windows, where `aries` checks
no modes.

`--setup` is for a setup script, which runs before the session and
cannot see the environment's variables: it runs the steps through
`offer`, prints the credential and `accepted` steps as `skip` with that
reason, then the agent-environment steps; a failure in a skipped step
cannot be seen there, and the session's own `doctor` finds it.

### 3.1 Output

One line per step: `ok`, `FAIL`, `warn`, `skip` (a step the chain did
not reach) or `note`, the step's name and what was found, and under a
`FAIL` or `warn` a `fix:` line. The exit code is 1 when any step failed
and 0 otherwise. `--json` prints one document with a `steps` array of
`{step, status, found, fix}`. For example:

```text
ok    version     aries vX.Y.Z (/usr/local/bin/aries, the one on PATH)
ok    start       /home/alice, in Claude Code (cloud session 3f1c…)
FAIL  config      .aries.yaml not found in /home/alice or above; /home/alice/app/.aries.yaml is one directory down
      fix: start the session in /home/alice/app, or run aries -C /home/alice/app …; for the MCP entry, aries setup claude-code --global --dir /home/alice/app --write
skip  reach       (needs config)
…
warn  mcp         aries is defined at user scope (aries -C /home/alice/app mcp) and in /home/alice/app/.mcp.json
      fix: none needed: Claude Code's "Conflicting scopes" warning is harmless when both run aries for the same checkout
```

### 3.2 The chain

Each step needs the one before, so the chain stops at its first
failure, and the steps after it print `skip` with what they need.

| Step | Checks | Fails with | Fix |
|---|---|---|---|
| `version` | this binary's version; the `aries` on `PATH` is this one | another `aries` first on `PATH` (warn) | name the one to keep, or `aries upgrade` |
| `start` | the start directory, and the harness from its variables. `client.HarnessFromEnv` reads `ARIES_HARNESS`, `CLAUDECODE` and `GEMINI_CLI` today; this step adds `CLAUDE_CODE_REMOTE` for a cloud session, and each harness's own variable where it has one | never fails | |
| `config` | `.aries.yaml` from `-C` or the start directory, where the search stopped and why (top of a repository, home directory) | not found; a `.aries.yaml` one directory down is named | start there, or `-C DIR`; the MCP entry's `--dir` |
| `config-file` | a regular file, valid; on Unix the user's own and writable by no one else | the loader's own refusal | the loader's own fix |
| `transport` | HTTPS or SSH, from `server.url`, `server.host` and `ARIES_TRANSPORT` | a transport the file does not name | the loader's fix |
| `reach` | DNS, TCP and TLS (with `server.ca`) each on its own; over SSH the pinned host key. `aries` dials directly: with `HTTPS_PROXY` set and the direct dial failing, it says that `aries` does not use the proxy | each layer as its own message | the layer's fix: the host in `.aries.yaml`, the network's allow list, a direct route or a bridge to the server |
| `offer` | over HTTPS, `/.well-known/aries`: the transports, the `auth` methods (`key` always) and the login providers and workload providers the server offers, against what this client would present | a sign-in kept here for a provider the server no longer offers | `aries login` |
| `credential` | what would be presented, in the order `aries` uses ([cli.md](../cli.md#your-key-is-your-identity)): over HTTPS only, a sign-in kept here (provider, id, its end); then the key variable of [§5](#5-a-key-in-the-environment), `ARIES_KEY_FILE`, `key:`, the default identities, ssh-agent; each file skipped and why; a fingerprint or a sign-in id, never the key or the token | nothing to present; a key file others can read (Unix); a sign-in that has ended; two key variables set | `aries login`; the variable to set, by name; `chmod 600 PATH`; unset one of the two |
| `accepted` | the handshake: the principal, the project, membership, and the protocol, which only the handshake decides | the server's refusal, quoted, with its own fix | the server's fix, for the person ("ask a project admin to add PRINCIPAL"); `aries upgrade` for a version refusal |
| `clock` | the server's time against this machine's: the HTTPS `Date` header, or `who`'s `now` over SSH | skew over a minute (warn), over five (fail) | correct the machine's clock |

No step needs a protocol change: the welcome, `/.well-known/aries`
(which carries the release version, not the protocol range), the
`Date` header and `who` already carry what each reads.

### 3.3 The agent's environment

These steps read files and variables, not the server, so each runs
after a chain failure too and is reported on its own (maintainer, 7
December). With no harness detected, `doctor` checks Claude Code's
files when the directory has them and says which harness it assumed.

| Step | Checks | Fails or warns with | Fix |
|---|---|---|---|
| `mcp` | an `aries` entry this harness reads from the start directory: project scope there, user scope, local scope, or the desktop app's `aries-<directory name>`; with `-C DIR` when the start directory is not in a checkout | none in scope (fail); one without `-C` outside a checkout (fail); `aries` in two scopes (warn, harmless) | `aries setup AGENT --write` in the checkout, or `--global --dir DIR` |
| `approval` | the harness's record that the project's server is approved or trusted, where it keeps one | a record that says not approved (warn); no record is a `note` | approve it when the harness asks; Cursor: turn it on in its settings |
| `hook` | the SessionStart hook in a file this harness reads from the start directory | none in scope (warn) | as for `mcp` |
| `loaded` | whether this session's tools loaded cannot be read from outside the agent; `doctor` says how to tell | always a `note` | the agent looks for tools named `mcp__aries__*` (`mcp__aries-NAME__*` for a desktop entry) |
| `guard` | `.aries/guard.yaml` on `origin`'s default branch; this session's snapshot; and which of the commands an agent's workflow needs the policy refuses, from the list in [§3.4](#34-the-known-refusals) | no snapshot for this session (warn); a needed command refused (warn) | fetch `origin` and start a new session; the policy's deny and its own fix |
| `permissions` | Claude Code's `permissions.deny` and `allow` rules that match the same commands; that the classifier may still refuse | a deny rule (warn); the classifier is named, never checked | the rule's file; the docs' list ([§3.4](#34-the-known-refusals)) |
| `git` | an author from `GIT_AUTHOR_NAME` and `GIT_AUTHOR_EMAIL`, or `user.*`, said to be set, never printed; and no committer override where the harness signs commits as their committer (Claude Code in the cloud), which leaves a signature that matches no one ([agents.md](../agents.md#agents-in-claude-code-cloud-sessions)) | no author (warn); a committer override there (warn) | set the author in the environment; unset the committer |
| `gh` | `gh` on `PATH`, and `gh auth status`'s exit status, which also covers no token; never its output | absent or signed out (warn) | install `gh`, or `gh auth login`; in a cloud session, the harness's GitHub connection |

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

The hook already never fails, prints one document in the harness's
format, and has 10 seconds in all. Three changes:

1. **A failed connection reports the chain.** When `prime` cannot
   connect and has no cached copy to show, the hook's one-line note is
   `doctor`'s step for that failure, made from the failed dial's own
   error and the local steps before it (`config`, `transport`,
   `credential`), with its fix, quoted as today. It dials nothing a
   second time, so it fits in what is left of the 10 seconds.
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
uses `doctor`'s steps only when it fails.

**What holds when an agent uses the CLI.** Rule 12 keeps admin acts out
of the MCP tools; the fallback gives an agent the whole CLI, so these
are what still hold there. The session is the harness's
(`CLAUDE_CODE_SESSION_ID`, `ARIES_SESSION`), never `cli`, so passing,
waiving or rearming a gate is refused as it is over MCP. Admin ops are
refused by the server's authorization unless the principal is an
admin, which an agent's principal should never be. The guard has no
built-in deny for `aries admin`; a project that wants one adds it to
its policy.

## 5. A key in the environment

The private key itself in an environment variable, read by `aries`
directly, with no file and no wrapper (maintainer, 7 December). It is
for an environment that can hold a secret in a variable but has no step
that can write a file from one, as a Claude Code cloud environment.

### 5.1 Its name

The plan named it `ARIES_KEY`. That name is reserved today as one
`aries` never reads: deployments used it for a secret holding a key's
text, piped to `ssh-add`, so `aries` ignores it rather than take it as
a key (`client.EnvNotRead`, `internal/client/config.go`; the
connection's notice in `conn.go`; `defaults_test.go`; docs/cli.md,
Environment variables; docs/security-model.md). Reading it would
reverse that decision, and a deployment that sets it for `ssh-add`
would find it read, preferred over `key:`, refused beside
`ARIES_KEY_FILE`, and refused when it holds a passphrase-protected key.
So the key variable is a fresh one, **`ARIES_PRIVATE_KEY`**, and
`ARIES_KEY` stays reserved and never read, as today, with no migration
(maintainer, 7 December; [§8](#8-the-maintainers-answers), question 1). Slice 4
records it as a numbered decision in `docs/design/aries.md` §14 and
adds the new variable beside `ARIES_KEY` in docs/cli.md's Environment
variables and docs/security-model.md. Below, it is "the key variable".

### 5.2 How it is read

- **Form.** An unencrypted OpenSSH private key, either as its PEM text
  or as the base64 of the whole PEM text, header and footer lines
  included, since a settings page may not keep newlines. A value that
  is neither is refused with a message that does not echo it. Use an
  ed25519 key: its text is short, where an RSA key's base64 passes 1024
  characters, more than Windows' `setx` keeps.
- **Order.** It is the first key: with no sign-in kept (over HTTPS),
  `aries` offers that key and no other, as `ARIES_KEY_FILE` does. Both
  variables set is refused, naming both, with the fix to unset one; it
  wins over `key:`.
- **Never seen again.** Never printed, never in argv, never in a log or
  span; `doctor` and `whoami` say "from" the variable's name and give
  the fingerprint.
- **Passed on.** The variable reaches every process `aries` starts, as
  any other variable does: a dispatched run and `lock run`'s command
  need the identity for the `aries` they run, and the environment has
  already given it to every process in the container, so removing it
  from `aries`'s own children would hide nothing (maintainer, 7
  December; [§8](#8-the-maintainers-answers), question 2).

### 5.3 What it exposes

A key in the environment is wider than a 0600 file, and the design
says so rather than hides it:

- The environment gives it to every process in the container: the
  harness, the agent's shell, tests, install scripts, any third-party
  command, and every process `aries` starts. Only a personal
  environment carries it.
- A prompt-injected agent can print it, or send it anywhere the network
  allows; a key lasts until its end, where a sign-in's token lasts a
  day and is bound to a key the agent never sees.
- A cloud environment's variables are stored in plain text in its
  settings, and every session on an environment shared with an
  organization signs in as that principal. Use a personal environment
  for it; [§6.1](#61-an-environment-shared-with-an-organization) gives
  the shared path.

So the key's principal is one of kind `agent`, owned by the person,
with no admin role and no more membership than the work needs, and the
key has an end and is rotated before it. The cloud path moves to a
sign-in when the platform gives one ([§7](#7-toward-sign-in)).

## 6. The cloud path

One way, documented in slice 5 and tested by setup's and `doctor`'s
tests under a temporary home directory. It is for an environment
dedicated to one checkout: the hooks it writes run in every session on
the environment, and would prime that checkout's project in a session
on any other repository.

1. **Principal.** An agent principal for the environment, owned by the
   person, with a key that has an end
   ([agents.md](../agents.md#agents-in-claude-code-cloud-sessions)).
2. **Variables**, on a personal environment: the key variable holding
   the key ([§5](#5-a-key-in-the-environment)), and the git author.
3. **Network.** The server's host allowed. `aries` dials it directly,
   not through the session's proxy, so the host must be reachable that
   way or bridged.
4. **Setup script**, with no secret in it: install `aries`, write the
   checkout's `.aries.yaml` (it holds no secret), then `aries setup
   claude-code --global --dir CHECKOUT --write`. Last, `aries -C
   CHECKOUT doctor --setup`, whose output the setup log keeps and whose
   failure does not stop the setup.
5. **The session.** Started on the one repository where possible; on
   several, the user-scope entries still load the tools and hooks.

What `--global --dir CHECKOUT` writes, at user scope:

- **The MCP entry** named `aries`, the same name as the checkout's
  `.mcp.json`, running `aries -C CHECKOUT mcp`. A session started in
  the checkout then has `aries` in two scopes; Claude Code loads one
  (the project's) and warns of "Conflicting scopes", which is harmless
  since both reach the same project, and the tools are `mcp__aries__*`
  either way. It is not Claude Desktop's entry, which is named
  `aries-<directory name>` so that several checkouts coexist; a second
  name here would load two servers and two sets of tools in the
  checkout.
- **The hooks**: `aries -C CHECKOUT prime --hook` and the usage hooks.
  In a session started in the checkout the project's own hooks run
  too, so `prime --hook` given `-C` prints nothing when the hook's
  working directory is inside CHECKOUT and that checkout's settings
  hold the same hook: `prime` runs once.
- **The guard**, which `--global` writes today for no one: the
  PreToolUse hook as `aries -C CHECKOUT guard --hook` and the coarse
  copy of the policy in `permissions.deny`, taken from CHECKOUT's
  policy. The snapshot `prime --hook` takes reads CHECKOUT's
  `origin` when `-C` is given, where today it reads the hook's working
  directory first (`runner.guardSnapshot`), which outside the checkout
  is no repository and gets the built-in denies alone.

`--check` and `--remove` read the same entries. Nothing in the path is
specific to one organization (rule 1).

### 6.1 An environment shared with an organization

The path above is for a personal environment, which is what to use for
now (maintainer, 7 December). On an environment shared with an
organization, every member can read its variables in plain text, and
every member's sessions on it sign in as the one principal its key
belongs to. So a shared environment never carries a person's key, nor
the key of a principal that is any one person's agent. Its paths, in
the order to prefer them:

1. **A sign-in per session.** Each session signs in as its own person's
   or agent's principal: by workload sign-in, once the platform issues
   a token for the session and the server has a workload provider for
   it, with no secret in the environment at all; or by `aries login`,
   which needs a person at each session's start and so suits a
   coordinator's session, not a worker's. This is the direction
   ([§7](#7-toward-sign-in)).
2. **A service principal of its own**, until then: a principal of kind
   `agent` named for the environment, not for a person, and owned by the
   admin who answers for the environment (for example
   `team-cloud-agents`), a
   member of the projects the environment works on and of no others,
   with no admin role, and a key with a short end, rotated by that
   admin. Its key is the environment's `ARIES_PRIVATE_KEY`. Every
   member's work on it is that principal's, told apart only by session
   ids, which the server does not check; so it suits agent work whose
   claims, handoffs and comments need not name a person.

`doctor`'s `credential` step says which applies when it can tell: a key
variable in a session whose harness reports a shared environment is a
`warn` naming this section. Slice 4 builds what 2 needs (nothing beyond
the key variable and the cloud path) and the warning where the harness
says so; slice 5 documents both paths; path 1 waits for a platform
token and its workload provider, which are not built.

## 7. Toward sign-in

The project's direction is to sign people and workloads in through
their identity provider (`aries login`, workload sign-in) and to move
away from SSH keys over time. This design is built so that move
changes the credential and nothing else:

- `doctor`'s `credential` and `offer` steps cover sign-ins from the
  start: a kept sign-in, its provider and its end, and the providers
  the server offers.
- The key variable is a bridge for environments with no workload token
  to exchange. Where a platform issues one (GitHub Actions, Google
  Cloud, Azure today), the recipe is `aries login --workload KIND` and
  no key. When a cloud agent environment issues one, its recipe
  becomes the same, and the key variable stays only for servers that
  still take keys. A server setting that turns key sign-in off is not
  built; `doctor`'s `offer` step reads `auth` so that it needs no
  change when one is.
- The setup script, the MCP entry, the hooks and `doctor` do not change
  with the credential.

## 8. The maintainer's answers

Two questions the review of this note raised, both answered by the
maintainer on 7 December.

1. **The key variable's name.** Decided 7 December: a fresh variable,
   `ARIES_PRIVATE_KEY`; `ARIES_KEY` stays reserved and never read, with
   no migration (§5.1).
2. **Children.** Decided 7 December: the variable passes through to
   every process `aries` starts (§5.2). Removing it from every child
   would break the cases where `aries` starts `aries`, or a command
   that does: the dispatcher's runs and its calls of `aries` in the
   run's session (`internal/dispatch/exec.go`), `aries lock run …
   -- claude -p`, whose `aries mcp` needs the identity
   (`internal/cli/lock.go`), and any `lock run` whose command calls
   `aries`; and it would hide nothing the environment had not already
   given every process. The end state is better: `aries` signs in once
   and gives the processes it starts a short-lived sign-in token, bound
   to a key they never see, in place of the key. That needs the
   server's sign-in to issue one for the principal, and is
   ar-nj7chefw, under this epic.

## 9. Slices

| # | Issue | Change | Tests |
|---|---|---|---|
| 1 | ar-fkmvq524 | this note | `go test ./scripts/` |
| 2 | ar-3nzpitph | `aries doctor`: §3 | each step's cases; the connect steps end to end; every failing step has a fix; no output carries a key, a token or a variable's value |
| 3 | ar-duwvb3no | `prime` and the hook: §4; the pointer block | the hook's output per case; the prime budget |
| 4 | ar-a5ytllsd | `ARIES_PRIVATE_KEY` (§5); `setup --global --dir` with the guard (§6); the shared-environment warning (§6.1) | key forms and refusals; the variable never printed, logged or in argv; setup's files under a temporary home, with `--check` and `--remove`; `prime` once in the checkout |
| 5 | ar-33zmcm2n | `docs/setup.md`, by environment, with every `doctor` failure and its fix, and personal and shared cloud environments (§6.1); the no-tools fallback in `AGENTS.md` and `docs/agents.md` | a test in `scripts/` holds the page's table to `doctor`'s steps |

Slices 3 and 4 need 2; slice 5 needs 3 and 4. ar-nj7chefw, the
short-lived sign-in for children (§8, question 2), comes after them
and needs the server's sign-in.

Slice 5 divides the guides this way: `docs/agents.md` keeps "Set up an
agent" (what `aries setup` writes for each harness) and the reference
sections; `docs/setup.md` takes the recipe for each environment, the
cloud one included, and the failure table, and `agents.md`'s "Agents
in Claude Code cloud sessions" keeps its notes on briefs, Postgres and
pull requests and points to `setup.md` for the environment itself.
