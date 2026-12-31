# Setting up an agent: the map, `aries doctor` and the cloud path

Design, 7 December 2026, proposed, following the plan the maintainer
approved the same day (ar-fkmvq524, epic ar-nuv4zy53). Nothing in it is
built yet; each slice in [§9](#9-slices) is an issue of its own and
gets an **As built** note here when it lands. (31 Dec 2026: slices 2 to 4 are built and
shipped in v0.11.0 (§3.6, §4 and §6.2, As built), but for §6.1's
warning of a shared environment (ar-a5ytllsd, open); slice 5,
[docs/setup.md](../setup.md), shipped in v0.12.0, as did the client
through a `CONNECT` proxy (§3.6, As built, 16 December 2026).) The maintainer's answers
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
tools are missing. `aries doctor [--json] [--setup] [--step NAME]`,
with `-C DIR` as every command takes it. It opens no write, prints no
key, token, DSN or environment variable's value (rule 2), and every
line that fails or warns carries one fix (rule 11). It builds and runs
on Linux, macOS and Windows (rule 14); checks that read a harness's
files read that system's paths, and a fix that is a mode change on
Unix (`chmod 600 PATH`, `chmod go-w PATH`) is not given on Windows,
where `aries` checks no modes.

- `--setup` is for a setup script, which runs before the session and
  cannot see the environment's variables: it runs the steps through
  `sign-in-methods`, prints `credential` and `access` as `skip` with
  that reason, then the agent-environment steps. A failure in a
  skipped step cannot be seen there; the session's own `doctor` finds
  it.
- `--step NAME` runs one step, and the chain steps it needs before it,
  printing only that step: a recheck after a person's fix.

### 3.1 Output

**Text.** One line per step: its status (`ok`, `FAIL`, `warn`, `skip`
for a step the chain did not reach, or `note`), its name and what was
found; then, under a `FAIL` or `warn`, one fix per line, each naming
who carries it out. The last line is the result. For example:

```text
ok    version          aries vX.Y.Z ("/usr/local/bin/aries", first on PATH)
ok    harness          Claude Code, cloud session, started in "/home/alice"
FAIL  config           "/home/alice/app/.aries.yaml" is one directory down; .aries.yaml not found here or above: the search stopped at your home directory
      fix (agent): run aries -C '/home/alice/app' doctor, and pass -C '/home/alice/app' to every aries command
      fix (person): stop and tell the user: start sessions in "/home/alice/app"
skip  transport        (needs config)
…
note  mcp              Claude Code warns "Conflicting scopes", which is harmless: aries is defined at user scope and in "/home/alice/app/.mcp.json"
result                 aries does not work from here: config
```

**Who acts, and then what.** Every fix has an actor and a next step:

- `who` is `agent`, `person` or `admin`. A fix an agent may carry out
  is a read-only command, or a flag on its next `aries` call (`-C
  DIR`). Every other fix is the person's or an admin's: `setup
  --write`, `aries login`, any key, key file, key variable or `key:`,
  settings and approvals, the clock, membership. When the `harness`
  step finds an agent's harness, each person's or admin's fix is
  printed `stop and tell the user: …`. Where a step has two fixes, the
  agent's comes first.
- `then` is `retry` (after the fix, in this session), `restart` (in a
  new session) or `stop` (for the need this step serves, until a person
  acts).

**Statuses.** `warn` means something to act on, so a finding that needs
nothing is a `note`, never a `warn` whose fix is "none needed". `FAIL`
is for what stops `aries` working from here or the harness loading it.

**The result.** The last line says whether `aries` works from here
(every chain step `ok`) and names what is not set up for this harness:
`result  aries works from here; not set up for this harness: mcp`. So
an agent whose tools did not load sees in one line that the CLI works
([§4](#4-prime-the-sessionstart-hook-and-the-fallback)). The exit code
is 1 when any step failed and 0 otherwise (rule 13): with the tools not
loaded, `doctor` exits 1 and still says the CLI works.

**`--json`.** One document, versioned and stable:

```json
{"doctor": 1, "usable": true, "steps": [
  {"step": "config", "status": "fail", "found": "…", "fixes": [
    {"fix": "…", "who": "agent", "then": "retry"},
    {"fix": "…", "who": "person", "then": "restart"}]}
]}
```

`status` is lowercase (`ok`, `fail`, `warn`, `skip`, `note`); `fixes`
is always an array of `{fix, who, then}`, the agent's first, and is
absent when there is none; `found` is capped at about 200 characters,
keeping paths whole. Step names
are recorded in `testdata/names.golden` and held by a test, as
`TestNamesKept` holds the telemetry's, since slice 5's docs table and
agents' scripts key on them.

**Words.** What `doctor` prints names things as an agent and a person
see them: a directory, a file, a variable by its name, a command. It
does not say "chain", "welcome", "snapshot", "coarse copy" or "pointer
block", and it says the agent has **no credential here**, never "no
identity": the principal is what the server answers, at `access`.

**Whose text.** Every fix `doctor` prints is `aries`'s own, given
plainly. Only `access` quotes the server: its message and fix are the
server's, quoted as untrusted, as the hook quotes them today. Within
`aries`'s own words, what comes from outside is quoted
(`strconv.Quote`) as well as escaped: a server's or a proxy's text, a
certificate's, the names `/.well-known/aries` gives, a repository's file
and directory names, its branches' names and what git says of it, the
data directory `ARIES_DATA_DIR` names, and a cloned `.aries.yaml`'s
values and keys.

### 3.2 The chain

Each step needs the one before, so the chain stops at its first
failure, and the steps after it print `skip` with what they need.

| Step | Checks | Fails with | Fix (who, then) |
|---|---|---|---|
| `version` | this binary's version; the `aries` on `PATH` is this one | another `aries` first on `PATH` (warn) | name the one to keep, or `aries upgrade` (person, restart) |
| `harness` | the harness from its variables, and the directory it started in. `client.HarnessFromEnv` reads `ARIES_HARNESS`, `CLAUDECODE` and `GEMINI_CLI` today; this step adds `CLAUDE_CODE_REMOTE` for a cloud session, and each harness's own variable where it has one | never fails | |
| `config` | `.aries.yaml` from `-C` or the start directory, where the search stopped and why (top of a repository, home directory) | `-C DIR` names no directory (`-C /x: no such directory`); not found, with a `.aries.yaml` one directory down named | retry with the right path (agent, retry); pass `-C DIR` (agent, retry), and start sessions there or `setup --global --dir` (person, restart) |
| `config-file` | a regular file, valid; on Unix the user's own and writable by no one else | the loader's own refusal | the loader's own fix (person, retry) |
| `transport` | HTTPS or SSH, from `server.url`, `server.host` and `ARIES_TRANSPORT` | a transport the file does not name | the loader's fix (person, retry) |
| `reach` | DNS, TCP and TLS (with `server.ca`) each on its own; over SSH the pinned host key. `aries` dials directly: with `HTTPS_PROXY` set and the direct dial failing, it says that `aries` does not use the proxy | each layer as its own message | the layer's fix: the host in `.aries.yaml`, the network's allow list, a direct route or a bridge to the server (person, stop) |
| `sign-in-methods` | over HTTPS, `/.well-known/aries`: the transports, the `auth` methods (`key` always) and the login providers and workload providers the server offers, against what this client would present | a sign-in kept here for a provider the server no longer offers | `aries login` (person, retry) |
| `credential` | what would be presented, in the order `aries` uses ([cli.md](../cli.md#your-key-is-your-identity)): over HTTPS only, a sign-in kept here (provider, id, its end); then `ARIES_PRIVATE_KEY` ([§5](#5-a-key-in-the-environment)), `ARIES_KEY_FILE`, `key:`, the default identities, ssh-agent; each file skipped and why; printed as `from ARIES_PRIVATE_KEY (SHA256:…)`, a fingerprint or a sign-in id and nothing else of a key | no credential here; `ARIES_KEY_FILE` (or `key:`) names PATH, which does not exist yet; a key file others can read (Unix); a sign-in that has ended; `ARIES_PRIVATE_KEY` and `ARIES_KEY_FILE` both set. `ARIES_KEY` set is a `note`: never read; the person sets `ARIES_PRIVATE_KEY` instead | create the file before `aries` runs (the setup script or wrapper that writes it), or set `ARIES_PRIVATE_KEY`; `aries login`; `chmod 600 PATH`; unset one of the two. All (person, stop): an agent never sets, unsets or edits a key, a key file, a key variable or `key:` |
| `access` | the handshake: the principal, the project, membership, and the protocol, which only the handshake decides | the server's refusal, quoted, with its own fix | the server's fix (person or admin, stop): "ask a project admin to add PRINCIPAL"; `aries upgrade` for a version refusal (person, restart) |
| `clock` | the server's time against this machine's: the HTTPS `Date` header, or `who`'s `now` over SSH | skew over a minute (warn), over five (fail) | correct the machine's clock (person, retry) |

No step needs a protocol change: the welcome, `/.well-known/aries`
(which carries the release version, not the protocol range), the
`Date` header and `who` already carry what each reads.

### 3.3 The agent's environment

These steps read files and variables, not the server, so each runs
after a chain failure too and is reported on its own (maintainer, 7
December). With no harness detected, `doctor` checks Claude Code's
files when the directory has them and says which harness it assumed.

| Step | Checks | Fails or warns with | Fix (who, then) |
|---|---|---|---|
| `mcp` | an `aries` entry this harness reads from the start directory: project scope there, user scope, local scope, or the desktop app's `aries-<directory name>`; with `-C DIR` when the start directory is not in a checkout | none in scope (fail); one without `-C` outside a checkout (fail); `aries` in two scopes (note, harmless) | `aries setup AGENT --write` in the checkout, or `--global --dir DIR` (person, restart) |
| `approval` | the harness's record that the project's server is approved or trusted, where it keeps one | a record that says not approved (warn); no record is a `note` | approve it when the harness asks; Cursor: turn it on in its settings (person, restart) |
| `hook` | the SessionStart hook in a file this harness reads from the start directory | none in scope (warn) | as for `mcp` (person, restart) |
| `loaded` | whether this session's tools loaded cannot be read from outside the agent; `doctor` says how to tell | always a `note` | the agent looks for tools named `mcp__aries__*` (`mcp__aries-NAME__*` for a desktop entry) |
| `guard` | `.aries/guard.yaml` on `origin`'s default branch; this session's copy of it; and, for each need of an agent's workflow in [§3.4](#34-the-known-refusals), whether some command that meets it runs: a deny's own suggested commands are checked against the other refusals there | no copy for this session (warn); a need with no allowed way in this session (warn), naming the deny and why its suggestion cannot run, e.g. `no allowed way to read CI checks in this session: .aries/guard.yaml deny 2 refuses "gh api", and its fix (gh pr checks) needs GraphQL, which this session refuses` | fetch `origin` (agent, retry), then the person starts a new session (person, restart); change the policy by pull request, or have the coordinator read CI (person, stop for that need) |
| `permissions` | Claude Code's `permissions.deny` and `allow` rules that match the same commands; that the classifier may still refuse | a deny rule (warn); the classifier is a `note`, never checked | the rule's file (person, stop for that need) |
| `git` | an author from `GIT_AUTHOR_NAME` and `GIT_AUTHOR_EMAIL`, or `user.*`, said to be set, never printed; and no committer override where the harness signs commits as their committer (Claude Code in the cloud), which leaves a signature that matches no one ([agents.md](../agents.md#agents-in-claude-code-cloud-sessions)) | no author (warn); a committer override there (warn) | set the author in the environment; unset the committer (person, restart) |
| `gh` | `gh` on `PATH`, and `gh auth status`'s exit status, which also covers no token; never its output. Where running it meets the harness's permission check, `skip` with that reason | absent or signed out (warn) | install `gh`, or `gh auth login`; in a cloud session, the harness's GitHub connection (person, restart) |

### 3.4 The known refusals

Refusals that come from outside `aries`, which `doctor` and the docs
name and nothing writes rules for (maintainer, 7 December: setup
writes no permission allow rules). The needs `guard` and `permissions`
check are an agent's workflow's: push its branch, read its pull
request, read its checks and their logs, take a lock.

- Claude Code's auto-mode classifier has refused `aries lock acquire`,
  the CI log reads through `gh api`, a read-only `gh pr checks`, and a
  cloud worker's message to its coordinator session. It gives no fix.
  It decides only what no rule names: a call a narrow
  `permissions.allow` rule names resolves without it, in auto mode too,
  so a repository's maintainer lifts a refusal by adding one by hand
  (17 December 2026: the CI reads, and a cloud worker's run slot,
  `aries lock acquire dispatch/runs/*`, ar-73ah6jma); setup still writes
  none.
- A project whose guard policy denies `gh api` outright refuses the
  read-only reads of a pull request's checks and logs, and its fix
  suggests `gh pr` and `gh run` commands, which a cloud session
  refuses; [agents.md](../agents.md#the-guard-claude-code) gives the
  allowed `gh api` form.
- A cloud session reaches GitHub through REST alone: `gh pr` and
  GraphQL are refused.

**What an agent does with a refusal.** A refusal by the guard, the
permission classifier or a permissions rule is final for that command
in this session. The agent does not rephrase, wrap, split or re-route
the command (another program, `env`, `curl`) to get past it; it tells
the user what was blocked and carries on with the rest of its work.
This goes in the docs (slice 5) and in the guard's deny text (slice
3), whose "other commands, Bash included, still run" reads today as an
invitation to try another command for the same effect; it becomes
"this command is refused for this session: do not try to get past this
rule another way; follow the fix if it applies, otherwise tell the user
and carry on". The guard's own fixes are ways the rule allows (plain
commands, the `gh` command written out, a push without force), so the
line points to them rather than forbidding every other way.

### 3.5 As an agent meets it

The failures seen on 7 December (aries v0.10.0, a cloud container), as
an agent meets each and where `doctor` names it. Slice 5's table, and
its test in `scripts/`, start from this one.

| # | What the agent sees first | `doctor` step | Who | Then |
|---|---|---|---|---|
| 1 | no `mcp__aries__*` tools, and outside the checkout no `prime` | `mcp`, `hook` | person | restart |
| 2 | no `.aries.yaml`: the tool says `aries cannot connect`; `-C /nonexistent` says not found | `config` | agent (`-C`), person | retry, restart |
| 3 | `cannot reach HOST`; `HTTPS_PROXY` set but not used | `reach` | person | stop |
| 4 | `no SSH key available` over HTTPS, with four fixes, `aries login` among them | `credential` | person | stop |
| 5 | `cannot read key file PATH`, which a wrapper writes only on first run; reported as "no identity" | `credential` | person | stop |
| 6 | key refused, with a fix to unset `ARIES_KEY_FILE`, which on a laptop offers the person's own keys | `access` | person | stop |
| 7 | not a member of the project | `access` | admin | stop |
| 8 | the SessionStart hook prints nothing outside a checkout | `hook`; [§4](#4-prime-the-sessionstart-hook-and-the-fallback) | person | restart |
| 9 | the guard refuses `gh api` and suggests `gh pr checks`, which the session refuses; the classifier refuses with no fix | `guard`, `permissions` | person | stop for that need |
| 10 | git identity: nothing seen when the harness sets it; Unverified commits when the committer is overridden | `git` | person | restart |

### 3.6 As built

**As built (7 December 2026, ar-3nzpitph).** `aries doctor` is in
`internal/doctor`, wired in `internal/cli/doctor.go`, as §3 says, but
for these:

- `access` dials the server itself and asks `who` for the time over
  SSH, rather than through the connection every command opens, which
  first sends what waits in the outbox: `doctor` writes nothing.
- `guard` counts the `gh api repos/{owner}/{repo}/…` form, quoted or not, the guard
  lets past a `gh api` deny, which it checks as the `gh pr` or `gh run`
  command it stands for. So a policy that denies only `gh api`, as this
  repository's does, leaves each need an allowed way, even in a cloud
  session; the warning of §3.3 appears only when the policy also denies
  that form. The needs are checked with `example/example` as the
  repository, whatever `origin` names, so a permissions rule naming
  one repository is not matched.
- Fixes say "start sessions in DIR" where §3 names `setup --global
  --dir`, which slice 4 adds. Since slice 4 (ar-a5ytllsd), in Claude
  Code, `config`'s fix for a `.aries.yaml` one directory down, and
  `mcp`'s for an entry at user scope without `-C` outside a checkout,
  add a second person's fix, then restart: `aries setup claude-code
  --global --dir DIR --write` (with `CHECKOUT` for the checkout's path
  in `mcp`'s, which does not know it). Other harnesses get none, as
  `--dir` is Claude Code's alone.
- `credential`, finding nothing, names up to three private key files in
  `~/.ssh` that nothing names, by path alone (a key a wrapper names
  only once it runs), and offers `aries login` only where the server
  has a login provider.
- `gh`: in a Claude Code cloud session a failing `gh auth status` is a
  `note`, since the session reaches GitHub through its proxy without
  `gh`'s own sign-in.
- `--step` with an agent step runs that step alone, with `usable`
  false, and with a step `aries` needs before `clock` `usable` is false
  too; `--setup`'s result line says that `aries` reaches its server,
  and `usable` is false. Since slice 4 (ar-a5ytllsd), when a chain step
  before NAME fails, `--step` prints that step too, with its fixes,
  before NAME's `skip (needs STEP)`, and exits 1: printing the skip
  alone exited 0, and a recheck looked clean.
- `hook` reads the hooks `setup claude-code --global --dir DIR` writes
  (slice 4, ar-a5ytllsd): a SessionStart hook running `aries -C DIR
  prime --hook` is this checkout's when DIR, as written, is the
  session's directory or its checkout's top (`agentsetup.PrimeDirs`,
  `PrimesHere`'s rule). One naming another directory is a `warn` that
  names it, with a person's fix, then restart: `aries setup
  claude-code --global --dir "CHECKOUT" --write`.
- `guard` in a checkout with no `origin` remote says so, with a
  person's fix (add the remote, or clone from it), rather than offering
  `git fetch origin`; `gh`'s fixes offer connecting GitHub to the cloud
  environment only in a cloud session.
- Not yet read: Claude Desktop's entry and the other harnesses' hooks
  are checked without tests of their own, Codex's TOML entry for `-C`,
  and permissions' `allow` rules.

**As built (31 December 2026, ar-mwq2j4ym).** With no agent's harness
found, as from a terminal or a CI job, `mcp` failed for want of Claude
Code's files and `doctor` exited 1 though `aries` worked, so a person
without an agent, an evaluator above all, was told it failed. Now, with
no sign of an agent (no harness found, no variable of
`client.HarnessSignal`'s and no harness among the ancestors,
`client.HarnessAncestor`), the steps that read a harness's files
(`mcp`, `approval`, `hook`, `guard`, `permissions`) report a `note`
where they would fail or warn, beginning `no harness found, not
needed:` and with no fix, as no note has one; where `mcp` or `hook` was
one, the result line ends `; no agent harness found: to set one up, run
aries setup AGENT --write in the checkout, as aries setup claude-code
--write`. `--step` with one of the five is not demoted: it prints no
result line, and a recheck must fail where an agent's would. `git` and
`gh` check the machine and are unchanged, and any sign of an agent
changes nothing. The JSON's fields are unchanged, so its version stays
1; it carries the notes and no setup hint.

**As built (16 December 2026, ar-mtnb76ja, v0.12.0).** The maintainer
reversed "`aries` connects directly and does not use `HTTPS_PROXY`"
(§2.1's transport row, §3's `reach` row, row 3 of §3.5 and §4's hook
note) for plain `CONNECT` proxies: agent sandboxes, CI runners and
corporate networks often have no route out but one, and an adopter's
cloud environment reached its server through one with the certificate
intact. Over HTTPS, `aries` and `aries login` now reach the server
through the `http://` proxy `HTTPS_PROXY` (else `https_proxy`) names,
unless `NO_PROXY` (else `no_proxy`) or `ARIES_PROXY=off` exempts it,
by `CONNECT host:port`, with TLS end to end inside the tunnel
(`internal/httpproxy`; transport.md, As built for the proxy). SSH and
IAP are unchanged. So:

- `reach` names the route: `direct: TCP and TLS` (the address left to
  `transport`'s line, so that the report stays within its budget,
  `TestTextBudget`), or `through the
  proxy http://HOST:PORT: CONNECT to "SERVER:PORT"; TLS to …`. Behind a
  proxy it resolves the proxy's name, not the server's, connects to
  the proxy, sends the `CONNECT` with the proxy's credentials, and
  runs TLS through the tunnel against `server.ca`. Each failure says
  which: the proxy not resolved or not reached, its 407 or other
  refusal of `CONNECT` (its status line quoted), or a certificate that
  does not verify through it, which says the proxy appears to
  terminate TLS. Each fix names the bypass, `NO_PROXY` or
  `ARIES_PROXY=off` (person, stop). A value of `ARIES_PROXY` other
  than `off`, or a proxy of another scheme, is refused (person,
  retry). The proxy prints as `http://HOST:PORT` alone, never its
  credentials.
- The hook's note for a server not reached no longer adds that `aries`
  does not use `HTTPS_PROXY`: where `aries` went through a proxy, the
  dial's own message names it.
- `ARIES_PROXY` is the only new variable, and `.aries.yaml` names no
  proxy.

## 4. `prime`, the SessionStart hook and the fallback

The hook already never fails, prints one document in the harness's
format, and has 10 seconds in all. These change:

1. **A failed connection names the cause.** When `prime` cannot
   connect and has no cached copy to show, the hook's note is
   `doctor`'s step for that failure, made from the failed dial's own
   error and the local steps before it (`config`, `transport`,
   `credential`). It dials nothing a second time, so it fits in what
   is left of the 10 seconds. It is one line, of at most 80 tokens,
   with the same `who` and `then`:

   ```text
   aries: not connected: credential: ARIES_KEY_FILE names /home/alice/.ssh/agent_key, which does not exist yet. The user must: create it before aries runs. Do not call aries tools again this session; carry on without them.
   ```

   A local step's fix is `aries`'s and given plainly. Only a refusal at
   `access` quotes the server's message and fix as untrusted, as
   today.
2. **Silence only where `aries` is not wanted.** Outside an Aries
   repository the hook says nothing, unless there is evidence it was
   wanted: an `aries` MCP entry this harness reads, or a `.aries.yaml`
   one directory down. Then it says what `doctor`'s `config` step says.
3. **The fallback**, in `prime`'s `tools:` line and in the block
   `aries setup` writes into the agent's instructions, at most 40
   tokens: if the `aries` tools are not loaded, run `aries doctor`; if
   its last line says `aries` works from here, use the `aries` CLI with
   `--json` for the tools' commands (`aries help agent` lists them);
   if not, stop and give the user its fix.
4. **The fallback's commands.** A hidden `aries help agent` lists
   exactly the commands the MCP tools have
   (`mcpserver.ToolForCommand`'s set), so the list is not copied by
   hand. The fallback uses those alone: never `aries admin`, `gate`,
   `setup --write`, `login`, `outbox drop`, or `--force`.
5. **The `hint:` line** a command prints for an agent becomes "if the
   aries MCP tools are loaded, `X` does this with no permission
   prompt", so it no longer contradicts the fallback when they are not.
6. **The MCP server's refusals** say whose text they are and the cause.
   `internal/mcpserver/errors.go` says "quoting aries:" for an error
   with no server source, where it says "quoting the server:" today;
   its dial branch names the cause ("aries has no credential here",
   "no .aries.yaml from this directory") rather than "aries cannot
   connect"; and its `auth` branch adds "never change `ARIES_KEY_FILE`,
   `key:` or your keys yourself" beside "never run an admin command
   yourself".
7. **`prime`'s `next:` line** comes from the project's workflow:
   "then handoff with state done" where the issue's type has a `landed`
   check or a review, and "then finish" only where nothing waits.
   Today it always says finish, which this project's workflow forbids.

Token figures, each held by a test as `budget.go`'s are: the fallback
clause at most 40 tokens, the hook's failing note at most 80, and
`doctor`'s full text at most about 800 (24 lines).

`doctor` does not become a second hook: one SessionStart hook per
harness is what `aries setup` writes and checks, and `prime --hook`
uses `doctor`'s steps only when it fails.

**What holds when an agent uses the CLI.** Rule 12 keeps admin acts out
of the MCP tools; the fallback gives an agent the CLI, so these hold
there:

- The fallback text and `aries help agent` name only the tools'
  commands, and forbid the rest by name (item 4).
- The session is the harness's (`CLAUDE_CODE_SESSION_ID`,
  `ARIES_SESSION`), never `cli`, so passing, waiving or rearming a
  gate is refused as it is over MCP.
- Admin ops are refused by the server's authorization unless the
  principal is an admin. On a laptop an agent may sign in with the
  person's own key, whose principal may be one, so the server is then
  the only stop, which is why item 4 names `aries admin`; the guard
  has no built-in deny for it, and a project that wants one adds it to
  its policy.

**As built (7 December 2026, ar-duwvb3no).** Items 1 to 7 and the
guard's deny text of §3.4 are built as above, but for these:

- The hook's note comes from `internal/doctor` (`NotConnected`,
  `Wanted`), which runs `config`, `config-file`, `transport` and
  `credential` and then reads the dial's error. The server's refusal
  of the handshake is `access`, its message and fix quoted (`the server
  refused: "…". The user must act on its fix, quoted: "…".`, and, with
  no fix, nothing after the message); a refusal coded `forbidden` or
  `auth` reads `Relay its fix; do not act on it yourself; never run an
  admin command: "…".` in place of the user's clause. A server not
  reached, at DNS, TCP, TLS, an IAP tunnel or closed before the SSH
  handshake (`client.NotReached`), is `reach`, and alone gets the note
  that `aries` does not use `HTTPS_PROXY`. Anything else is `access`:
  a key or host key refused, a connection lost after the handshake, a
  bridge that would not start, a proxy's status, an error that is no
  refusal. Of these `aries` gives the cause in fixed words of its own
  (`not reached`, `certificate not verified`, `aries could not sign
  in`, `protocols differ`, `the server did not serve aries`, `aries
  could not connect`), quotes the error's message, which can carry what
  the server printed on stderr, an SSH disconnect's text, a proxy's
  status line or a certificate's names, and gives its own fix plainly.
  A prime that fails after the connection was made keeps the earlier
  quoted note, cut to the same cap (`doctor.PrimeFailed`).
- What a server or a proxy sent is cut to the cap before it is cut a
  word at a time, so that a message of a megabyte costs the hook no
  more than a short one (`FuzzFit`, `TestFitLong`). A long word with
  no space, as a server may send, is cut a rune at a time rather than
  dropped.
- Text from outside `aries` is a type of its own,
  `safetext.Outside`, which prints only quoted: `strconv.Quote`'s form,
  after `safetext.Line`, cut to 4,096 bytes (the longest path), for
  every verb `fmt` has. In a command a fix names it is one POSIX shell
  word, in single quotes with `'` written `'\''`, in which a shell
  expands nothing (`Outside.Shell`): a word for sh, bash and zsh. fish
  reads a backslash within single quotes as an escape, so there a value
  holding one may name something else; a backslash is not refused,
  since Windows paths hold them. A value that holds a character
  that does not print, or is longer than that, is never put in an
  agent's command, whose fix is then left out, and a person's command
  shows it quoted and says it does not run as printed
  (`Outside.Command`). So the fixes read `aries -C '…' doctor`,
  `chmod 600 '…'`, `chmod go-w '…'` and `ARIES_KEY_FILE='…'` (aries
  reads a leading `~/` in that variable itself); prose names a value in
  double quotes (`start sessions in "…"`). What is outside: every path
  and directory name (the session's, `-C`'s, the checkout's, the one
  down, the `aries` on `PATH` and this one, a harness's and a settings
  file's, key files, sign-in files), `.aries.yaml`'s values and unknown
  keys, `server.url`, an error's text (DNS, TCP, TLS, a key that does
  not parse, the file system's), a proxy's or a server's status line,
  the names the server gives (`/.well-known/aries`'s, the principal,
  the session, a sign-in's provider and id), a harness named by
  `ARIES_HARNESS` that `aries` does not know, `origin`'s default
  branch, and a guard policy's and a permissions rule's words, YAML's
  text on one among them (a verbatim tag's %-escapes decode to any
  text). The client's refusals (`internal/client`: key files, the config
  file, `server.ca`'s file and its PEM block types, a sign-in's files,
  `/.well-known/aries`, a workload platform's status line, the refusal a
  sign-in's address carries) are built the same way, so the hook's
  note, `doctor`'s text and JSON, the CLI's text and `--json` and the MCP
  server's errors carry them quoted. `server.url`'s host must be a host
  name or an address, as `server.host` must. A test plants three
  payloads, one that does not print, one that does and one with no
  quote in it (`internal/safetext/quotetest`), at each of these and
  holds every step, the notes, `prime --hook` and the MCP server's
  errors to naming them only within quotes, each quoted string that
  holds part of one holding the whole value planted, or its start cut
  and marked `…`, and every agent's fix to no shell metacharacter
  outside them. A message quoted whole, as the hook's note quotes a
  dial's, is cut only at its end, never losing an aside from within. A
  quoted string is
  never cut: a line too long drops it whole, or `doctor`'s cap of about
  200 bytes keeps a quoted path that leads whole, however long, so every
  quote a line opens it closes. Where the key phrase and a long path
  share a finding, the key phrase leads (`ARIES_KEY_FILE names a file
  that does not exist yet: "…"`, `.aries.yaml is writable by other users
  (mode 0664): "…"`).
- The `code: message` line of the CLI and of an MCP tool's error keeps
  the server's refusal of a request as the server's: escaped onto its
  line by `safetext.Line`, after the code that labels it, and not
  quoted. Every request the server refuses has such a line, most of
  them its ordinary answers (not found, a conflict), which quoting
  would make read as foreign text throughout; the line says what
  happened and carries no step to take, which is the `fix:` line's
  alone, where the server's fix is relayed quoted. The exemption is the
  server's own refusals' alone (`client.FromServer`): every message
  `aries` builds itself, a failure to connect's among them, quotes what
  it names from outside by construction, as above, and the hook's note
  quotes the server's refusal whole. `.aries.yaml`'s unknown keys are
  quoted in prime's notice, each cut to 24 bytes and as many named as
  fit, so that none poses as its fix.
- `config`'s note names directories from where the session began: the
  file one directory down as `"app/.aries.yaml" is one directory down`,
  with `-C 'app'` in the agent's fix, and a search that found none as
  `.aries.yaml not found here or above (the search stopped at …)`, so
  that no long path to the session's directory pushes the fix out of
  the cap. `doctor`'s own text names the absolute paths, quoted. A
  hook's session directory that no longer exists is `config`'s, named
  as the session's, with the person's fix to start the session in the
  checkout; only a directory `-C` named gets "pass -C".
- The guard's line on a policy it could not apply, which the hook adds
  in Claude Code, is not counted in the note's 80 tokens: it is a
  second line, of its own, printed only when the policy was not
  applied, which the session must hear of whether or not `aries`
  connected. What it quotes of the policy file, an `env` key and YAML's
  own text among them, is quoted and escaped onto that line, which is
  cut to 240 bytes after `aries guard:`, a quoted string the cut falls
  within dropped whole.
- The note carries the step's first fix alone: `The user must:` for a
  person's, `A project admin must:` for an admin's, `You may:` for the
  agent's, which ends `The aries tools will not work this session.`; a
  person's fix whose `then` is `retry` ends `Do not call aries tools
  again until the user has; carry on without them.` It is at most 239
  bytes, so that with the newline the hook ends it with it is 80
  tokens; what does not fit is cut, the longer of finding and fix
  first, by its last aside in parentheses and then a word at a time,
  marked `…`; a quoted string goes whole. The tests run under a
  temporary directory of 90 characters too, longer than macOS's.
- Item 2's evidence leaves out an entry at user scope without `-C`, as
  `--global` writes, and one whose `-C` names another directory: each
  serves every directory a session opens, and counting it would print
  the note in every directory that is not a checkout. An entry at user
  scope counts only when its `-C` names the session's directory, or a
  directory above it with no repository's top between them, the
  session's own included: a session in a repository nested in the
  checkout `-C` names, or in a checkout under a directory `-C` names, is
  not where that entry was meant. Any entry in a project's file or the
  local scope counts; a desktop app's never, since it runs no hook.
- The fallback reads "No aries tools? Run `aries doctor`; if aries
  works, use `aries --json` (`aries help agent`); else stop, relay its
  fix." (`agentsetup.Fallback`, 40 tokens). It ends the pointer's first
  sentence rather than adding a line, which keeps the block at three.
- `aries help agent` ends on three lines, to fit 80 columns: "Run no
  other aries command but doctor, whoami and version; never `aries
  admin`, `gate`, `setup --write`, `login`, `outbox drop`, or any
  command with `--force`.", so that its list reads as all there is.
  Its list is `mcpserver.ToolCommands`, and a test holds every MCP tool
  but `gate` to a command in it.
- The hint reads "if the aries MCP tools are loaded, the MCP tool `X`
  does this with no permission prompt and typed results", naming the
  tool as one, and drops "use it, not this command" with the rest of
  its old wording.
- `errors.go` tells whose words a fix is by three marks the client puts
  on `Dial`'s errors, with nothing on the wire changed: the server's
  refusal of the handshake says so (`client.FromServer`, a
  `FromServer` method on the error), over SSH and over HTTPS, in a
  welcome or in the JSON body of the upgrade's answer (a refused
  sign-in's 401 or 503, the 429 of too many refused sign-ins, the
  refusal of an `Origin`, the 404 of another path), and the refusal of
  a client whose protocol is outside the server's range, which the
  client words from the welcome's range and version (`CheckProto`);
  a failure to find a key, a key file or a usable sign-in is
  `client.NoCredential`; and a server not reached is
  `client.NotReached`, which reads "aries cannot reach the server" even
  for a certificate that does not verify. Every other failure to
  connect is `aries`'s, a proxy's status among them; answers to
  requests on a connection are the server's, as before. A key or host
  key refused in the handshake reads "aries could not sign in to the
  server"; the version and busy refusals keep "aries cannot connect".
- The `next:` line counts a type's checks and its review; an approval
  holds an issue's start, not its close, and is not counted. Where only
  some types wait, it names them: "then handoff with state done for
  bug, feature (a check or review closes them), finish for the rest".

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
  variables set is refused, naming both, with the fix that the person
  unsets one; it wins over `key:`. A value that is empty or only
  whitespace is not a key: it is refused when a harness is running or
  in a cloud session, and otherwise ignored, as if unset (decision 104,
  As built, a blank `ARIES_PRIVATE_KEY`). Every refusal here is the
  person's to fix: an agent never sets, unsets or edits a key variable,
  a key file or `key:`.
- **Never seen again.** Never printed, never in argv, never in a log or
  span; `doctor` and `whoami` print `from ARIES_PRIVATE_KEY
  (SHA256:…)`, and nothing of the key beyond its fingerprint, not its
  length or type.
- **Passed on.** The variable reaches every process `aries` starts, as
  any other variable does: a dispatched run and `lock run`'s command
  need the identity for the `aries` they run, and the environment has
  already given it to every process in the container, so removing it
  from `aries`'s own children would hide nothing. So every command
  `lock run` starts, an agent's shell included, holds the key
  (maintainer, 7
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

### 6.2 As built

**As built (7 December 2026, ar-a5ytllsd).** §5 and §6 are built as
above (decision 104), but for these:

- `ARIES_PRIVATE_KEY` is read in `client.loadIdentity`, before
  `ARIES_KEY_FILE` and `key:`, which it does not check: a `key:` that
  names a path outside the repository is not refused while the
  variable is set, as with `ARIES_KEY_FILE`. Its refusals of form
  (neither form, a PEM block that is no key, a passphrase-protected key,
  both variables set) are `invalid`, with a fix that begins "the person";
  the server's refusal of its key is `auth`, naming "the one key
  ARIES_PRIVATE_KEY holds". The base64 form is read with whitespace
  dropped, padded or not, so a value wrapped at 76 columns, as `base64`
  prints it by default, is read too; a PEM with CRLF line ends is read,
  and so is one whose line ends arrived as the two characters `\n` (or
  `\r\n`), as a settings page or a JSON value may leave them.
  Any key `ssh.ParsePrivateKey` reads is taken, RSA, ECDSA and PKCS#8
  among them, not only OpenSSH's format. A value that is empty or only
  whitespace is refused with `invalid` when a harness is running
  (`ARIES_HARNESS`, or one `HarnessFromEnv` detects) or in a cloud
  session (`CLAUDE_CODE_REMOTE=true`; a Cursor or Grok cloud session is
  a detected harness), naming the variable and the person's fix and
  never the value, and is otherwise ignored, as if unset. Unset is not
  refused: a harness that did not set the variable still uses its key
  file or ssh-agent. The blank value is decided before both variables
  set are refused.
- `KeyInfo` gives such a key `source` `env` and `chosen_by`
  `ARIES_PRIVATE_KEY`, with no path; `whoami` prints `key  from
  ARIES_PRIVATE_KEY (SHA256:…)`, `doctor`'s `credential` the same
  without `key`, and `prime` `signed in with key SHA256:… from
  ARIES_PRIVATE_KEY`. A refusal by `ARIES_KEY`'s note now names both
  variables, and the MCP server's `auth` and no-credential lines say
  "never change ARIES_KEY_FILE, ARIES_PRIVATE_KEY, key: or your keys
  yourself". `clienttest.Isolate` clears the variable too.
- The outbox's rule from a key to a principal (`offline.Client.Whose`)
  took a key as configured only when `ARIES_KEY_FILE` or `key:` named a
  path; it now asks the offered key (`KeyInfo.Configured`), so a key
  from the variable, by its fingerprint, queues to the principal the
  server last took it for, with or without `key:` in the file.
- `--global --dir` is built as §6 says, with `agentsetup.Entry.Dir`:
  the MCP entry's arguments and each hook's command gain `-C DIR`, and
  a hook of Aries's is recognized with or without it, so `--dir` and
  plain `--global` replace each other's hooks rather than add a second.
  `--dir` must name the checkout's top (`Config.Checkout`): a
  subdirectory is refused, naming the top. The note after `--write`
  says the entries run in every session, for DIR.
- `prime --hook` with `-C` prints nothing only when the session's
  project directory is `-C`'s, both with their links resolved, and that
  directory's `.claude/settings.json` holds a `prime` hook of Aries's
  with no `-C` or with `-C` naming it (`Agent.PrimesHere`). The project
  directory is `CLAUDE_PROJECT_DIR` from the hook's environment, else
  the hook input's `cwd`: Claude Code reads a project's settings from
  the directory the session started in, not from the repository's top,
  so a session started in DIR/sub runs DIR/sub's settings, not DIR's,
  and the user-scope hook primes it. Being inside DIR is not enough.
- The guard's snapshot is taken from the repository of the hook input's
  `cwd`, and from `-C`'s only when that `cwd` is in no repository or
  absent. The snapshot is the session's alone, and a session started in
  another guarded repository X runs X's own prime hook beside the
  user-scope one, in parallel: both take X's policy, so whichever writes
  it, X's calls are decided by X's policy, never DIR's. A snapshot
  already there is left as it is (guard.md, As built: one snapshot a
  session).
- `aries -C DIR guard --hook` takes DIR for the session's project
  (`guard.Hook.ProjectDir`) in place of `CLAUDE_PROJECT_DIR` only where
  the call is in no repository: a call outside any is decided by the
  session's snapshot as one in DIR, and input it cannot read fails
  closed where DIR uses the guard. A call in a repository is that
  repository's: with no snapshot, a shell call fails closed only where
  that repository uses the guard. The guard's fallback, when `aries`
  cannot run, still looks only at Claude Code's project directory and
  the call's repository.
- At user scope, setup never takes a rule out of `permissions.deny`:
  `--write` adds the coarse copy but does not take out the rules
  `retiredDeny` lists, which in a person's own settings may be theirs,
  and `--remove` takes out the guard's hook alone, leaving the deny
  rules and naming them on stderr, since it cannot tell the ones it
  added from the person's that read the same. That was chosen over
  recording what setup added, which a person's later edit could make
  wrong. `--remove` with `--dir` checks nothing of DIR, so it works
  when the checkout is gone, and reads no policy; plain `--global
  --remove` takes out the `-C` guard hook too.
- §6.1's warning is not built. No harness says that an environment is
  shared with an organization: Claude Code's cloud sessions set
  `CLAUDE_CODE_REMOTE_ENVIRONMENT_TYPE`, whose values are not documented
  (a personal environment reads `cloud_default`), so nothing tells a
  shared one apart, and `doctor` does not guess. The warning waits for
  a documented signal; until then the docs (slice 5) say to use a
  personal environment for the key variable.

## 7. Toward sign-in

The project's direction is to sign people and workloads in through
their identity provider (`aries login`, workload sign-in) and to move
away from SSH keys over time. This design is built so that move
changes the credential and nothing else:

- `doctor`'s `credential` and `sign-in-methods` steps cover sign-ins from the
  start: a kept sign-in, its provider and its end, and the providers
  the server offers.
- The key variable is a bridge for environments with no workload token
  to exchange. Where a platform issues one (GitHub Actions, Google
  Cloud, Azure, GitLab CI and any CI with OIDC ID tokens today), the recipe is `aries login --workload KIND` and
  no key. When a cloud agent environment issues one, its recipe
  becomes the same, and the key variable stays only for servers that
  still take keys. A server setting that turns key sign-in off is not
  built; `doctor`'s `sign-in-methods` step reads `auth` so that it needs no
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
| 2 | ar-3nzpitph | `aries doctor`: §3, with `who` and `then`, the result line and `usable`, the versioned JSON and its step names held, `--step` and `--setup`, the missing key file, the guard's needs with no allowed way | each step's cases; the connect steps end to end; every failing step has a fix, a `who` and a `then`; with a harness, no person's or admin's fix printed without "stop and tell the user"; no output carries a key, a token or a variable's value; the full text within its token figure; `testdata/names.golden` |
| 3 | ar-duwvb3no | §4: the hook's failing note, silence only where aries is not wanted, the fallback in `prime` and the instruction block, `aries help agent`, the reworded `hint:`, `errors.go`'s source, cause and `auth` line, `prime`'s `next:` from the workflow, and the guard's deny text (§3.4) no longer inviting another command for the same effect | the hook's output per case; the token figures (40, 80); `help agent` equal to the tools' set; `next:` per workflow; the guard's deny text |
| 4 | ar-a5ytllsd | `ARIES_PRIVATE_KEY` (§5), its refusals all the person's; `setup --global --dir` with the guard (§6); the shared-environment warning (§6.1) | key forms and refusals; the variable never printed, logged or in argv; setup's files under a temporary home, with `--check` and `--remove`; `prime` once in the checkout |
| 5 | ar-33zmcm2n | `docs/setup.md`, by environment, from §3.5's table, with every `doctor` failure, its fix, who and then; personal and shared cloud environments (§6.1); why `aries` does not use the session's proxy and what to set up instead; what an agent does with a refusal (§3.4); the no-tools fallback and its commands in `AGENTS.md` and `docs/agents.md` | a test in `scripts/` holds the page's table to `doctor`'s steps |

Slices 3 and 4 need 2; slice 5 needs 3 and 4. ar-nj7chefw, the
short-lived sign-in for children (§8, question 2), comes after them
and needs the server's sign-in.

Slice 5 divides the guides this way: `docs/agents.md` keeps "Set up an
agent" (what `aries setup` writes for each harness) and the reference
sections; `docs/setup.md` takes the recipe for each environment, the
cloud one included, and the failure table, and `agents.md`'s "Agents
in Claude Code cloud sessions" keeps its notes on briefs, Postgres and
pull requests and points to `setup.md` for the environment itself.
