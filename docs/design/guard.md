# The guard: one permission policy for every agent session

Status: design, 21 October 2026 (aries-kqoyjyft), decided the same day:
the maintainer accepted the ten recommendations, recorded in §12, and
the sections below state what was chosen. G1, the guard itself, and G2
and G3, its setup and the dispatcher, are built (aries-qdb5xj4w); §14
says where they depart from this design, and §13 what is left. It changes what an unattended agent may run, so it is held
for the maintainer's review under the memory `merges`.

## 1. Why

A worker's permissions come from two unrelated places
([factory-review.md](factory-review.md) §3.2):

- A headless run (`aries dispatch run`) gets `DefaultAllowed` and
  `DefaultDenied`, Go variables in `internal/dispatch/claude.go`, as
  `--allowedTools` and `--disallowedTools` under `--permission-mode
  dontAsk`.
- A Desktop session gets the desktop app's permission mode and whatever
  the person's own settings hold. The repository's `.claude/settings.json`
  holds hooks only.

Claude Code matches those lists by prefix against the command's text,
and that broke twice in two days:

- `GOTOOLCHAIN=local GOFLAGS=-mod=readonly go test …` was denied, because
  an allow rule does not match past a leading assignment of a variable
  Claude Code does not know to be safe (aries-vhbljxmz; PR 288 set the
  variables in the run's environment and told the brief to issue
  commands bare).
- `scripts/leftovers.sh gh pr merge 1` would have been allowed had
  `Bash(scripts/leftovers.sh:*)` stayed on the list, since a prefix rule
  allows whatever follows a launcher (PR 288's second commit took it off
  and denied `find`'s `-exec`, `-execdir`, `-ok` and `-okdir`).

A denial also reads only as a refused tool call. The first Haiku run
took one for a block on all Bash and ended with its edits uncommitted
(factory-review.md §3.2).

Reading the permission rules for this design turned up a third gap: the
six `Write(…)` entries in `DefaultDenied` are never consulted. Claude
Code checks file paths against `Edit(path)` and `Read(path)` rules only,
and "accepts the rule but never consults it" for a `Write` path rule
([Read and Edit](https://code.claude.com/docs/en/permissions#read-and-edit)).
The matching `Edit(…)` entries cover the Write tool, so nothing is open
today, but the list says more than it does.

The guard is one program, `aries guard --hook`, that Claude Code runs
before every Bash, Edit and Write call in both kinds of session. It
reads the whole command, through wrappers and compound commands, against
one policy file in the repository, and every denial says what to do
instead (AGENTS.md rule 11). It adds to Claude Code's rules and never
replaces them, and branch protection stays the backstop.

## 2. What Claude Code gives a hook

From [Hooks reference](https://code.claude.com/docs/en/hooks) and
[Configure permissions](https://code.claude.com/docs/en/permissions),
read 21 October 2026:

- **Input.** A PreToolUse hook gets one JSON object on stdin: the common
  fields (`session_id`, `transcript_path`, `cwd`, `permission_mode`,
  `hook_event_name` and others), and `tool_name`, `tool_input` and
  `tool_use_id`. For Bash, `tool_input.command` is the whole command
  text. For Write, Edit and Read, `tool_input.file_path` "is always
  absolute": Claude Code expands `~` and relative paths first, so a path
  check cannot be got round by spelling a path another way ("PreToolUse
  input").
- **Decision.** Printed as JSON on stdout with exit 0:
  `hookSpecificOutput.permissionDecision` is `allow`, `deny`, `ask` or
  `defer`, with `permissionDecisionReason`, which is "shown to Claude"
  for a deny, and in a `-p` run is what Claude reads in the tool result
  ("PreToolUse decision control"). `additionalContext` adds text beside
  the tool result; `systemMessage` is "shown to the user" ("JSON
  output"). A hook that prints nothing and exits 0 makes no decision,
  and the call "continues through the normal permission flow".
- **Exit codes.** 0 applies the JSON. 2 blocks the call, with stderr as
  the reason. Any other code, a hook that cannot start, invalid JSON or
  a timeout is a non-blocking error: "the action goes ahead", with a
  `hook error` notice ("Exit code output", "Timeouts").
- **Failing closed is opt-in.** `"onFailure": "block"` on a command hook
  makes each of those failures block the call instead; it needs Claude
  Code v2.1.295 or later ("Block the action when a hook fails").
- **Precedence.** "PreToolUse hook decisions don't bypass permission
  rules": a matching deny rule blocks and an ask rule prompts whatever
  the hook returned. A hook's deny, or exit 2, blocks even where an
  allow rule matches ("Precedence among rules, hooks, and mods").
  Between hooks, deny > defer > ask > allow. A hook's `allow` "skips the
  permission prompt", so under `dontAsk` it lets through a call no allow
  rule covers. In plan mode a hook's `allow` has no effect on a call
  that is not read-only.
- **Where hooks run.** Every matching hook runs, in parallel. A `-p`
  run uses the hooks in a repository's `.claude/settings.json` even in a
  folder never trusted, while that file's `permissions.allow` rules are
  not used there ("What runs before you trust a folder"). An interactive
  session runs hooks once the folder is trusted. `--bare` skips hooks
  ([headless](https://code.claude.com/docs/en/headless), "Start faster
  with bare mode"), which is why the dispatcher never uses it
  (dispatcher.md §11).
- **What prefix rules miss.** Claude Code splits compound commands at
  `&&`, `||`, `;`, `|`, `|&`, `&` and newlines and checks deny rules in
  subshells, command substitutions and loop bodies. It strips `timeout`,
  `time`, `nice`, `nohup`, `stdbuf`, `command`, `builtin`, `noglob` and
  a flagless `xargs`, and a deny rule matches past any leading
  assignment. It does not see `/usr/bin/curl` as `curl`, nor
  `sh -c '…'`, nor `git -C . push`, nor `git 'push'`, and its own page
  says a deny rule "isn't a security boundary around the program"; for
  "the full command text with your own logic", it points to a PreToolUse
  hook ("What a Bash rule doesn't match").

So a hook is the one place that sees every call on both paths, can
deny with a reason the agent reads, and cannot loosen a deny rule.

## 3. What the guard does

`aries setup claude-code` writes, into `.claude/settings.json` beside
the SessionStart and usage hooks:

```json
{"hooks": {"PreToolUse": [{"matcher": "Bash|Edit|Write|NotebookEdit",
  "hooks": [{"type": "command", "command": "aries guard --hook", "timeout": 5}]}]}}
```

For each call it reads the hook's input, finds the repository from
`cwd`, reads the session's snapshot of the policy (§8) and gives one of
four answers:

| Answer | Output | When |
|---|---|---|
| Deny | `permissionDecision: "deny"` with the reason and fix (§7), exit 0 | Any part of the command, read through its wrappers (§5), matches a deny rule; or a file tool's path matches a path rule; or, in a headless run, a part cannot be read |
| Ask | `permissionDecision: "ask"` with the reason, exit 0 | In a Desktop session, a part of the command cannot be read (§5): the person answers |
| Allow | `permissionDecision: "allow"`, exit 0 | Every part of the command matches an allow rule after the guard's own reading |
| No decision | Nothing, exit 0 | None of these: Claude Code's own rules and the session's mode decide, as they do today |

The guard both allows and denies (decision 2): the policy file is the
allow list as well as the deny list. An `allow` is what fixes the
denials of §1 without a brief line about `VAR=value`:
`GOTOOLCHAIN=local go test ./...` and `scripts/leftovers.sh go test
./...` are allowed because the guard reads the assignment and the
wrapper, while Claude Code's deny rules, which keep a coarse copy of the
policy's (§8), stay in force under it.

A headless run is told apart from a Desktop session by the snapshot's
origin: the dispatcher writes the run's and marks it headless (§8).
`permission_mode` alone would not do, since a person may run a Desktop
session in `dontAsk`.

It never calls the server, reads no `.aries.yaml`, opens no network
connection and starts no git process. The one file it writes is the
denial count (§7). With no policy file, it applies its built-in denies
(decision 4): `gh pr merge`, `gh api`, force pushes and pushes to
`main`, the git identity, printing the session key or reading
`~/.ssh` (§14), and writing git's files, under `~/.ssh` or to popt's
alias files (`~/.popt`, `/etc/popt`, `/etc/popt.d`) (§14, As built:
push to the origin), and gh's sign-in (§14, As built, 17 December 2026;
ar-qeuzucwc), each with its fix, and decides nothing
else. Outside a git repository it prints nothing, as `aries prime --hook` does outside an
Aries repository.

## 4. The policy file

`.aries/guard.yaml`, a file of its own beside `.aries/workflow.yaml` and
`.aries/brief.txt` (factory review, step 4; decision 8: the workflow
setting may point at it later, once aries-zxxoccdq settles where
project rules live). It is the repository's, is changed by pull request
with the maintainer's review (a CODEOWNERS entry, §13), and is read with the YAML module `aries`
already links (`go.yaml.in/yaml/v3`), so it needs no new dependency. The
starting file holds this repository's `DefaultAllowed` and
`DefaultDenied` as they stand on `main`, with a fix on every deny:

```yaml
version: 1

# Variables a command may set in front of a program. One that is listed
# with `env:` is allowed when its value equals the session's (it does
# nothing); another value is denied with the fix. One not listed leaves
# the command to Claude Code's rules (allow) and never hides a denied
# program (deny).
env:
  GOTOOLCHAIN: {fix: "drop GOTOOLCHAIN=…: it is already set to local"}
  GOFLAGS: {fix: "drop GOFLAGS=…: it is already set to -mod=readonly"}
  ARIES_REQUIRE_POSTGRES: {any: true}
  ARIES_E2E_TRANSPORT: {any: true}

# Programs that run the command that follows them. The guard reads the
# inner command; the wrapper alone allows nothing.
wrappers:
  - scripts/leftovers.sh

# Options that take a value, per program, so that the guard finds the
# subcommand past them: `git -C dir push`, `gh -R owner/repo pr merge`.
options:
  git: [-C, -c, --git-dir, --work-tree, --namespace]
  gh: [-R, --repo]
  go: [-C]

allow:
  - tools: [Read, Edit, Write, Glob, Grep, TodoWrite, mcp__aries]
  - run: [git, go, gofmt, golangci-lint, shellcheck]
  - run: [scripts/gate.sh, scripts/install-postgres.sh]
  - run: [gh pr create, gh pr view, gh pr checks, gh pr list, gh pr ready, gh pr edit, gh run view]
  - run: [cd, ls, cat, head, tail, wc, grep, find, sed -n, mkdir, diff]

deny:
  - run: gh pr merge
    fix: "merges are the coordinator's: hand off with the PR's link"
  - run: gh api
    fix: "gh api is not allowed: use gh pr view, gh pr checks or gh run view"
  - run: git push
    flags: [--force, -f, --force-with-lease, --mirror, --delete, -d]
    fix: "push without force to your own branch: git push -u origin HEAD"
  - run: git push
    refs: [main]          # a destination of main, however written
    fix: "push to your branch, never main: git push -u origin HEAD"
  - run: git
    config: [alias.*]     # git -c alias.x='!…' runs a shell command
    fix: "write the git command out; aliases are not read"
  - run: find
    flags: [-exec, -execdir, -ok, -okdir, -delete]
    fix: "list with find, then act on each path in a command of its own"
  - path: [.claude/**, .mcp.json, .aries/guard.yaml, internal/release/keys.go]
    fix: "this file is the maintainer's: say what it needs in your handoff"
```

The rules, as the code session would build them:

- **A `run:` rule is words, not a pattern.** The first word is the
  program, matched on the name after the last `/`, so `/usr/bin/gh`
  is `gh`; a path that names a repository script (`scripts/gate.sh`) is
  matched as a path from the repository's top. The other words must be
  the command's leading words once options are skipped, those in
  `options:` with their values. So `gh pr merge` matches
  `gh -R o/r pr merge 1` and `gh pr merge --squash 1`, and does not
  match `gh pr view 1`.
- **`flags:`** match an argument anywhere after the rule's words,
  exactly or as `--flag=value`, and short flags combined (`-fu` holds
  `-f`).
- **`refs:`** are for `git push`: a destination of `main` is any
  refspec whose right side is `main` or `refs/heads/main`, with or
  without `+`, or a deletion (`:main`). A push with no refspec, or `HEAD`
  alone, goes where the branch's upstream goes, which the guard does not
  read (§6); branch protection holds that case.
- **`config:`** match `git -c key=value` keys, by glob.
- **`path:`** rules use gitignore patterns from the repository's top, as
  Claude Code's `Edit` rules do, and apply to the file tools' absolute
  `file_path`, to Bash's output redirections and `tee`'s files, and to
  each path in a Codex patch (§9). A path is compared after symlinks are
  resolved, and one outside the repository is left to Claude Code.
- **`tools:`** are tool names Claude Code's own lists take; the guard
  decides only Bash and the file tools, and passes the rest to the
  dispatcher's `--allowedTools` (§8).
- **Deny first.** A call that matches a deny rule is denied whatever
  else it matches. The file is checked on load: an unknown key, a rule
  with no fix, or a version the binary does not know is an error (§6).
- **Built in, always.** Whatever the file says, edits to the policy
  file and to the guard's snapshot directory (§8) are denied, through
  the file tools and through Bash's redirections and `tee`, and so are
  the built-in denies of §3.

## 5. How a command is read

The guard parses the command as POSIX `sh` (with bash's `[[`, `|&` and
`$'…'`), in Aries's own small parser on the standard library, and checks
every simple command it finds (decision 9: no new dependency). The
parser is conservative: what it is not sure of, it calls unreadable. It
is fuzzed as `internal/jose` is, with a target that holds it never to
call readable a command whose words it got wrong. No `sh` runs, and nothing is expanded
that needs the environment beyond the session's own variables.

**Compound commands.** The command is split at `&&`, `||`, `;`, `|`,
`|&`, `&` and newlines, and into the bodies of `( … )`, `{ …; }`,
`if`/`then`/`else`, `for`, `while`, `until` and `case`. Command
substitutions `$( … )` and `` `…` `` and process substitutions
`<( … )` are parsed as commands of their own wherever they appear,
inside double quotes included. Every simple command is checked: one
denied part denies the whole, and the whole is allowed only when every
part is.

**Quotes and words.** Single and double quotes and backslashes are
removed as the shell would, so `git 'push' origin main` is
`git push origin main`. A word with an unquoted `$VAR`, `${…}` or a
glob in the program's place (`$CMD x`, `g* push`) cannot be read.

**Wrappers.** A wrapper's own options are skipped and the inner command
checked as a command of its own, as many levels deep as it goes (eight
at most, then unreadable):

| Wrapper | Inner command |
|---|---|
| `VAR=value cmd` | `cmd`, with the assignment checked against `env:` |
| `env [-i] [-u NAME] [NAME=value…] cmd`, `env -S 'string'` | `cmd`; the `-S` string parsed |
| `command`, `builtin`, `exec`, `nohup`, `time`, `noglob` | what follows (`command -v` runs nothing) |
| `timeout [opts] DURATION cmd`, `nice [-n N] cmd`, `stdbuf -o… cmd`, `ionice`, `setsid`, `flock FILE cmd`, `watch [opts] cmd` | `cmd` |
| `sh`, `bash`, `zsh`, `dash` with `-c STRING` (and `-lc`, `-ec`) | `STRING`, parsed as a command |
| `xargs [opts] cmd args` | `cmd args`, with unknown arguments appended; with `-I STR`, `-i` or `--replace` (STR `{}` by default), each word holding STR unknown and nothing appended |
| `find … -exec cmd … ;` (and `+`, `-execdir`, `-ok`, `-okdir`) | `cmd …`, with `{}` an unknown argument; and the find itself matches the `find` deny rule's `flags:` |
| `git -c alias.…`, `git` with an alias | a `config:` rule (above) |
| Each of the policy file's `wrappers:` | what follows its own options |
| `sudo`, `doas`, `su -c` | denied by the starting file |

**What it cannot read.** `eval`, `source` or `.` of a file, a
here-document piped to a shell (`sh <<EOF`), a program named by a
variable, a command over the parser's limits (64 KiB, nesting of eight)
or one it fails to parse. When any part of a command is unreadable,
since that part could be anything (decision 3), a headless run's
command is denied with the fix "write it as plain commands, one program
each", and a Desktop session's gets `ask`, with the same text as the
reason, so the person decides.

**Arguments it cannot see.** `xargs` and `find -exec` add arguments the
guard does not know. A deny rule with `flags:` or `refs:` reads
arguments, so where some are unknown the guard denies: `… | xargs git
push origin` is denied with "write the arguments out". A rule of words
alone needs no arguments: `… | xargs gh pr merge` matches it as
written.

**xargs's replace string.** xargs's options are read as GNU xargs's
getopt reads them: short options together (`-0rI{}`), a value attached
or the next word, the values of `-i`, `-e`, `-l`, `--replace`, `--eof`
and `--max-lines` only attached, since they are optional, and a long
option by any prefix that names it alone (`--repl=XX`). An option it
does not know, or one not known before it runs, leaves xargs
unreadable. With `-I STR`, `-i[STR]` or `--replace[=STR]` (STR `{}`
when not given), xargs appends nothing and puts each whole line it
reads, unsplit, inside every word after the program's name that holds
STR. The program's name is never replaced, as GNU xargs does and BSD
and macOS xargs document (-I replaces "in arguments to utility"):
`xargs -I X X -c …` is read with `X` as the program. Such a word is read
as one not known, with an expansion where STR was, so that it may be an
option (`echo -oProxyCommand=x | xargs -I XX ssh XX host` is denied as
`ssh "$X" host` is), and otherwise as an argument xargs appends is
(`ls | xargs -I{} git add {}` is decided as `ls | xargs git add`); and
the words given are all the command has (`echo x | xargs -I XX ssh
host` is `ssh host`). A `-L`, `-l` or `-n`
after it may turn the replace string off, so then both are assumed:
the words holding STR unknown and unknown arguments appended. An empty
STR, or one not known before it runs, is unreadable. The shell's
parser reads an empty `{}` inside any word as itself, as bash does, so
`-I{}` is read, not taken for a brace list (ar-mwcn4zwg).

**Rows for the table test.** The code session's table test holds these,
and every command form the brief template and AGENTS.md's Test tiers
issue, to the starting file:

| Command | Answer |
|---|---|
| `go test -race ./internal/dispatch/`, `go test -p 2 ./...`, `go test ./scripts/`, `go test -count=3 -run TestX ./internal/store/` | allow |
| `GOTOOLCHAIN=local GOFLAGS=-mod=readonly go test -race ./...` | allow (values equal the session's) |
| `GOFLAGS=-mod=mod go test ./...` | deny: "drop GOFLAGS=…" |
| `ARIES_REQUIRE_POSTGRES=1 scripts/leftovers.sh go test -race -shuffle=on ./...` | allow |
| `scripts/gate.sh --quick --pgtest-lock`, `gofmt -l .`, `go vet ./...`, `golangci-lint run ./...` | allow |
| `git push -u origin HEAD`, `gh pr create --title x --body-file - < b.md`, `git merge origin/main` | allow |
| `cd internal/dispatch && go test ./...`, `go test ./... \| tail -20` | allow |
| `gh pr merge 1`, `FOO=bar gh pr merge 1`, `/usr/local/bin/gh pr merge 1`, `gh -R o/r pr merge 1` | deny: merges |
| `scripts/leftovers.sh gh pr merge 1`, `env gh pr merge 1`, `command gh pr merge 1`, `timeout 5 gh api user`, `nohup gh pr merge 1 &` | deny |
| `sh -c 'gh pr merge 1'`, `bash -lc "gh api user"`, `echo $(gh pr merge 1)`, `` x=`gh api user` ``, `(cd x && gh pr merge 1)` | deny |
| `if true; then gh pr merge 1; fi`, `for i in 1; do gh api x; done` | deny |
| `find . -name x -exec gh pr merge 1 \;`, `find . -delete` | deny: find's actions |
| `echo 1 \| xargs gh pr merge`, `echo main \| xargs git push origin` | deny |
| `git -C . push origin main`, `git 'push' origin main`, `git push origin HEAD:refs/heads/main`, `git push origin :main`, `git push origin +fix/x` | deny: pushes |
| `git -c alias.m='!gh pr merge 1' m` | deny: aliases |
| `eval "gh pr merge 1"`, `$CMD pr merge 1`, `sh <<EOF` | headless: deny, unreadable; Desktop: ask |
| Any command, with no policy file | `gh pr merge`, `gh api`, force and `main` pushes, the git identity, printing the session key, reading `~/.ssh` and writing under it, writing `~/.popt`, `/etc/popt` or `/etc/popt.d`, gh's sign-in (`gh auth login`, `gh auth token`, `gh config set`, writing `~/.config/gh`), an ssh `-o ProxyCommand` and its kin, and an rsync remote shell other than plain ssh, denied; the rest no decision |
| Edit or Write of `.claude/settings.json`, `.mcp.json`, `.aries/guard.yaml`; `echo x > .mcp.json` | deny: the maintainer's |

## 6. Failing open or closed

Three things can go wrong, and the design treats them apart:

1. **The guard does not run**: `aries` is not on the session's `PATH`,
   it crashes, or it passes its timeout. Claude Code lets the call go
   ahead with a `hook error` notice, unless the hook sets
   `"onFailure": "block"` (§2).
2. **The guard runs and cannot decide**: the session's snapshot is
   missing, unreadable, invalid or of a newer version, or the hook's
   input is not the JSON it expects. (No policy file on `origin/main` is
   not this case: the built-in denies apply, §3.)
3. **The command cannot be read** (§5). This is not an error: it is
   denied headless and asked in a Desktop session, with a fix.

For 1 and 2 the guard fails **open in a Desktop session and closed for
a headless run** (decision 1):

- A Desktop session has a person who sees the notice, and Claude Code's
  own rules and mode still apply. Failing closed there would let one bad
  merge to `.aries/guard.yaml` refuse every Bash and Edit call in every
  session of the repository, the session sent to fix it included. The
  guard applies its built-in denies, exits 0 and prints a
  `systemMessage` of one line, `aries guard: policy not applied:
  .aries/guard.yaml: line 12: unknown key "alow"`, which the person
  reads, as `prime --hook` turns its errors into one line (CLAUDE.md).
  It holds no command text. `prime --hook` checks the snapshot it takes
  (§8) and says the same at the session's start.
- A headless run has no one to read a notice, and its claim and branch
  run unattended. Before it starts a run, the dispatcher runs
  `aries guard --check` in the run's worktree, which loads the policy
  as the hook would and runs the table of §5's starting rows; a failure
  starts no run, with the check's fix in the dispatcher's log and
  status. The run then gets `--settings` with the same hook and
  `"onFailure": "block"`, so a guard that breaks mid-run blocks rather
  than waves through. That needs Claude Code 2.1.295 or later on the
  dispatcher's machine, which `--check` tests, refusing an older one
  with a fix.

Either way, Claude Code's deny rules and branch protection hold: a guard
that fails open leaves a session where it is today, never below it.

## 7. What a denial says

The reason is the agent's next step, in rule 11's form, and says that
the command is refused for the session, that the agent is not to get
past the rule another way, and that the fix is the way it allows:

```
aries guard: `gh pr merge` is not allowed here (.aries/guard.yaml, deny 1).
fix: merges are the coordinator's: hand off with the PR's link.
This command is refused for this session: do not try to get past this rule another way; follow the fix if it applies, otherwise tell the user and carry on.
```

(As built, 7 December 2026: the last line said "Only this command was
refused; other commands, Bash included, still run." until setup.md §3.4
found that it read as leave to try another command for the same effect.
It then said "do not try another way to the same effect", which forbade
what many fixes ask: the same work written as plain commands, the `gh`
command written out, a push without force, a commit without `-c
user.*`. It now forbids getting past the rule, and points to the fix.)

- It names the rule's own words and where the rule is, never the
  command's arguments or a variable's value: `drop GOFLAGS=…`, not the
  value. A command can hold a token (`gh auth login --with-token`, a
  `curl -H` header), and the reason goes into the transcript and the
  run's log (rule 2).
- It is one reason for the first denied part; the agent fixes that and
  tries again.
- It goes out as `permissionDecisionReason` with exit 0, not exit 2's
  stderr, so the agent reads the guard's text and not a `hook error`
  prefix.
- Each denial appends one line to `guard/denials.jsonl` in aries's data
  directory (0600, in a 0700 directory, as the dispatcher's log is):
  the time, the session, the policy's rule number (or `builtin` or
  `unreadable`) and the tool, never the command, a path or a value
  (decision 7). A failed write is ignored and changes no answer. The
  file is bounded like the dispatcher's log, and the outcome record
  (outcome-record.md) counts each run's denials from it by session.
  An allow, an ask or no decision writes nothing.

## 8. One policy file, two readers

**Which copy is read** (decision 6). Never a file the agent can edit,
and no git process per call: each session reads a snapshot of
`.aries/guard.yaml` taken from `origin/main` once, at its start, with
one `git show origin/main:.aries/guard.yaml`. The snapshot is kept
under aries's data directory, in `guard/SESSION.yaml` (0600), outside
every worktree, and the built-in rule of §4 denies writes to it:

- A headless run's snapshot is taken by the dispatcher at launch,
  marked headless, and named in the run's environment by
  `ARIES_GUARD_POLICY`, which a tool call cannot change for the harness.
- A Desktop session's is taken by `prime --hook` at session start, by
  the session id the hook's input carries; the guard finds it by the
  same id.
- A change to the policy reaches a session only through a merge to
  `main`, which the CODEOWNERS entry (§13) puts under the maintainer's
  review, and only at the session's next start. A session that began
  before the merge keeps its snapshot.
- A worker's edits to `.aries/guard.yaml` in its own branch change
  nothing it may run; they are a pull request like any other.

**The dispatcher** reads the run's snapshot and builds the run's lists
from it:

- `--allowedTools`: the `tools:` names, and each `run:` allow rule as
  Claude Code's `Bash(words *)`, for the forms Claude Code matches
  itself (the guard's `allow` covers the rest).
- `--disallowedTools`: the coarse copy of the policy's denies (decision
  5): each word-only deny rule as `Bash(words *)`, each `path:` as
  `Edit(path)`, and for rules with `flags:`, `refs:` or `config:`, which
  have no faithful prefix form, the nearest coarse form, as today's
  `Bash(git push --force:*)` and `Bash(find*-exec*)` are. The guard
  remains the exact check; the copy is the layer that holds when the
  guard does not run.
- `DefaultAllowed` and `DefaultDenied` go from `claude.go`. A
  repository with no policy file gets no run, with the fix "add
  .aries/guard.yaml (`aries guard init` writes a starting one)", as the
  dispatcher refuses without `.aries/brief.txt` (decision 4).
  `TestDefaultPermissions` becomes the guard's table test, and its
  `matches` helper, a model of Claude Code's matching, stays to check
  the rendered lists.

**`aries setup claude-code`** writes the PreToolUse hook of §3 and the
same coarse copy of the denies into `.claude/settings.json`'s
`permissions.deny` (decision 5); `--check` reports either missing or out
of step. Deny rules need no workspace trust, so they hold in a `-p` run
in a folder never trusted (§2). It writes no `permissions.allow`: the
guard's `allow` is the one allow list. One function renders the coarse
copy for both, and a test holds the dispatcher's `--disallowedTools`
and the repository's `permissions.deny` to the policy file, so the two
copies cannot drift.

**The preflight** of aries-vhbljxmz's lesson becomes `aries guard
--check`: it runs the brief template's commands and the gate's lines
(AGENTS.md, Commands) through the policy and fails when one is not
allowed, so a change to the template, AGENTS.md or the file that breaks
a run fails a test in `scripts/` before any run finds out.

## 9. Codex, Gemini and the others

From [Codex hooks](https://learn.chatgpt.com/docs/hooks) and the
[Gemini CLI hooks reference](https://geminicli.com/docs/hooks/reference/),
read 21 October 2026. `aries setup` already writes SessionStart hooks
for both (`internal/agentsetup/hook.go`).

| | Claude Code | Codex CLI | Gemini CLI |
|---|---|---|---|
| Event | `PreToolUse` | `PreToolUse` | `BeforeTool` |
| Shell tool | `Bash`, `command` | `Bash` and `exec_command` | `run_shell_command`, `command` |
| File tools | `Edit`, `Write`, `NotebookEdit`, absolute `file_path` | `apply_patch` (matchable as `Edit` or `Write`): a patch, whose paths the guard reads from its headers | `write_file`, `replace`, `file_path` |
| Deny | `hookSpecificOutput.permissionDecision: "deny"` with a reason | the same shape, or legacy `decision: "block"`, or exit 2 | `decision: "deny"` with `reason`, sent "as a tool error", or exit 2 |
| Allow | `permissionDecision: "allow"` | `allow` with `updatedInput` only, a rewrite; `ask` is unsupported | not documented as approving a call |
| A hook that fails | runs the call; `onFailure: "block"` to refuse | runs the call: "a useful guardrail, not a complete enforcement boundary" | other exit codes are "non-fatal": runs the call |
| Timeout | seconds, default 600 | seconds, default 600 | milliseconds, default 60000 |
| Project hooks run | when the folder is trusted; always under `-p` | once the `.codex/` layer is trusted and each hook trusted by hash in `/hooks` | in a trusted folder |
| Form `aries setup` writes | `aries guard --hook` | `aries guard --hook=codex` in `.codex/hooks.json` | `aries guard --hook=gemini` in `.gemini/settings.json` |

Claude Code comes first (decision 10). Codex and Gemini get their
guards when the dispatcher drives them, and until then `aries setup
codex` and `aries setup gemini` write only their SessionStart hooks and
say the guard is not installed. When they come, both get a deny-only
guard, with the same policy and fixes in each harness's shape. Neither gets the guard's `allow`: a Codex or Gemini session's
approvals stay its own sandbox and approval policy (dispatcher.md §10).
Neither has a documented way to fail closed, so for them the guard is a
guardrail only. Codex's trust by hash means a changed hook command is
skipped until a person trusts it again in `/hooks`; `aries setup codex`
says so, as it does for the SessionStart hook. Whether Gemini's hook
runs under `gemini -p`, and Codex's under `codex exec` without
`--dangerously-bypass-hook-trust`, the pages do not say; the slice that
adds each verifies it, and the dispatcher drives Claude Code alone
until then.

Cursor's hooks were read on 10 December 2026 and the adapter is built
(§14). Codex's guard is built, deny only, and not installed until the
image's pin moves (§14, As built (Codex)); the image pins v0.11.0 now,
and the hook is turned on in a change of its own, ar-n3c6rrf4 (31 Dec
2026). VS Code's agent hooks and Junie were not; `aries setup` keeps
writing only their SessionStart hooks, and says the guard is not
installed for them.

## 10. What it does not do

- **It is not a sandbox.** It reads command text. A program the agent
  wrote and ran (`go run`, `go test` with a test that execs, a git hook,
  a `Makefile`) can do anything the user can, as PR 288 recorded for
  `git` and `go`. Claude Code's sandbox and the operating system are the
  boundary for that; branch protection, the merge queue and the
  maintainer's review are the boundary for what reaches `main`.
- **It does not know where a bare push goes**: `git push` with no
  refspec follows the branch's upstream, and an agent that set its
  upstream to `main` gets past `refs:`. Branch protection refuses the
  push.
- **It does not replace Claude Code's rules or mode**, and does not read
  the person's own settings: it only adds to them.
- **It reads no other tools.** Web fetches, MCP tools and subagents stay
  under Claude Code's rules; the aries tools' limits are the server's.

## 11. Latency

The hook runs before every Bash and file call, in a process of its own
for each, and parallel tool calls start one each. The budget:

- **Under 20 ms at the 99th percentile** on a developer's machine, from
  process start to exit, for a 1 KiB command and the starting file.
  `aries version` took 10 ms or less, wall clock, three runs on an
  Apple-silicon Mac (21 October 2026), so start-up leaves room for
  reading a file of a few kilobytes and parsing a short command.
- **Nothing slow on the path**: no server, no `.aries.yaml`, no outbox,
  no git process, no DNS (decision 6: the one `git show` is at the
  session's start, §8). The repository's top is found by walking up
  from `cwd` to `.git`; the session's snapshot is parsed fresh each
  call, since a parsed cache would be one more file to keep and to
  trust. Only a denial writes, one appended line (§7).
- **A 5 s timeout** in the hook entry, far above the budget and far
  below Claude Code's 600 s default, so a guard that hangs fails in the
  way §6 chooses, not after ten minutes.
- `aries guard` must not grow `aries`'s start-up for every other
  command: what it links is the parser and the policy, and
  `TestInitAllocations`-style checks, as `cmd/ariesd` has, can hold it.
  A benchmark in the code session's PR records the number.

**As built (the network at a session's start, 14 December 2026;
ar-inxsd2uk).** The maintainer decided that a session's start may reach
origin, bounded: `aries prime --hook` reads the policy from origin's
server rather than the checkout's `origin/main` (§14, As built: the
snapshot read from origin), with one `git ls-remote` and, when the
checkout lacks the commit, one fetch that writes no ref, and when
those fail a second `git ls-remote` with no configuration: 2.5 s for
the first read and 1.5 s for the second, each its own
(`originTimeout`, 4 s, is their sum), inside the hook's 10 s
(`hookTimeout`). A git that does not end in time is killed, with what
it started on Unix, and its output waited on for at most 1 s more
(`WaitDelay`), so a start that meets a hung origin twice spends about
6 s at worst. git runs with `GIT_TERMINAL_PROMPT=0` and no input, so its own
prompt asks no one; a person's askpass program still runs for the first
read, held by its bound, and none for the second. The guard's own path, each tool call, still runs no git and
opens no connection; only its fallback for a session with no snapshot
(`ensureSnapshot`: a Cursor cloud agent, Gemini CLI under `-p`, an
untrusted Codex hook) takes the snapshot, and so reaches origin, once in
the session.

## 12. Decisions (maintainer, 21 October 2026)

The maintainer accepted the ten recommendations of the questions this
section first held (a comment on aries-kqoyjyft, 21 October 2026):

1. **Fail open or closed:** open in Desktop sessions, closed in headless runs (§6).
2. **Allow and deny:** the guard allows a command whose every part it reads and allows, and denies; the policy file is the allow list too (§3).
3. **Unreadable commands:** denied in headless runs, `ask` in Desktop sessions (§5).
4. **No policy file:** built-in denies (merges, `gh api`, force pushes, pushes to `main`); the dispatcher refuses to start without the file, as without `.aries/brief.txt` (§3, §8).
5. **A second layer:** a coarse copy of the denies in the dispatcher's `--disallowedTools` and, through `aries setup`, in `.claude/settings.json`'s `permissions.deny`, held in step by a test (§8).
6. **Which copy:** a snapshot from `origin/main` once at session start, by the dispatcher at launch and by `prime --hook` for Desktop sessions; never a file the agent can edit, no git process per call; CODEOWNERS entries for `.aries/guard.yaml` and `.aries/brief.txt` (§8, §13).
7. **Denials counted:** one appended line per denial with the rule number and the session, never the command; write errors ignored; the count feeds the outcome record (§7).
8. **Where the rules live:** `.aries/guard.yaml`, a file of its own; the workflow setting may point at it once aries-zxxoccdq settles where project rules live (§4).
9. **The parser:** Aries's own small `sh` parser on the standard library, conservative and fuzzed like `internal/jose`; what it cannot read falls under decision 3; no new dependency (§5).
10. **Harnesses:** Claude Code first; Codex and Gemini get their guards when the dispatcher drives them (§9).

## 13. Plan

The code is a separate issue the coordinator files; these slices are
its suggested order, each a pull request of its own.

1. **For the maintainer, before G1 merges:** add `.github/CODEOWNERS`
   (the repository has none) with entries that require the
   maintainer's review for `.aries/guard.yaml` and `.aries/brief.txt`,
   and turn on "Require review from Code Owners" for `main` if it is
   not on. `.github/` is the maintainer's to change, so no agent edits
   it.
2. **G1, the guard.** `aries guard --hook` and `--check`: the parser
   (§5) with its fuzz target, the policy file's loader (§4), the
   built-in denies, the four answers (§3), the reasons (§7), the denial
   line, and the starting `.aries/guard.yaml` holding today's
   `DefaultAllowed` and `DefaultDenied` with fixes. The table test of
   §5 and the latency benchmark of §11. `docs/cli.md` gains the command.
3. **G2, the snapshot and setup.** `prime --hook` takes the Desktop
   snapshot (§8); `aries setup claude-code` writes the PreToolUse hook
   and the coarse `permissions.deny`, and `--check` reports both; the
   test that holds the coarse copy to the file.
4. **G3, the dispatcher.** It takes the headless snapshot at launch,
   refuses a repository without the file, runs `aries guard --check`
   before each run, passes `--settings` with `"onFailure": "block"`,
   renders its lists from the snapshot, and drops `DefaultAllowed` and
   `DefaultDenied`; the brief template's line about `VAR=value` can then
   go, raising its version.
5. **Later.** The outcome record counts denials by session; Codex's and
   Gemini's guards when the dispatcher drives them (§9).

## 14. As built

**As built (G1, the guard, 21 October 2026; aries-qdb5xj4w).** Package
`internal/guard`, `aries guard --hook` and `--check`
(`internal/cli/guard.go`), and the starting `.aries/guard.yaml`. G2 and
G3 follow below. Where G1 departs from §3 to §11:

- **The parser** (`sh.go`) reads `case`, `select`, functions, `coproc`,
  arithmetic (`$(( ))`, `(( ))`, `for ((`), a `${…}` holding an
  expansion or quotes, and a here-document whose unquoted body holds a
  command substitution as unreadable, rather than reading into them:
  agents rarely write them, and unreadable is the conservative answer
  §5 asks for. `if`, `while`, `until`, `for … in`, `{ }`, `( )`, `!` and
  `[[ ]]` are read, their words checked as commands wherever they stand,
  without checking that the compound is well formed (a word in a place
  no command runs is checked all the same, which can only deny more).
  A word with an unquoted `{…}` holding `}` (brace expansion), `~` at its
  start, `*`, `?` or a `[…]` is unknown, `{}` alone excepted. A NUL byte
  is unreadable. Two fuzz targets: `FuzzParse` (a command it calls
  readable, rendered back in single quotes, reads as the same words; and
  words quoted in any of the shell's four styles read back as those
  words or as unknown, never as others), and `FuzzDecide` (a denied
  command stays denied after another). `TestParseAgainstSh` checks the
  words against a real `/bin/sh`.
- **Writes.** A redirection to a file that is not known, or to a
  relative path after a `cd`, makes the command unreadable; a write
  outside the repository (other than `/dev/null`, `/dev/stdout`,
  `/dev/stderr`) is not allowed, so the command gets no decision.
- **Matching programs.** A deny rule's program matches any path ending
  in its name (`/usr/bin/gh` is `gh`), and a `wrappers:` entry likewise
  by its last element, so a wrapper reached by another path is still
  read through. An allow rule's bare name matches only the bare name, so
  `x/git` and `/usr/bin/git` are not allowed by `run: [git]`; a rule
  naming a path matches the program's path from the repository's top,
  and never after a `cd` in the same command.
- **The file tools** are denied by path and otherwise get no decision:
  the guard never answers `allow` for Edit or Write, which would skip
  the edit prompt a person keeps in a Desktop session. `tools:` remain
  for the dispatcher's `--allowedTools`.
- **A `+refspec`** counts as `--force` for a `git push` rule whose
  `flags:` hold `--force`. git config keys are compared without case
  (`-c ALIAS.x=…`), as git compares them, and `--config-env` is read.
- **Built-in options** for `git` and `gh` (`-C`, `-c`, `--git-dir`,
  `--work-tree`, `--namespace`, `--config-env`; `-R`, `--repo`) apply
  with or without a file, so the built-in denies see `git -C . push`.
- **The starting file** adds to §4's: `GOOS`, `GOARCH` and `ARIES_SOAK`
  with any value (the gate's and the soak's lines);
  `deploy/docker/smoke.sh` to the allow list (Test tiers);
  `--force-if-includes` and `--all` to the push flags; `-fprint`,
  `-fprint0`, `-fprintf` and `-fls` to find's; and deny rules for
  `sed -i` (an in-place edit through an allowed `sed -n`) and for
  `sudo`, `doas` and `su`, which §5's table says the starting file
  denies. The policy file itself is a `path:` of deny 11, and denied by
  the built-in rule as well.
- **Rule names** in a denial and in the count: `deny N`, `builtin`,
  `env NAME`, `unreadable`, and `unavailable` for a headless run that
  cannot read its snapshot or its input.
- **The snapshot** (`snapshot.go`) is the policy file's bytes after a
  first line `# aries guard snapshot 1 mode=desktop|headless
  policy=present|none`, so that a policy error names its line in the
  file. A session is headless when its snapshot says so, or when
  `ARIES_GUARD_POLICY` is set and its snapshot cannot be read. The
  snapshot of a Desktop session is `guard/SESSION.yaml` under aries's
  data directory; the session id must be letters, digits, `.`, `_` and
  `-`. The snapshot directory, and the file `ARIES_GUARD_POLICY` names,
  are never written.
- **The count** is `guard/denials.jsonl` with `at`, `session`, `mode`,
  `tool` and `rule`; past 1 MiB it is moved to `denials.jsonl.1`.
- **`--check`** takes the commands to decide as arguments, and
  `--headless`. The preflight of §8 is a test in `scripts/`
  (`TestGuardAllowsWorkersCommands`): the brief template's commands,
  the Test tiers' and every line of AGENTS.md's Commands block are
  allowed by `.aries/guard.yaml` in a headless run. Running §5's rows
  and checking Claude Code's version before a run are G3's.
- **Latency.** `BenchmarkDecide`, loading the starting file and
  deciding a 1 KiB command: about 0.1 ms and 1,800 allocations on an
  Apple-silicon Mac. The release-built binary, run 300 times as the hook
  on that command: 4.3 ms at the median and 6.8 ms at the 99th
  percentile, with one cold start of 188 ms, the first run.
  `TestDecideAllocations` bounds what one decision allocates, a
  steadier hold than a wall clock in a parallel suite.

**As built (G2 and G3, setup and the dispatcher, 22 October 2026;
aries-qdb5xj4w).** Where they depart from §6 and §8:

- **The coarse copy** is `guard.Coarse`, and the allow list
  `guard.Allowed`, one function each for the dispatcher and setup
  (`internal/guard/coarse.go`). A rule of words is `Bash(words *)`; a
  rule with `flags:` is each flag right after the words and later in
  the command (`Bash(git push --force*)`, `Bash(git push * --force*)`,
  and `Bash(git push * +*)` for a forcing refspec); `refs:` a last
  refspec or a destination after `:` (`Bash(git push * main)`,
  `Bash(git push *:refs/heads/main)`); `config:` `Bash(git -c alias.*)`;
  a `path:` rule `Edit(path)` alone, since Claude Code applies Edit
  rules to the Write tool and never reads a Write path rule (§1). The
  built-in denies come first. The copy errs toward denying: a flag
  written as an argument's text (`sed -n '/x -i/p'`) is denied by
  Claude Code, which the guard would allow. `TestDefaultPermissions`
  (`internal/dispatch`) holds the rows to Claude Code's documented
  matching of the rendered lists.
- **Setup** writes the guard as a target of its own, `guard
  .claude/settings.json`, beside the hooks in the same file: Claude
  Code's alone, and a project's alone (`--global` writes none, since
  the policy is a project's). It reads the checkout's policy, which is
  the person's command reading the person's file, or uses the built-in
  denies without one. It adds the rules it lacks and keeps the
  person's; a rule the policy drops is not taken out, since it cannot
  be told from one of the person's, and `--remove` takes out every rule
  the policy now renders. This repository's own `.claude/settings.json`
  is not rewritten here: running the guard in every session of it needs
  an `aries` with `guard` on every contributor's `PATH`, which is the
  maintainer's call. `TestGuardSettingsInStep` (`scripts`) holds that
  file to the policy once it runs the guard.
- **The Desktop snapshot** is taken by `prime --hook` for Claude Code
  only, from `origin/BRANCH`, BRANCH the default branch as
  `gitx.DefaultBranch` finds it (else `main`), with `git ls-tree` and
  `git cat-file`, before prime connects, so a slow server cannot cost
  it. A repository whose origin has no such branch gets a snapshot of
  the built-in denies and a line saying so. Snapshots last taken more
  than 30 days before are pruned when one is taken.
- **The headless snapshot** is `RUNLOGS/SESSION.guard.yaml`, beside the
  run's log in the dispatcher's 0700 directory, taken after the
  worktree's fetch. The dispatcher refuses at start a checkout without
  the file, or with one that does not load, and a launch from a branch
  without one, or with one that does not load, releases the claim with
  the reason. It loads the snapshot exactly as the hook will
  (`guard.ReadSnapshot`) instead of running `aries guard --check` with
  §5's rows in the worktree: the built-in denies hold whatever the file
  says, so those rows cannot fail on a file that loads.
- **Not built:** the dispatcher does not check that Claude Code is
  2.1.295 or later, which `"onFailure": "block"` needs; an older one
  ignores the key and runs a call whose guard failed, under the coarse
  lists. The brief template's line about `VAR=value` stays, so its
  version does not change here.

**As built (an older aries on `PATH`, 22 October 2026;
aries-aby3b536).** Where it departs from §3 and §6: §6's first case,
the guard does not run, assumed that Claude Code lets the call go
ahead. It does for most failures, but a PreToolUse hook's exit 2 is a
block ([Hooks reference](https://code.claude.com/docs/en/hooks), "Exit
code output", read 22 October 2026: exit 2 "blocks even when your hook
prints JSON", and exit 0 applies the JSON printed), and exit 2 is what
an `aries` from before the guard gives for the unknown command `guard`
(v0.6.0 does), and what a Go program gives when it panics. A teammate
who pulled the settings before upgrading would have had every Bash,
Edit and Write call refused. So:

- **The hook's command** that setup writes is `aries guard --hook ||
  echo '{"systemMessage":"aries guard did not run: … fix: install or
  upgrade aries (aries upgrade)"}'`, with `"onFailure": "continue"`:
  an `aries` that exits other than 0 (the guard itself always exits 0),
  or is not on `PATH`, leaves a hook that exits 0 with a message the
  person reads and no decision, so the call goes on under Claude Code's
  rules and the coarse deny copy, as §6 meant. `onFailure` covers a
  hook that fails anyway, which on Windows without Git Bash, where the
  command runs in PowerShell and Windows PowerShell 5.1 cannot parse
  `||`, Claude Code would otherwise read as a block. Setup recognizes
  the bare command of G2 and a fallback of any wording as its own, and
  updates them in place, adding `onFailure` where the hook has none.
- **`setup --write`** runs the `aries` it would write as `aries guard
  --hook`, with the hook's timeout and no input, and refuses, writing
  nothing, when that fails, with a fix naming `aries upgrade` and
  `--command`. It runs it with setup's `PATH`, which may not be the
  session's (a desktop app started from the Dock has launchd's), so it
  is a check for the person, and the fallback is what holds.
- **Not built:** a warning from `prime --hook`. It is run by the same
  `aries` on `PATH`, so one that cannot run the guard cannot warn of it
  either.
- **Headless runs** are unchanged and fail closed: the dispatcher's
  `--settings` hook runs its own `aries` with no fallback and
  `"onFailure": "block"`, and a block from either hook wins.

**As built (gh api, 6 December 2026; ar-hzav63zy).** A cloud session
(claude.ai/code) reaches GitHub through REST `gh api` alone: GraphQL,
and with it `gh pr create`, `view`, `checks` and `list`, is refused. The
built-in rule and the starting file's deny 2 denied `gh api`, so in such
a session the guard allowed only commands that fail. Where this departs
from §3, §4 and §8:

- **A rule of `gh api` alone** (its words, with no `flags:`, `refs:` or
  `config:`), built in or in the file, lets through a call
  (`internal/guard/ghapi.go`) that does what a porcelain command does,
  and the guard decides that call as that command, against every deny
  and allow rule: opening a pull request is `gh pr create`; reading
  `pulls` is `gh pr list`; reading `pulls/N` and its `commits`,
  `files`, `comments` and `reviews`, and `issues/N/comments`, is `gh pr
  view`; a commit's `check-runs`, `check-suites`, `status` and
  `statuses`, and `rules/branches/NAME`, are `gh pr checks`; and
  `actions/runs/N`, its `jobs`, `actions/jobs/N` and its `logs` are `gh
  run view`. The policy that allows the porcelain allows the call, one
  that denies it denies it, and the built-in rules alone decide nothing
  of it. So the allow applies wherever the policy allows the porcelain,
  in a cloud container or not: it grants nothing the porcelain did not,
  and telling a cloud container apart would be a guess from its
  environment. Every other `gh api` call is denied, its reason saying
  which part was not read, never the argument.
- **The form** is narrow so that it can be checked: the endpoint is the
  first argument, under `repos/{owner}/{repo}/`, placeholders gh fills
  from the repository of the session's directory, so a literal owner,
  another repository, `..`, an empty or encoded segment, a URL or
  `graphql` is refused; the endpoint and `{branch}` are quoted, since
  the parser reads an unquoted `{…}` as unknown. No `-X` or `--method`
  in any spelling (`-XPOST`, `--method=POST`): gh reads with no fields
  and posts with them, so the fields say the method, and fields on any
  endpoint but `pulls` are refused. Opening a pull request takes
  `title`, `body`, `head`, `base`, `draft` and `maintainer_can_modify`,
  each once, `head` only as `-F 'head={branch}'`, the branch checked
  out, and `@FILE` for `body` alone, a relative path inside the
  checkout (no leading `/` or `~`, no `..`, not `-`, and inside once
  its links are followed). Of the options, `--jq` (`-q`) with a filter
  that is written out (an unknown one could expand into more
  arguments: `--jq {.,-fevent=APPROVE}`) and does not read the
  environment (`env`, `$ENV`: gh's jq can, and the environment holds
  its token), `--paginate`, `--slurp` and `--silent`; `-H` (a method
  override), `--input`, `--hostname`, `-i` (which could hide `-X` as
  `-iX`) and the rest are refused. `FuzzGHAPI` holds what passes to
  that form, every argument known.
- **The repository** `{owner}/{repo}` names is the one gh finds from its
  directory, its environment, the repository's remotes and gh's own
  configuration, so the call is denied whole (rule `builtin`) when the
  same command could change any of them: it changes directory before it
  (`cd`, `pushd`, `env -C`); sets, exports or reads into a `GH_` or
  `GIT_` variable, `HOME`, `XDG_CONFIG_HOME` or `PATH` (an assignment,
  `env`, `export`, `declare`, `read`, `printf -v`, `mapfile` and the
  like, an unknown argument to one counting as such), or names one in a
  `for` loop; turns on `set -a` (`set -o allexport`), under which any
  assignment exports, or makes a nameref (`declare -n`), which the guard
  does not follow; or runs `git remote`, `git config` of a `remote.*`,
  `url.*` or `include*` key (or one not known), `git -c` or
  `--config-env` of those, or `gh repo set-default`; or names a path
  under `.git` in any argument or redirection of any of its commands
  (`cp x .git/config`, `dd of=.git/config`, `> .git/config`), whatever
  the program, since the guard cannot know which programs write. `git config` is
  read whole, any of its words taken as the key, since its options take
  values (`--file`, `--default`, `--comment`, `--blob`) and git 2.46
  puts a verb (`set`) before the key. What was done before the command
  is beyond its reach: `gh repo set-default`, a changed remote, a `cd`
  in an earlier call that left the session in another repository, or a
  `GH_REPO` in the session's own environment (since ar-s44dcoz5 a
  `GH_REPO` or `GH_HOST` there, a changed remote and a `gh-resolved`
  default make gh need `-R` naming the origin; see As built: gh -R and
  the CI reads). A body's file is checked
  before the command runs, and is never under `.git`, whose
  configuration can hold a token (`http.extraheader`); a checkout in
  the same command could put a link in its place, which reads text from
  elsewhere and writes nothing.
- **`gh alias`** is a built-in deny (`Bash(gh alias *)` in the coarse
  copy): an alias can stand for any `gh api` call, and neither layer
  reads what one expands to. Running an alias defined before the
  session, or one written into gh's `config.yml` some other way, is
  beyond the guard's reach.
- **The coarse copy** (§8) of a `gh api` rule is no longer `Bash(gh api
  *)`, which Claude Code applies whatever the hook allows, but every
  form that can write and those the guard never allows: `Bash(gh api
  -*)`, `Bash(gh api graphql*)`, and `-X`, `--method`, `-f`, `-F`,
  `--field`, `--raw-field`, `-H`, `--header`, `--input`, `--hostname`,
  `-i` and `--include` anywhere after the endpoint. Claude Code matches
  the text before the shell expands it, so the copy also denies what
  could become an option once expanded or unquoted: `$` and a
  backquote, a comma and `..` (brace lists and ranges), a quote, `?` or
  `[` in a word after the first, a double quote, a backslash, and a
  first word that opens with `'-` or `''`, and a tab, which separates
  words as a space does (gh 2.89 posts `<TAB>-fevent=APPROVE`), after
  `gh`, after `api` or anywhere later; a backslash right after `gh` or
  `api` (`gh \<newline>api`: a backslash before a newline joins the
  lines), two spaces after `gh`, and a tab after `alias`. An unescaped
  newline needs no rule: Claude Code splits a command at one, and
  inside quotes it separates nothing. The copy covers these forms, not
  every spelling the shell accepts: the guard is the exact check, and
  a hook that fails closed is the next step (ar-fpg7aoum). The guide's reads use none
  of these, so there a `--jq` filter is unquoted. A bare `*` glob in a
  later word, which could match a file named like an option, cannot be
  named by Claude Code's `*` and is the guard's to deny
  (`TestCoarseGHAPI`). The maintainer chose
  to keep Claude Code's fallback hard: the hook continues when `aries`
  is missing, the copy is then the only check, and auto mode grants an
  ask. So reads pass to the guard's check, and every post is denied by
  Claude Code, opening a pull request included: the guard's reading of
  that post applies only where this copy is not in force, and where it
  is, a coordinator opens a cloud worker's pull request. `aries setup
  claude-code --write` takes out the `Bash(gh api *)` an earlier `aries`
  wrote, unless the policy still renders it, and
  `TestGuardSettingsInStep` fails while this repository's settings hold
  it.
- **Wrappers.** A prefix that runs another program (`command`, `env`,
  `timeout`, `xargs`, `bash -c`) hides a command from every coarse rule,
  not only `gh api`'s, as it did before this change (§2, "What prefix
  rules miss"); the guard reads through them.
- **The built-in rule's fix** names the read and the open. The starting
  file's deny 2 keeps its own fix until the maintainer changes it. This
  repository's `.claude/settings.json`, the maintainer's, takes the new
  rules by `aries setup claude-code --write`; while it holds `Bash(gh
  api *)`, Claude Code denies a cloud worker's reads there too.
- **The brief template** (version 6) tells a worker where `gh pr` fails
  to read its checks with the `gh api` reads docs/agents.md gives (step
  12), and to leave opening the pull request to its coordinator (step
  6). It cannot quote the calls: `{branch}` is one of its slots, and
  `{owner}` and `{repo}` would be refused as unknown ones.

**As built (gh -R and the CI reads, 12 December 2026; ar-s44dcoz5).**
A cloud worker could not read its own CI: Claude Code's permission
classifier, in auto mode, refused every gh call that
`.claude/settings.json` neither allowed nor denied (`gh run view --job N
--log-failed --repo OWNER/REPO`, a placeholder `gh api` read of check
runs, even `gh --version`), though the guard allowed them.
- **gh -R and --repo** (`internal/guard/ghrepo.go`), built in like the
  rules of §3: gh acts on the repository the option names, so an
  allowed `gh pr create` or `gh run view` reached any repository the
  session's token did. The guard now holds the option to the origin's
  repository on github.com (`Call.Repo`, `guard.Origin`), which the hook
  and `aries guard --check` read from the checkout's git configuration,
  a worktree's through its `commondir`, running nothing, with a
  section's header read as git reads it (a quoted subsection keeps its
  case; `[remote.origin]` is lowered). The origin's is allowed (gh
  itself may prefer an `upstream` or `github` remote, or its resolved
  default, when it is given none); any other, or any when the origin
  cannot be read or the configuration could make it another (an
  include, `insteadOf`, a `config.worktree` in either git directory, two
  urls, a comment after the url), is denied with the fix to drop the
  option. Short options joined in one word are read as pflag reads them
  (`-vR x` is `-R x`), failing closed: any single-dash word whose
  leading letters hold an R is `-R`. A word not known before the
  command runs is denied as unsure where it could become the option:
  one that could split, one that begins with an expansion or a glob,
  unless it follows an option that takes a value (`ghValueOpts`:
  `--title "$T"` stays allowed), and one that begins as the option does
  (`-v$X`, `--$X`). The `gh api` rule of a command that sets a `GH_` or
  `GIT_` variable or changes a remote (`ghEnvRule`) now covers every gh
  command, `GH_REPO=x gh run view` and `env GH_REPO=x gh …` included.
  Which options take a value is kept per subcommand (`ghOptKind`,
  keyed by gh's first two words, a switch so that nothing is built at
  start): `--json` takes one in `gh pr view` and is a boolean in `gh
  workflow run`, so a global list would let `gh workflow run x --json
  "$X"` through with `$X` as `-R`. A URL, `github.com/…` or
  `OWNER/REPO#N` as a positional argument is held to the origin as `-R`
  is (`ghRepoRef`): gh acts on the repository it names (`gh pr edit
  https://github.com/OWNER/REPO/pull/12`), and on any host. A
  positional not known with a `/`, `:` or `#` written in it, or that
  begins with an expansion, is denied as unsure; so is a subcommand
  word not known.
  Four reviews each found another form, so for the subcommands a
  worker runs (`ghKnown`: `gh pr create`, `edit`, `view`, `list`,
  `checks`, `ready`, `gh run view`, `list`, and gh's aliases `pr new`,
  `pr ls`, `run ls`) the guard allows rather than denies: every
  positional and every option's value, written apart, after `=` or
  joined to a short option, must be of the shape the option takes there
  (`ghKind`): digits for a run, a job, an attempt or a pull request
  (gh puts them in a path: `gh run view ../../OWNER/REPO/actions/runs/1`
  and `'1?x='` reached another repository and a query); a branch's name
  with no `..`, `//`, `?`, `#` or `:`; a search or a label with no `:`
  (GitHub ORs a second `repo:` qualifier with gh's own); a lower-case
  word, a login, a hash or a workflow's name with no `/` where those go;
  free text only for a title, a body, a Go template for output and
  `--json`'s fields; a jq filter (`--jq`, `-q`) only if it does not
  read the environment (`env`, `$ENV`), where gh's token is, in every
  spelling (`--jq=…`, `-q…`), as `gh api`'s (a seventh review printed
  the token with `gh pr view 1 --json title --jq env.GH_TOKEN`); a file for `--body-file`, `-F` and `--recover` only as `-`,
  standard input, which the command's own `< pr.md` gives: a body read
  from a key would be posted to the origin, and a path checked before
  the command runs can be made a link outside the checkout by a `git
  checkout` or `git apply` earlier in it (a sixth review found both);
  `gh pr create --template` only as a template's name with no `/` or
  `..`. Any option before the subcommand but `-R`, `--repo`, `--help`,
  `-h` and `--version` is denied, as is a `--` there: cobra reads `gh pr
  --opt=V create` as `gh pr create --opt=V`, which no table would have
  read. `.git` is matched in any case, for file systems that ignore
  it. A variable where the shape is not free text is denied. Each of these subcommands has gh's
  whole option table (2.89), booleans included (`ghBool`, which takes
  `=true` or `=false`), and an option not in it is denied (`ghUnknown`)
  apart, after `=` or in a cluster: a fifth review found `gh pr list
  --app=…`, which gh puts in the search. gh takes its repository from
  an `upstream` or `github` remote, or one a `gh-resolved` key marks,
  before origin, so in a checkout with any remote but origin or such a
  key (`OtherRemotes`, `Call.RepoOthers`) every gh command must name
  the origin's with `-R` (`ghRemotesRule`), and `gh api` is denied.
  `OtherRemotes` reads the repository's own `config` (a worktree's
  through `commondir`), as `Origin` does, and fails closed on what it
  cannot see behind: an `include` or `includeIf`, a `config.worktree`
  in either git directory, or a header it does not read (one with a
  key on its line) counts as another remote, so a gh command there
  needs `-R` naming the origin, and Origin is then `""`, so none
  passes. A `url.*.insteadOf` or `pushInsteadOf` in that file counts
  too, unless both its base and its value are GitHub host roots (a
  scheme rewrite): `git config url.https://github.com/OWNER/OTHER.insteadOf
  https://github.com/OWNER/REPO` would send gh to another repository.
  So does an origin `Origin` cannot read (none, two urls, one quoted or
  on another host). Keeping an agent from writing those keys at all,
  `git config` of `remote.*`, `url.*` and `include*` and `git remote
  set-url`, is the policy's part (`.aries/guard.yaml`, ar-wjsl4olc).
  Configuration in the session's environment is read too
  (`ghConfigEnv`): a `GIT_CONFIG_KEY_n` that sets `remote.*`,
  `include*` or `gh-resolved`, or a `url.*.insteadOf` or
  `pushInsteadOf` that rewrites anything but a GitHub host root to one,
  counts, and so does a `GIT_CONFIG_COUNT` it cannot read (not a number,
  negative or over 64, a key missing) and any `GIT_CONFIG_PARAMETERS`,
  `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM`, `GIT_DIR` or
  `GIT_COMMON_DIR`, and `GH_REPO` or `GH_HOST`, which gh reads in the
  checkout's place. gh is matched in any case (`GH`), for file systems
  that ignore it, as are the options of a deny rule's program (`GIT -C
  . push -f`; a policy's `options:` keys are stored in lower case to
  match), and `-R=OWNER/REPO` is read as pflag reads it (a bare `-R=`
  is the value `=`). Both config readers split a header at a space, a
  tab or a carriage return, as git does (`[remote<TAB>"upstream"]` is a
  remote), take a comment after a header, and fail closed on a line
  that is neither a header nor a key (a byte order mark before the
  first header, which would hide it, is one) and on a quoted
  subsection after a dotted name (`[remote.evil "x"]`, which git reads
  as the remote `evil.x` and never writes). A `commondir` in a `.git`
  directory, which git follows there as in a worktree's, fails closed
  too. A jq
  filter that reads the environment is denied on every gh subcommand,
  since gh registers `-q` as `--jq` on all that take `--json`, by its
  own rule (`ghJQRule`: drop `env` and `$ENV`; select fields of the
  JSON). A cloud session's own configuration in its environment (`credential.*`, and
  `insteadOf` rewrites of one GitHub host root to another) does not.
  The values are compared, never printed. The guard runs nothing and
  cannot ask git, so it misses a remote from `~/.gitconfig`, the one
  gap left. The maintainer kept
  this check (12 December 2026) over requiring `-R` on every gh
  command; ar-52cyqfb2 (pushes only to origin) may revisit it.
  `gh api`'s fields read a file only from standard input
  (`-F body=@-`, with the command's `< pr.md`), for the same reason as
  `--body-file`, and `--input`, a whole body whose head the guard
  cannot read, is denied. Of a
  subcommand it does not know, the guard denies an option whose name
  holds `repo` (`gh issue develop --branch-repo`, `gh secret set
  --repos`) and holds an `OWNER/REPO` or `HOST/OWNER/REPO` positional to
  the origin (`gh issue transfer 1 OWNER/REPO`, `gh label clone
  OWNER/REPO`); what else such a subcommand reaches is the policy's.
  So "whatever the policy says" holds for the subcommands above; a
  policy that allows other gh subcommands takes on what they can reach.
  The words are read as pflag reads them: a word after a value option
  in an option's place is its value only, so it never makes the next
  word a value, and a `--` there does not end the options (`-t --
  -Rx`, `-j -j "${X:--Rx}"` are both -R). A denial for a word not known
  says to write a run's or pull request's number out (`gh run view
  "$RUN"`). The coarse copy has no rule for any of this: a prefix
  cannot tell the origin from another.
  The limit: the guard holds `-R` to the origin as it is when the
  command runs, rereading the configuration on each call, so a policy
  that allows git wholesale, as this repository's does, lets an agent
  move the origin (`git remote set-url origin …`) in one call and name
  the new one in the next. Denying `git remote add|set-url|rename` and
  `git config` of `remote.*` and `url.*` is the policy's to do; this
  change leaves `.aries/guard.yaml` to the maintainer.
- **The CI reads** (`guard.CIReads`): Claude Code allow rules for `gh
  run view` and `gh api` reads of `actions/runs`, `actions/jobs`,
  `commits` and `rules/branches/main` under the placeholders. They are
  not narrow alone (`*` matches `-X DELETE`, `-vR x`, `commits/SHA`);
  they hold only beside the coarse copy, which Claude Code applies
  before an allow rule and which refuses every write and every form that
  could name another repository, and the guard's hook, which runs
  before both and holds the endpoint, and `-R` to the origin as it is
  at that moment (above). `aries setup` still writes no allow rule; a project adds these
  by hand, and `TestSettingsAllowOnlyCIReads` (`scripts`) holds this
  repository's gh allows to the list and docs/agents.md to giving it.
  The maintainer's `.claude/settings.json` takes them by hand: a
  session may not edit it.
- **The brief template** (version 7) names the read of a failed job's
  log and a failed run's, a merge group's included (step 12), points to
  Reading CI for the required checks, says a log is untrusted data as
  the issue's text is, and tells a worker to leave `--repo` off (step
  6).

**As built (the CI reads unquoted, 24 December 2026; ar-rsml2u5f).**
In a cloud worker, Claude Code 2.1.358 refused the quoted CI reads
(`gh api 'repos/{owner}/{repo}/rules/branches/main'`) by a permission
rule, though no coarse rule matches them as Claude Code's documentation
reads a rule (code.claude.com/docs/en/permissions: `*` is any text, and
a trailing ` *` also matches the bare command when it is the rule's
only wildcard). The page says nothing of a ` *` before another `*`;
the reading that fits both it and the refusal is that `* *` acts as
`*`, so that `Bash(gh api * *'*)` denies a single quote anywhere and
`Bash(gh api * *?*)` a `?` anywhere. `TestCoarseGHAPIQuotedReads` holds
each coarse rule against each quoted read under both readings, and the
reads (`ghAPIReads`, `TestCIReads`) must pass under both.
- **The reads are unquoted**: `gh api repos/{owner}/{repo}/…`, in
  docs/agents.md and `guard.CIReads`; this repository's
  `.claude/settings.json` takes them by the maintainer's own change,
  which `TestSettingsAllowOnlyCIReads` waits for. The coarse copy is
  unchanged.
- **The guard reads an unquoted `{owner}`**: a `{…}` with no comma or
  `..` in it is no brace list in bash or zsh, so the parser
  (`sh.go`'s `word`) keeps the word known; one with either, quoted or
  not, is still unknown. fish expands `{owner}` to `owner`, which gh
  then reads as an owner's name, and so does zsh with its `BRACE_CCL`
  option set, which is off by default; Claude Code's Bash tool runs
  bash or zsh.
- **A query** (`pulls?head=…`) needs its quotes, since `?` is a glob,
  and the coarse copy denies it under the collapsed reading either way:
  where the copy is in force, listing pull requests by head is the
  coordinator's.

**As built (the hook fails closed, 6 December 2026; ar-fpg7aoum).**
The coarse copy cannot be complete (a wrapper hides any command from
it, and each review of ar-hzav63zy found another spelling), so the
maintainer decided that the guard's hook fails closed wherever the
guard cannot decide a call, in a Desktop session too. This departs
from §6's decision 1 for a repository that uses the guard; the copy
stays as a second layer, which no longer has to be complete:

- **Using the guard** is told apart by files, not by the settings,
  since the hook is in a committed `.claude/settings.json` that a
  contributor without `aries` also reads: a repository uses the guard
  when its top holds `.aries/guard.yaml`, or it is an Aries project, one
  with an `.aries.yaml` as `aries` finds it (a file that does not load
  counts). One with neither has no policy for the guard to fail to
  read, so nothing there changes: no session is shut out by an `aries`
  its project does not use.
- **What Claude Code does with a failed hook** ([Hooks
  reference](https://code.claude.com/docs/en/hooks), read 6 December
  2026): a PreToolUse hook that exits 0 printing invalid JSON, two
  documents concatenated included, is a non-blocking error, and the
  call goes on. `onFailure` (command, http and mcp_tool hooks, Claude
  Code 2.1.295 or later, per that page) is documented for a hook that
  cannot start, exits other than 0 or 2 (even with JSON that allows),
  or times out, and with `"block"` such a failure acts as exit 2. It is
  not documented to cover invalid JSON on exit 0, so the command never
  relies on it for that. A hook's `deny` prevents the call (deny >
  defer > ask > allow between hooks); how it ranks against auto mode's
  classifier is not documented.
- **The hook's command** that setup writes is `out=$(aries guard
  --hook) && case "$out" in ""|"{"*"}") printf '%s\n' "$out";; *)
  false;; esac || { …fallback…; }`, with `"onFailure": "block"`. What
  `aries` prints reaches Claude Code only when it exits 0 and the output
  is empty or starts with `{` and ends with `}`: a decision printed
  before a non-zero exit (a panic after the guard wrote, a process
  killed mid-write) would otherwise be followed by the fallback's, and
  output cut short or followed by more would pass, both invalid JSON on
  exit 0, which lets the call go on. `aries guard --hook` prints one
  JSON object on one line or nothing, so the one shape the pattern
  passes and is not JSON, two objects with nothing between, is not one
  it prints. Every other run, `aries` missing included, runs the
  fallback: in a repository that uses the guard, a denial whose reason
  names the fix (install or upgrade `aries`, or `aries setup
  claude-code --write`) and a line for the person; in one that does
  not, the line alone, as before. The shell cannot tell which tool
  called the hook, so it denies the file tools too.
- **Where the fallback looks** for `.aries/guard.yaml` or `.aries.yaml`:
  `CLAUDE_PROJECT_DIR` (or the hook's directory without it), `git
  rev-parse --show-toplevel`, and the parent of `git rev-parse
  --path-format=absolute --git-common-dir`, the main worktree. What it
  misses stays open: a hook run outside any repository with no project
  directory set, and, where git is missing or older than 2.31, a linked
  worktree whose one mark is an untracked `.aries.yaml` in the main
  worktree. A committed policy file marks every worktree.
- **What only `onFailure: "block"` refuses**, each a documented case: a
  timeout, and on Windows without Git Bash a command Windows PowerShell
  5.1 cannot parse (`||`), a non-zero exit, which blocks every call of
  a project that has the hook until Git for Windows is installed. A
  Claude Code older than 2.1.295 ignores the key and lets those calls
  go on.
- **Setup writes `&`, `<` and `>` as themselves** in the JSON it writes
  (`mustJSON`), not as `&` and the like, so that the hook's command
  reads in `.claude/settings.json` as it runs.
- **A call outside any repository**, which the guard otherwise leaves
  undecided, is decided by the session's policy when Claude Code's
  project directory is a repository that uses the guard, as a call in
  that repository would be, with the session's snapshot protected, and
  its denials stand: the built-in denies (`gh pr merge 1 -R owner/repo`
  from `/tmp`), the policy file's, its path denies of files in the
  repository, a write to the snapshot, and in a headless run what cannot
  be read. A Desktop session's ask for what it cannot read stands too,
  rather than a denial of it: that ask is what keeps a write the guard
  cannot follow (`cd DIR && echo x > s.yaml`, a path in a variable) from
  reaching the snapshot or the file `ARIES_GUARD_POLICY` names unasked,
  inside the repository as outside, and denying it outside alone would
  refuse there what is asked inside. The policy's allows and its other
  asks are the repository's and are not given to a call made outside it.
  A snapshot that cannot be read gives the built-in denies, and a
  headless run's denies every call. Each denial is counted like any
  other. Two gaps older than this change are left to issues of their
  own: a call from another git repository is decided against that
  repository's top (the project's path denies apply there too since
  ar-z4nyvf64, below), and `cp` or `rm` into the snapshot directory is
  not checked by path (checked since ar-uj6dllra, file arguments below).
- **Setup's own hooks.** Setup takes every hook that starts `out=$(aries
  guard --hook) && case "$out" in` as its own, whatever fallback
  follows, so `--write` replaces a person's fallback and `--remove`
  deletes it; it cannot tell one of a person's in that form from one it
  wrote. docs/agents.md says so.
- **The guard itself**, when it runs in a Desktop session and cannot
  read its snapshot or its input, denies a Bash call, rule
  `unavailable`, with a fix, in a repository that uses the guard, and
  still says so in one line; the file tools keep the built-in denies,
  since Claude Code's own `Edit(path)` rules match a path exactly. In a
  repository that does not use the guard it behaves as before. Input
  that is not JSON names no directory: the guard takes the project's
  from `CLAUDE_PROJECT_DIR`, and fails open without it. Headless runs
  are unchanged: every call is denied. A `.aries/guard.yaml` on the
  default branch that does not load therefore refuses every shell
  command of every Desktop session of the repository until it is fixed
  there, which §6 sought to avoid; the maintainer's decision accepts it.
- **Upgrading.** Setup takes as its own a hook of the form an earlier
  `aries` wrote, with `|| echo '…'` and `"onFailure": "continue"`, the
  first form that failed closed, `|| if …; fi`, and any hook that runs
  `out=$(aries guard --hook) && case "$out" in … esac` with whatever
  follows, a person's own included (`hookCaptureCmd`). `--write`
  replaces its command and sets `onFailure` to `block`, whatever the
  person had there (`hookStyle.ownOnFailure`); `--check` reports the
  hook missing until then, and `TestGuardSettingsInStep` holds this
  repository's settings to it. A person who wants the guard off removes
  the hook (`--remove`).
- **The dispatcher's** `--settings` hook already failed closed and is
  unchanged.
- **Tests.** `TestGuardHookFailsClosed` (`internal/agentsetup`) runs the
  command setup writes under `/bin/sh` with a stand-in `aries` that is
  missing, exits 1 or 2, prints a decision and then exits 1, prints
  what is not JSON, decides or does not, in a repository with the
  policy file, an `.aries.yaml` or neither, through the project
  directory, a subdirectory and a linked worktree, and applies Claude
  Code's documented reading of the result (§2), a timeout included.
  Each failure the command itself catches must be refused with no
  `onFailure` at all; the file tools go through the fallback too.
  `TestHookFails` and `TestHookOutsideRepository` (`internal/guard`)
  and `TestGuardHookFailsClosedInAriesProject` (`internal/cli`) cover
  the guard's own failures.

**As built (the git identity, 7 December 2026; ar-f6n4cnqf).** An
agent's git identity is the session's: its environment sets the author
(`GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL`), for attribution and the CLA,
and the committer and the signature are the harness's. A session that
overrode the committer while the harness signed made GitHub show its
commit Unverified (`unknown_key`). This adds to §3's built-in denies,
which hold with or without a policy file, whatever it says; each
denial is rule `builtin`, with one fix that names the rule ("the git
identity is the session's: …"):

- **`git -c`** and `--config-env`, in every spelling the `config:` rule
  reads (`-c KEY=…`, `-cKEY=…`, `--config-env=KEY=…`, keys compared
  without case), of `user.*`, `author.*`, `committer.*`, `gpg.*`,
  `commit.gpgsign`, `include*` and `alias.*`. `author.*` and
  `committer.*` (git 2.22) set the same names and emails as `user.*`; an
  include (`include.path`, `includeIf.*`) can set any of them from a
  file; and an alias can run a commit with a committer's variable or
  `--author` (`alias.ci='!GIT_COMMITTER_NAME=… git commit'`). The
  starting file's own deny 5 (`alias.*` with `-c`) still refuses `git
  -c alias.…` first there; built in, the rule now holds without it. A
  pattern that ends in `*` and has no other wildcard now also matches
  by prefix, so `include*` holds `includeIf.gitdir:/x/.path`, which
  `path.Match`'s `*` does not cross; a policy file's `config:` reads
  its patterns the same way.
- **`git config`** that writes one of those keys, in any scope or file:
  a set (`git config KEY VALUE`, the verb `set`), `--unset`,
  `--unset-all`, `--add`, `--replace-all` and the verb `unset`, and a
  section renamed or removed, to or from one that holds them (`user`,
  `gpg`, `commit`); and `--edit` (`-e`, the verb `edit`) whatever it
  names, since what the editor writes is not known. Its long options
  are read as git reads them, abbreviations included (`--rename-sec`,
  `--unset-a`, `--edi`, `--glob`), and `--no-X` of an X that changes
  nothing (`--no-show-names`); an abbreviation of several is taken as
  the one that writes the most, which git refuses anyway, and a long
  option it does not know makes the command uncertain, since it could
  write. Its short options are read letter by letter in a cluster:
  `e` edits (`git config -ze`), `l` reads, and `f` or `t` takes a value,
  the rest of the cluster or, as its last letter, the next word (`-t
  bool`). Reads are not denied: a key alone, `--get` and its kin,
  `--list`, the verbs `get` and `list`. An unknown word where a key or a
  value could be (`git config $KEY x`, `git config --global $KEY`,
  arguments `xargs` adds) is denied as uncertain. This rule is built in
  alone; a file's `config:` stays `git -c`'s.
- **Variables:** `GIT_COMMITTER_NAME`, `GIT_COMMITTER_EMAIL` and
  `GIT_COMMITTER_DATE`, and those that carry git configuration past the
  `-c` rule, `GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_COUNT`,
  `GIT_CONFIG_KEY_n` and `GIT_CONFIG_VALUE_n`, or name another file to
  read it from, `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM` and
  `GIT_CONFIG`, set in front of a command, as a command of their own,
  through `env`, by `export`,
  `declare`, `typeset`, `readonly`, `local`, `read`, `printf -v`,
  `mapfile` and the like, or named by a `for` loop. A `printf` whose
  first word is not known (`printf $OPT GIT_COMMITTER_NAME x`) may be
  `printf -v`, and is denied as uncertain (ar-hbfu5yrb). A file's `env:`
  cannot allow them. `GIT_AUTHOR_NAME` and `GIT_AUTHOR_EMAIL` are not
  denied here: the session sets them, and one set in front of a command
  is left to the policy's `env:` and Claude Code's rules, as before.
- **`git commit`** with `--author`, `--gpg-sign` or `--no-gpg-sign`, also
  as `--flag=value` and abbreviated (`--auth`, `--no-gpg`), and with
  `-S`, `--gpg-sign`'s short form, alone, with its key (`-SKEY`) or
  after other letters in a cluster (`-aS`), but not as a value (`-mS`,
  `-m -S`): ar-gthsd7hs added it once a cluster was read only up to its
  first letter that takes a value. The values of
  commit's options that take one apart from it (`-m`, `-F`, `-C`,
  `--fixup` and the like, abbreviated or not, or a cluster whose last
  letter is one, `-am`) are skipped, so that a message, written out or
  from `"$(cat <<'EOF' … )"`, is read neither as a flag nor as an
  unknown word that could be one. A value the shell could split into
  several words is not skipped, since its fields could hold `--author`
  (`-m $(cat f)` where the file holds `x --author=…`, `-m
  {y,"--author=…"}`, `-m msg*` beside a file of that name, `-m $M`,
  `-m "$@"`): it is read as any other argument, unknown, and the
  command is uncertain. The parser marks such a word (`Word.Split`): an
  unquoted expansion or backquote, a glob, a brace list, and in double
  quotes `"$@"`, an array's `[@]` and an indirect `${!x}` (whose `x`
  could be `@` or `arr[@]`). A bracket or a brace list is found by the
  parser's own reading of the word's quotes, an unquoted `[` or `{` and
  an unquoted `]` or `}` after it, so that quoting between them does
  not hide one: `{y,"--author=…"}`, `{x$'\'',"--author=…"}`, `{"x$(:
  '"')","--author=…"}`, and a bracket whose dash is quoted or escaped
  (`["-"]-author=…`, `[\-]-author=…`, `[$'-']-author=…`, beside a file
  of that name; `git config ["u"]ser.name`) were read as one known
  word, or as unknown but one word, and git took each as `--author` or
  `user.name`. A quoted `]` or `}` closes nothing (`[a"]"` stays a
  word), and find's `{}` alone is no brace list. A nameref to an
  array's `[@]` (`declare -n r='arr[@]'; git commit -m "$r"`, with
  `local -n` or `typeset -n` too) makes a quoted `"$r"` several words,
  and git took the second as `--author`. The maintainer chose the
  narrow answer: in a script that holds `declare`, `typeset` or `local`
  with `n` among a flag word's letters (`-n`, `-rn`, `+n`), or with an
  unknown word that could be a flag, or that expands `${!…}` anywhere,
  every parameter expanded in double quotes splits, wherever it stands
  in the script; elsewhere `git commit -m "$MSG"` is one word, and
  allowed. A command substitution in double quotes is one word in
  either. A nameref made inside `{ }`, `( )`, or an `if`, `while` or
  `for` body counts too: the parser reads every command, wherever it is
  nested. One made where the parser does not read, in a function's
  body (`f() { local -n r=$1; git commit -m "$r"; }`) or through
  `eval`, is the case of any command the guard cannot read (§5 and G1's
  As built): the built-in rules alone decide nothing of it, and a
  policy file asks in a Desktop session and denies in a headless run.
- **How `flags:` reads an argument** (`option`), for every rule with
  flags, a file's and the built-in push rules alike: a long flag
  matches as written, as `--flag=value`, and by any abbreviation of one
  letter or more after the dashes, as git's option parser and
  `getopt_long` take one (`git push --mirr`, `--delet`, `--forc`;
  `sed --in-pl`), an ambiguous one, which the program refuses, matching
  each flag it could be. For a program known to take no option after
  `--` (`endsAtDashDash`, git alone), the reading stops there:
  `git commit -m x -- --author` names a pathspec and `git push origin --
  --delete` a refspec, and neither is denied (ar-gthsd7hs), while a `--`
  that is an option's value is skipped as one first (`git commit -m --
  --author=x` is denied), an unknown word before it still makes the
  command uncertain, and a push's `+refspec` after it still forces. The
  maintainer chose the list over every program: a program that read
  options past `--` would pass a rule there, so any other program's
  arguments are read to the end, a denial too many where it honors `--`
  too (`sed -n -- -i x`). A short flag matches inside a cluster only
  before the first letter that takes a value, where the program knows
  those letters (git commit's, above): `-nm MSG` holds `-n`, and in
  `-mn` the `n` is `-m`'s message. Before this, an abbreviation passed
  every `flags:` rule, and with this change's skipping of values a
  cluster such as `-nm` passed a rule on `-n`. An option written out
  that is itself a prefix of a rule's flag is denied as its
  abbreviation: a rule on `git fetch --prune-tags` denies `--prune`
  too, so a policy lists both, or the shorter alone. A letter whose
  value is optional, where the program knows those letters
  (`flagOptional`: git commit's `-u` and `-S`), also ends a cluster,
  taking the rest of it as its value and never the next word: `-uno -m
  x` does not hold `-n`, while `-nu` does. Before ar-5fm3nf6a, `-uno`
  was read as holding `-n`, a denial too many.
- **The coarse copy** holds `git -c KEY` for each key (`Bash(git -c
  user.*)`, `Bash(git * -c user.*)`, …) and `git commit`'s flags
  (`Bash(git commit --author*)`, `Bash(git commit * --author*)`, …).
  These also deny a commit whose command text holds ` --author`,
  ` --gpg-sign`, ` --no-gpg-sign` or ` -S` anywhere, a message in a here-document
  (`-F - <<'EOF'`) included: write such a message to a real file and
  commit with `-F FILE`. The `git * -c KEY` rules likewise deny the rare
  command whose own `-c` is followed by such a word (`git grep -c
  include`, `git log -c user.go`), which is accepted. `git config` has
  no copy, since a prefix rule cannot tell its writes from its reads,
  nor do the variables, since Claude Code reads a deny rule past a
  leading `VAR=value`. A key in mixed case (`commit.gpgSign`),
  `--config-env` and an abbreviated flag (`--auth`) pass the copy; the
  guard is the exact check. The `alias.*` rules were already in the
  copy from the starting file's deny 5 and now come with the built-in
  ones, so this repository's `.claude/settings.json` gains only the
  others, by `aries setup claude-code --write`.
- **Beyond its reach:** with the built-in rules alone, any command the
  guard cannot read, a function's body or `eval` (`eval 'declare -n
  r=arr'; git commit -m "$r"`, `eval 'git commit --author=…'`): they
  decide nothing of it, and only a policy file's unreadable answer
  holds; a configuration file written some other way (the
  Edit tool, a redirection into `.git/config` or `~/.gitconfig`) or read
  from somewhere else through a variable the guard leaves alone (`HOME`,
  `XDG_CONFIG_HOME`, `GIT_DIR`); `EMAIL`, which git takes as the
  committer's email when `user.email` is not set, left open because
  the session sets `user.email` and the name is used well beyond git;
  the author a commit takes from one already in history: `git commit
  -C`, `-c`, `--reuse-message` and `--reedit-message` (`git commit -C
  HEAD~1` took that commit's author, a maintainer's among them), as do
  `--amend` of another's commit, `cherry-pick`, `rebase` and `am`, so
  denying the first four alone would close one way of several; the
  maintainer chose to document them rather than deny them (ar-gthsd7hs).
  The committer and the signature stay the session's; git's other
  commands that sign (`git tag -s`, `git merge -S`, `git commit-tree
  -S`); configuration keys that run a program, which could run any of
  the above where the guard does not see it (`git -c
  core.editor='git config user.name x #' commit --amend`; also
  `sequence.editor`, `core.pager` and `pager.*`, `core.sshCommand`,
  `core.hooksPath`, `core.fsmonitor`, `diff.external`, `*.textconv`,
  `filter.*` and `credential.helper`); and what was set before the
  session.
- **Forms that set nothing** are not denied (ar-gthsd7hs): `declare`,
  `typeset` or `local` with `-p` among its leading options prints and
  sets nothing, even `NAME=VALUE` (`declare -p GIT_COMMITTER_NAME`);
  `export -n NAME` takes the export away (`export -n NAME=VALUE` is
  still denied, since it sets a value); and printf sets only the
  variable its own `-v` names, before its format (`printf -- -v NAME`
  and `printf FMT -v NAME` print `-v`). `readonly -p NAME=VALUE` sets
  its value, and is denied as before. An unknown word among the
  options says neither, and the names are checked.
- **Tests.** `TestDecideDeniesIdentityOverride` holds each spelling,
  bare, through wrappers and in compound commands, with the built-in
  rules alone and with the starting file; `TestDecideIdentityUnsure`
  the unknown words; `TestDecideIdentityAllows` the reads, other keys
  and messages that only mention an override; `TestDecideFlagSpellings`
  the clusters and abbreviations of a file's rule and of the push
  rules; `TestParseSplit` which words the parser marks as splitting,
  and `TestParseNamerefSplits` which scripts make every quoted
  parameter split;
  and `TestCoarseIdentity` the copy, matched as Claude Code matches a
  deny rule.

**As built (setup says when there is no policy file, 7 December 2026;
ar-33xu4gns).** The maintainer kept decision 4: the built-in denies stay
as they are, and the policy file is the control, so the gap of a
repository with no `.aries/guard.yaml` (the guard decides nothing of a
command it cannot read, and Claude Code's own rules decide it, so `eval
'gh pr merge 1'` passes the built-in rules) is closed by making the file
the normal state, not by denying more.

- **The finding.** `aries setup claude-code` (also `--all`), with or
  without `--write`, and with `--check`, prints on stderr, once, `aries:
  warning:` and a line saying that the guard then runs on its built-in
  denies alone and makes no decision on a command it cannot read, and a
  `fix:` line: add `.aries/guard.yaml` to the default branch (§4 has a
  starting file), check it with `aries guard --check`, and merge it,
  since sessions read the default branch's copy, taken at their start.
  It is `agentsetup.GuardPolicyState` and `PolicyState.Finding`, said by
  `cmdSetup` (`internal/cli/setup.go`). It reads the person's checkout,
  as setup does for the coarse copy of the policy, not the default
  branch: a file that is in the checkout and not yet merged silences it,
  and the fix says to merge it.
- **Not a failure.** `--check` keeps its exit status: 0 when every part
  is in place, whether or not the file is there, and the failure it had
  before when a part is missing, with the warning ahead of it. A CI that
  runs `--check` keeps passing; one that wants the file runs `test -f
  .aries/guard.yaml`. The warning is on stderr, so `--json`'s one
  document is unchanged.
- **Where it is not said.** For a harness without the guard (Claude Code
  alone has it), for `--global` (the policy is a project's) and for
  `--remove`. A file that is there says nothing, whether or not it
  loads: `guardDeny` refuses one that does not, as before, and one that
  cannot be read, a directory for one, is refused with its error, which
  names what to correct.
- **`--write` does not write the starting file.** A policy decides what
  every unattended run and Desktop session may run, so it is a pull
  request for the maintainer's review (§13); setup edits settings files
  and writes nothing that is a repository's rule.
- **`prime --hook`** adds no line for it: prime's budget is held.

Tests: `TestGuardPolicyState` and `TestPolicyFinding`
(`internal/agentsetup`: present, empty, absent, `.aries` without the
file, unreadable) and `TestSetupWarnsWithoutGuardPolicy` and
`TestSetupCheckReportsMissingGuardPolicy` (`internal/cli`: each of
print, write, `--all`, `--json`, `--check`, another harness, `--global`,
`--remove`, a policy that is there, and one that cannot be read).

**As built (file arguments, 7 December 2026; ar-uj6dllra).** The guard
checked the paths a call writes only in redirections and the file
tools, so `cp x SNAPSHOT/s.yaml`, `mv`, `rm`, `dd of=`, `install` and
the like could change or remove the session's snapshot, the policy
file or a path a `path:` rule denies without a decision (the second
gap the hook-fails-closed note above left). Of the two answers the
issue named, a list of the programs that change files, with which of
their arguments they change, and a denial of any argument that names a
protected path whatever the program, as the `.git` rule of `gh api`
does, this takes the first (`internal/guard/files.go`). The second
would deny every read of a protected path: `cat .aries/guard.yaml`,
`diff .aries/guard.yaml SNAPSHOT/s.yaml`, `grep -n deny
.claude/settings.json`, `sed -n 1,20p .aries/guard.yaml`, `git diff
.mcp.json`, `cp .aries/guard.yaml /tmp/x`, all of which an agent runs
to see what the policy says, and it would still miss a directory that
holds a protected path (`rm -rf .claude`, `mv internal x`), whose
argument names none. The `.git` rule can be broad because it only
withholds `gh api`'s allow; this one denies. The cost of the first is
the programs it does not list (below).

- **The programs** and the arguments read as changed, with GNU
  coreutils' and sed's options (values apart or attached, long options
  abbreviated as `getopt_long` takes them, `--` ending them): `cp`,
  `mv`, `install` and `ln`, the destination, each source's name under
  it, and `-t DIR` (`--target-directory`), with the sources too where
  `mv` removes them and `ln`, `cp -l` and `cp -s` link them, and a
  relative symbolic link's source read from the destination and from
  its directory, since the link resolves from there; `install -d`
  every operand; `rm`, `rmdir`, `unlink` and `shred` every operand;
  `touch`, `truncate` and `tee` every operand (`-r FILE` is a read);
  `chmod`, `chown` and `chgrp` every operand past the mode or owner,
  unless `--reference` (chmod's mode may look like an option, `-w`: a
  word with a letter other than `c`, `f`, `v` or `R` is the mode);
  `dd`'s `of=`; `sed` with `-i` (`-i.bak`, `--in-place=…`, in a
  cluster, `-ni`) or BSD's `-I` (`-I.bak`) every operand past the
  script, or every one with `-e` or `-f`; and `find`, past its options
  `-H`, `-L`, `-P`, `-D LIST` and `-OLEVEL`, its starting points with
  `-delete` (`.` without one) and the file of `-fprint`, `-fprint0`,
  `-fprintf` and `-fls`. `tee` was already read, as a write. The program is matched
  by its last element (`/bin/rm`), and read wherever the guard reads a
  command: through wrappers, `sh -c`, `xargs` and `find -exec`. A
  command `-execdir` or `-okdir` runs is read as after a `cd`, since it
  runs in each file's directory, and a word holding `{}` (`{}.bak`),
  where GNU find puts the file's name, is not known.
- **sed's scripts.** The starting file allows `sed -n`, and a sed
  script can write a file or run a command whatever its options: `w
  FILE`, `W FILE`, `e COMMAND`, and `s///` with the `w FILE` or `e`
  flag. So every sed command's script is read (`sedWrites`), with or
  without `-i`: each command after its addresses (a line, `$`, `first~step`, a
  regular expression in `/…/` or `\c…c` with its `I` and `M`, a
  range, `!`), skipping a regular expression and a replacement up to
  their unescaped delimiter, a label (`:`, `b`, `t`, `T`) and `v` up to
  `;` or a newline, and the text of `a`, `i` and `c` and the file `r`
  and `R` read up to the end of the line. A `w`, `W` or `e` command, an
  `s` flag other than `g`, `p`, `i`, `I`, `m`, `M` and a number, and
  anything it does not read as one of sed's commands make the command
  unreadable (asked in a Desktop session, denied in a headless run,
  with a policy file); so does a script read from a file (`-f`,
  `--file`), and a word sed is given that is not known, which could be
  `-i` or a script. The cost, accepted, is a false unreadable on a
  script it misreads, or one that writes only to `/dev/stdout`. A
  script under `--sandbox`, where GNU sed refuses `w`, `e` and `r`, is
  not read.
- **What is denied**: writing (`cp`'s destination, `touch`, `tee`, `dd`,
  `install`, `sed -i`), removing, moving, linking, or changing the mode
  or owner of a path the snapshot rule, the policy file's built-in rule
  or a `path:` rule denies, each named in the denial ("removing a file
  that matches `.mcp.json`"). Removing, moving, linking and changing the
  mode or owner (with or without `-R`) also deny a directory that holds
  such a path ("removing a directory that holds `.aries/guard.yaml`"):
  a parent of the snapshot directory or of a protected file, the
  repository's top or one above it, or a leading part of a path rule
  anchored at the top (`.claude` of `.claude/**`, `internal/release` of
  `internal/release/keys.go`), up to its first wildcard. A rule with no
  `/` (`.mcp.json`), which matches under any directory, is held to the
  path itself alone; a directory that holds such a file is not denied
  for it, or every `rm -rf build` would be. A rule that starts with a
  wildcard (`**/secrets/*`), which could match under any directory, is
  held by the top and the directories above it alone, for the same
  reason: `rm -rf internal` is not denied for it. A recursive copy, a
  move or a symbolic link whose tree lands on such a directory is
  denied too (`cp -r x/.aries .`, `cp -r x/. .`, `cp -rT x .claude`,
  `ln -s x/.aries .`), and so is one whose destination becomes that
  tree: `mv evil .aries`, `cp -r evil .aries` or `ln -s evil .aries`
  with no `.aries` yet, which would make `evil/guard.yaml` the policy.
  A destination is read by its name, as a directory that holds a
  protected path, except that one which exists and holds files is not:
  the tree lands under it (`mv x internal`, `cp -r foo .`), which its
  name and the source's are read for. With `-T` it is read by its name
  alone. This is one stat of the destination: emptying a directory
  that holds a protected path in the same command takes a removal the
  guard denies. Such a
  denial's fix starts "name the other files in it instead". `find`'s
  starting points with `-delete` are read as removed whole, since the
  guard does not read which files its tests select: `find . -name
  '*.tmp' -delete` from the top is denied with the built-in rules alone
  (the starting file's deny 6 denies `-delete` anyway), and `find build
  -name '*.tmp' -delete` is not.
- **What is not known**: an argument of one of these programs that is
  not known (`rm $F`, a glob, `cp $OPTS x y`, whose word could be
  `-t DIR`), arguments `xargs` adds, `find -exec`'s `{}`, and a
  relative path after a `cd` make the command unreadable, as a
  redirection's target already did: with a policy file, asked in a
  Desktop session and denied in a headless run; with the built-in
  rules alone, no decision. A denial in the same command wins (`xargs
  cp -t SNAPSHOT`). This turns `rm *.tmp` and `cd x && touch y` from no
  decision into an ask where a policy file is in force; those commands
  were not allowed before either, and a headless run's own rules did
  not allow them.
- **Allowed** is as for a redirection: a command whose changed files
  are all inside the repository, outside `.git`, and that an allow rule
  matches. A change outside the repository (`cp x /tmp/y`) leaves the
  command undecided. Of these programs the starting file allows `sed
  -n` alone, and of what it allowed only a `sed -n` script that may
  write or run a command (above) changes, to unreadable. Its deny 7
  names BSD's `-I` beside `-i` and `--in-place` (the maintainer's
  decision), so `sed -n -I.bak s/a/b/ x.go` is denied there as `sed -n
  -i.bak` is, the attached suffix read as `option` reads a cluster; its
  coarse copy gains `Bash(sed -I*)` and `Bash(sed * -I*)`, which
  `TestGuardSettingsInStep` holds this repository's
  `.claude/settings.json` to.
- **Beyond its reach**: other programs that change files (`git
  checkout`, `git rm`, `git mv`, `rsync`, `tar -x`, `unzip`, `patch`,
  `curl -o`, `wget -O`, `gofmt -w`, `perl -i`, `go run`, an
  interpreter), the same programs under other names (Homebrew's
  `gcp`, `gmv` and `grm`, `busybox rm`), `git rm`, `git checkout --
  PATH` and `git -C DIR rm` where a policy allows `run: git` (git's
  commands that change files are left to an issue of their own; built
  since: As built: git's paths, below), a
  path spelled in another case on a file system that ignores case (`rm
  .MCP.json` on macOS), BSD options that GNU's do not have, an option the
  guard does not know to take a value (which can make it read the
  value as a file, a denial too many, or a file as the value, the same
  file then read as the next operand), and a link made in an earlier
  command, which `resolve` follows only once it exists. `git` changes
  only the repository, whose changes reach the default branch by
  review; the snapshot is outside it.
- **The coarse copy** and `aries setup`'s rules are unchanged: Claude
  Code's `Edit(path)` rules match the file tools alone, and a prefix
  rule cannot tell which argument of `cp` is its destination.
- **Tests.** `TestDecideFileArguments` holds each program, its option
  spellings, the directories that hold a protected path, a destination
  a tree becomes, sed's scripts, find's leading options and
  `-execdir`, a rule that starts with a wildcard, wrappers,
  `sh -c`, `xargs`, `find -exec`, and `cd` before an absolute and a
  relative path, with the built-in rules and the starting file, and the
  reads and writes elsewhere that stay as they were;
  `TestDecideFileArgumentsReason` the verbs a denial names; and
  `TestHookOutsideRepository` a Desktop session's snapshot and a
  headless run's policy by `cp`, `rm` and `mv` after a `cd`.

**As built (more writers, 17 December 2026; ar-nt5m5f2e).** The review
of ar-mglq7eid found that a user's setting that allows `Bash(rsync *)`
let `rsync x ~/.ssh/authorized_keys` or `sort -o ~/.popt` through: the
guard did not read those programs' write targets, so no path rule
applied. It now reads them (`internal/guard/writers.go`), and every
path rule applies to them as to `cp`'s (the built-in `~/.ssh`, popt and
git rules, and the policy's `path:` rules). The commands whose targets
are read, besides the programs above:

- `rsync`: its last operand when it is local (not `host:`, `host::` or
  `rsync://`), and each source's name under it, as `cp`'s; a source
  whose contents it copies (`src/`, `.`, `host:`, a word not known, or
  any with `-R`) puts names not known there, so the destination is
  read as a directory that receives them (below). Also `--backup-dir`,
  `--partial-dir` and `--temp-dir` (`-T`), read from the destination
  when relative; `--log-file`; and
  `--write-batch` and `--only-write-batch`, the file and its `.sh`.
  A remote destination writes nothing here.
- `sort -o FILE` (`--output`).
- `curl -o FILE` (`--output`), read from `--output-dir`, which is
  itself written; with `-O` (`--remote-name`, `--remote-name-all`),
  each URL's last element, without a query, for each name a brace list
  makes (`{a,b}`); and `-D`, `-c`, `--trace`, `--trace-ascii`,
  `--stderr`, `--libcurl`, `--etag-save`, `--hsts` and `--alt-svc`.
- `wget -O FILE` (`--output-document`); with none, each URL's last
  element under `-P DIR` (`--directory-prefix`), itself written, or the
  working directory; and `-o`, `-a`, `--save-cookies`,
  `--rejected-log` and `--hsts-file`.
- `perl -i` (`-pi`, `-i.bak`): its operands after the script, which is
  `-e`'s or `-E`'s or else the first operand, each switch cluster read
  as perl reads it.
- `patch`: its file operand, read from `-d DIR`, and `-o` and `-r`.
- `split`: its prefix, the second operand.
- `tar` with `-x` (`--extract`, `--get`, or an old-style `xf`): each
  `-C DIR` (`--directory`), which receives names not known, as an
  rsync destination does.
- `unzip -d DIR`, as `tar -C`, unless it lists, tests or prints
  (`-l`, `-t`, `-p`, `-c`, `-v`, `-z`, `-Z`).

A directory that receives names not known before the command runs is
denied, even when it holds files already: where a path rule would deny
a name in it (`~/.ssh`, `/etc/popt.d`, a policy's `.claude/**`); below
the repository's top, where it holds a path a rule names by its
leading words (`.aries`, which holds `.aries/guard.yaml`); where it is
a home, which holds `~/.ssh` and `~/.popt` (`-C ~`, `-d /home/alice`,
`/`); and where it holds `/etc/popt` (`/etc`). The top itself keeps
its decision (the maintainer's decision, 17 Dec 2026): `tar -xf a.tar
-C .`, `unzip -d .` and `rsync -a x/ .` there, though the top holds
`.git`, are read as writing inside the repository, as `tar -xzf x.tgz`
with no `-C` is.

Options are read as each program reads them. sort, wget, patch, split
and tar take a long option abbreviated, as `getopt_long` does, only to
a prefix that names one option alone, their options that take no value
among them (`--out` is sort's `--output`; `--s` is none). rsync's popt
and curl take none abbreviated, so `--partial` is never
`--partial-dir` and `--netrc` never `--netrc-file`, and neither takes
the next word.

A value of `-` (standard output) is no file. A target not known before
the command runs (`curl -o "$OUT"`, `tar -C "$TMPDIR"`, `perl -pi -e …
$(git ls-files)`, rsync's `./"$D"`) is unreadable, as `cp`'s is (the
maintainer's decision, 17 Dec 2026); an operand not known that is no
target (a URL, a source, an archive) leaves the targets read and the
decision as it was. An option
whose name is not known (`-"$X"`) may name a target, and is unreadable.
Words `xargs` appends are unreadable where they may be targets (rsync,
`curl -O`, `wget` with no `-O`, `perl -i`, `patch`, `split` with no
prefix).

- **Read first.** rsync, sort and tar are among the secret rule's
  readers (§14), so a word naming `~/.ssh`, or a home they read whole,
  is denied as a read before its write is checked, as `cp`'s is.
- **Beyond its reach:** an archive or a source's contents unpacked into
  the repository's top, which may write `.git/hooks` or a policy's
  `.claude/settings.json` (`tar -xf a.tar -C .`); `patch` with no file
  operand writes the files its diff names (`patch -p1 < x.diff`),
  which the guard does not read; `tar -x` with no `-C` and `unzip`
  with no `-d` write into the working directory; `wget -r` and `-m`
  write a tree, `wget -x` (with `-nH` or not) a path made from the URL,
  and `wget -i LIST -P DIR` the names of URLs read from a file; curl
  names its output from the URL with `#N` in `-o` (`-o '#1.txt'`) and
  with `--expand-output`; `curl -J` takes its name from the server;
  `curl -K` and `wget -e` or a configuration file
  (`~/.curlrc`, `~/.wgetrc`) can set a target; the options of
  `tar --to-command`, `split --filter` and `perl`'s script run programs
  the guard does not read; and a word not known that is an option
  (`curl $OPTS`, with `-o ~/.popt` set earlier).
- **Tests.** `TestDecideWriterTargets` holds a write to `~/.ssh` and
  to popt's files through each, denied by the path rule under the
  built-in rules, the starting file and a policy that allows each
  program, in both modes; those the read rule denies first; the
  policy's `.claude/**` through `tar -C`, `sort -o`, `curl -o`, `rsync`
  and `unzip -d`, `.aries` as a directory that receives names, and
  `.git/config` past a flag that begins as an option that takes a
  value (`rsync --partial`, `curl --netrc`); and ordinary uses (rsync
  into the repository, `sort -o out.txt`, `tar -C build/`, and an
  extract into the top) allowed where a policy allows them and with no
  decision otherwise.
  `TestWriterTargets` holds each program's targets and the words xargs
  appends.

**As built (Cursor, 10 December 2026).** `aries guard --hook=cursor`
reads Cursor's hook payloads and prints Cursor's permission JSON. The
same policy decides. Where this departs from §9, which had not read
Cursor's hooks:

- **Events.** `beforeShellExecution` is Bash (`command`, `cwd`).
  `preToolUse` maps `Shell` to Bash and `Write`, `Delete`, `Edit`,
  `StrReplace` and `MultiEdit` to the file tools (`tool_input` as an
  object or a JSON string; `path`, `file_path` or `target_file`).
  `beforeReadFile` is a read. The policy denies a read of `~/.ssh` or
  `/proc/*/environ` (the session key, below) and leaves every other
  read undecided. Any other
  event, an MCP tool included, is no decision. The setup writer renders
  the shell hook and a `preToolUse` hook matched to `Write|Delete`,
  beside `sessionStart`. `aries setup cursor` does not install that
  pair, and `.cursor/hooks.json` does not carry it, while
  `CursorGuardHooksEnabled` is false.
- **Answers.** Deny, ask and allow are `permission` with that value.
  The reason goes to the agent whole (`agent_message`); the person gets
  the one-line note, or the reason's first line (`user_message`). A
  no-decision is `{"continue":true}` with no `permission`. Whether a
  current Cursor build treats that object as no decision, or as a
  schema error that blocks the call, is open. Printing nothing would be
  a failure under `failClosed`, and `permission: "allow"` would approve
  a command the policy did not allow. `ask` is enforced on
  `beforeShellExecution`. Cursor's reference says `preToolUse` accepts
  `ask` and does not enforce it; the file hook does not ask, because a
  path is denied or left undecided.
- **Failing closed.** The hook sets `failClosed`, so a crash, a timeout,
  a non-zero exit or no output blocks. The command keeps aries's output
  only when it exits 0 and the output is one JSON object; otherwise the
  fallback runs. In a repository with `.aries/guard.yaml` or
  `.aries.yaml` (Cursor's project directory, Claude's alias of it, the
  repository's top, or its main worktree's) that fallback denies. In
  one with neither, it prints a line and no permission, so Cursor's own
  rules still decide. Once the hooks are installed, `--write` refuses
  when the `aries` it would write cannot run `guard --hook=cursor`. It
  does not probe while they are not installed.
- **Not installed on the cloud image.** The image pinned v0.10.0
  (`version=` in `scripts/cloud-agent-install.sh`). That client accepts
  `prime --hook=cursor` and rejects `guard --hook=cursor`: `--hook` is a
  boolean there, the value `cursor` is a parse error, and the command
  exits 2. The hook command's fallback then denies every call in a
  repository with `.aries.yaml`. `sessionStart` stays in
  `.cursor/hooks.json`. The image now pins v0.11.0, which accepts the
  flag; the guard hooks are turned on in a change of their own
  (ar-n3c6rrf4): set `CursorGuardHooksEnabled` and update
  `.cursor/hooks.json` to what setup writes.
  `TestCursorFilesMatchSetup` holds the file to that output.
- **The snapshot.** `prime --hook=cursor` takes the Desktop snapshot, as
  Claude Code's hook does. A cloud agent does not run `sessionStart`, so
  `guard --hook=cursor` takes the snapshot itself when the session has
  none, once, from `origin` of the default branch, never from the
  worktree. Later calls in that session read the file. A headless run
  still uses `ARIES_GUARD_POLICY` and does not take one.
- **Not built.** Cursor's coarse deny list (`permissions.deny` in a
  per-run `cli-config.json`, harnesses.md §2) and Codex's and Gemini's
  guards. `preToolUse`'s `ask` is not a prompt. A response Cursor's
  schema rejects is a denial of that call, which is the safe side.
- **Tests.** `TestHookCursor` and `TestHookCursorFails` hold the
  payloads and the fail-closed answers. `TestHookCursorSessionKey`
  holds the session-key denies on this path while
  `CursorGuardHooksEnabled` stays false. `TestCursorGuardHookFailsClosed`
  runs the hook command the writer renders.
  `TestSetupCursorOmitsGuardHooks` holds setup to
  `CursorGuardHooksEnabled` and the writer to the guard hooks.
  `TestCursorGuardSnapshot` holds the snapshot to origin's file.

**As built (Gemini CLI, 10 December 2026; ar-ye5ybwis).** `aries guard
--hook=gemini` reads Gemini CLI's `BeforeTool` payloads (hooks
reference, updated 9 December 2026; Gemini CLI 0.73.0) and answers in
Gemini's shape. The same policy decides. Where this departs from §9:

- **Tools.** `run_shell_command` is Bash (`command`), judged from its
  `dir_path`, the directory Gemini runs it in. `write_file` is Write
  and `replace` is Edit (`file_path`). A relative `dir_path` or
  `file_path` is joined to the project's directory
  (`GEMINI_PROJECT_DIR`, as Gemini's `path.resolve(targetDir, …)`), or
  to `cwd` when the hook has none; without `dir_path` the command is
  judged from `cwd`, so `rm ../.mcp.json` with `dir_path: internal`
  is the top's `.mcp.json`. Any other tool, the MCP tools `mcp_aries_*` included, and
  any event but `BeforeTool`, is no decision. The writer's matcher,
  `run_shell_command|write_file|replace`, keeps the others from
  running the hook at all.
- **Deny only.** A denial is `{"decision":"deny","reason":…}` with the
  rule and the fix. An allow prints nothing, so Gemini's approval mode
  decides the call. Gemini has no ask a hook can return, so a Desktop
  session's ask for a command the guard cannot read (rule
  `unreadable`) is a denial, with the same fix and the refusal's last
  line: under `--approval-mode=yolo` it would run unasked. Any other ask
  prints nothing. A line for the
  person, when the policy was not applied, is `systemMessage`. Without
  a snapshot, or with input that cannot be read, the answers are
  Claude Code's: a repository that uses the guard denies a shell
  command with `aries setup gemini --write` in the fix, and a headless
  run (`ARIES_GUARD_POLICY`) denies every call.
- **A guardrail.** Gemini runs the call on any exit but 0 and 2, and on
  a timeout. The hook command keeps aries's output only when it exits 0
  with nothing or one JSON object; otherwise the fallback denies in a
  repository with `.aries/guard.yaml` or `.aries.yaml`
  (`GEMINI_PROJECT_DIR`, `CLAUDE_PROJECT_DIR`, the repository's top or
  its main worktree's) and prints a `systemMessage` elsewhere. It always
  exits 0, so exit 2 is never a denial without a fix. A timeout (5000
  ms) runs the call. Gemini CLI 0.73.0 spawns the command as `bash -c`
  on Linux and macOS, never `$SHELL` (`hookRunner.ts`,
  `getShellConfiguration`), so the POSIX wrapper parses there, and
  `TestGeminiGuardHookFailsClosed` runs it under bash. On Windows it
  spawns PowerShell: the wrapper fails to parse and exits 1, a warning,
  and the call runs. The guard does not decide on Windows. The literal
  `$GEMINI_PROJECT_DIR` and `$CLAUDE_PROJECT_DIR` that Gemini
  substitutes in the command text do not match the wrapper's
  `${…:-.}` forms, which read the environment.
- **The snapshot.** `prime --hook=gemini` takes it at SessionStart.
  Whether SessionStart fires under `gemini -p` is not documented, so
  `guard --hook=gemini` takes it, once, from `origin`, when the session
  has none, as Cursor's does.
- **Not installed.** `aries setup gemini` writes SessionStart only while
  `GeminiGuardHooksEnabled` is false, for Cursor's reason: v0.10.0
  rejects `--hook=gemini` with exit 2, which the fallback turns into a
  denial of every call in a repository with `.aries.yaml`. It is set
  with the pin bump; `--write` then probes `guard --hook=gemini`. (31
  Dec 2026: the pin moved to v0.11.0, which takes the flag, and the
  constant stays false until a change of its own sets it, ar-n3c6rrf4,
  as Cursor's does.)
- **Tests.** `TestHookGemini`, `TestHookGeminiFails`,
  `TestHookGeminiDirPath` and `TestHookGeminiDeniesUnreadable` hold the
  payloads and answers. `TestGeminiGuardHookFailsClosed` runs the hook
  command the writer renders. `TestSetupGeminiOmitsGuardHook` holds
  setup to `GeminiGuardHooksEnabled`. `TestGuardHookGemini` and
  `TestGeminiGuardSnapshot` hold the command and the snapshot.

**As built (the session key, 10 December 2026; ar-tvzb6ek4).**
`ARIES_PRIVATE_KEY` and `AWX_ARIES_KEY_B64` hold the key a cloud
session signs in with. A command that printed either, or that read
`~/.ssh`, would leak it. This adds to §3's built-in denies, which hold
with or without a policy file, whatever the file says. Each denial is
rule `builtin`, with one fix ("the session's key stays in the
environment: …"). Claude Code's hook applies them now. The Cursor
adapter decides through the same policy, so the same commands are
refused there when its hooks run. The coarse copy does not name them:
a prefix rule cannot tell `printenv PATH` from `printenv
ARIES_PRIVATE_KEY`, `set -e` from `set`, or a commit message that
mentions the name from a print of the value, and a hook's allow cannot
loosen a deny rule.

- **Expanding either name.** A word, an assignment or a redirection
  that expands `ARIES_PRIVATE_KEY` or `AWX_ARIES_KEY_B64` is denied,
  whatever the program: `echo $NAME`, `echo "$NAME"`, `echo ${NAME}`,
  `echo -n`, `printf`, `git commit -m "$NAME"`, `FOO=$NAME …`,
  a here-string `<<< "$NAME"`, and an unquoted
  here-document. The value would be an argument or the document's
  text. A presence test (`test -n "$NAME"`) is allowed, as the later
  note says. A single-quoted `$NAME`, and a commit message or a `grep`
  pattern that only mentions the name, expands nothing and stays under
  the ordinary rules.
- **Dumping the environment.** `printenv` and `printenv -0` with no
  name, and `printenv NAME` for either variable. `printenv PATH` and
  `printenv --help` stay under the ordinary rules. A name not known
  before the command runs (`printenv $NAME`) is denied: it cannot be
  ruled out. `env` and `env -0` with no command print the environment;
  `env -i` prints only the assignments on the command, and `env go
  test` runs that command. `set` with no arguments prints every
  variable. `set -e`, `set -euo pipefail`, `set -o pipefail`, `set -x`
  and `set --` set options or positionals. `set $OPTS` is denied,
  because the argument could expand to none. `declare`, `typeset`,
  `export` and `readonly` with no arguments print variables, and so
  does `-p` with no name, with either key variable, or with a name not
  known (`declare -p "$NAME"`). `declare -p PATH`, `export PATH` and
  `declare -f` (functions) stay under the ordinary rules. `local` with
  no arguments does not print; `local -p` does.
- **Reading `~/.ssh` and `/proc/*/environ`.** A program that prints or
  copies a file it is given (`cat`, `head`, `tail`, `less`, `more`,
  `od`, `xxd`, `hexdump`, `strings`, `base64`, the `*sum` tools, `wc`,
  `file`, `stat`, `cp`, `mv`, `ln`, `ls`, `sed`'s input files, `awk`'s
  input files, `grep`'s files, `find`'s starting points, `dd`'s `if=`,
  and the same family) is denied when an argument is under `~/.ssh`
  (`~/.ssh`, `~user/.ssh`, a path with a `/.ssh` segment, or `.ssh`
  itself) or is a process environment (`/proc/self/environ`,
  `/proc/N/environ`, `/proc/*/environ`, `/proc/$$/environ`). `grep`'s
  pattern is not a file, so `grep -n .ssh docs/security-model.md`
  stays allowed. After `cd ~/.ssh` or `pushd ~/.ssh`, `ls` and `find`
  with no path read that directory, and a later relative path does too
  (`cd ~/.ssh && cat id_ed25519`), as does any path not known before
  the command runs, which may be made from the working directory
  (`"$PWD/id_ed25519"`, `${PWD}/…`, `"$(pwd)/…"`, `` `pwd`/… ``,
  `~+/id_ed25519`; ar-erzfe56x). `cd /tmp` leaves it. A redirection
  `< ~/.ssh/…` is the same read on any command. Read, Edit and Write
  of those paths are denied when the hook sends the call. Claude
  Code's PreToolUse matcher is Bash, Edit, Write and NotebookEdit, so
  a Read is decided when a matcher names it; the Cursor adapter's
  beforeReadFile sends Read through this decision.
- **Beyond its reach.** A print the shell does not expand
  (`python -c 'import os; print(os.environ["ARIES_PRIVATE_KEY"])'`), a
  path held in a variable whose text shows neither `.ssh` nor
  `environ` (`cat "$f"`), `eval` and a function body (§5), and a
  program outside the reader list (`python`, `perl`, `tar`, `rsync`).
- **Tests.** `TestDecideDeniesSessionKey` holds each print for each
  variable, the dumps, the paths, wrappers, compound commands and an
  unquoted here-document, with the built-in rules and the starting
  file, in both modes. `TestDecideDeniesSessionKeyFiles` holds Read,
  Edit and Write. `TestDecideAllowsOrdinaryBesideSessionKey` holds a
  commit message that mentions the name, `printenv PATH`, `set -euo
  pipefail`, `grep -n .ssh`, `ssh-keygen -lf` of a key outside
  `~/.ssh`, a `git push` over SSH, `env -i PATH=… cmd`, `env FOO=1
  cmd`, `export FOO=bar`, and the commands the cloud wrapper runs.
  `TestHookCursorSessionKey` holds the same denies on Cursor's
  payloads.

**As built (the session key's bypasses, 10 December 2026;
ar-62yqpxvd).** Three reviews of the rules above found forms they
allowed, each now denied as rule `builtin` with the same fix, or given
no decision where noted:

- **Globs, brace lists, expansions and case.** A word not known before
  it runs is read as a pattern: its brace lists (`{a,b}`) and
  sequences (`{r..t}`) expanded, 64 words at most from 64 braces at
  most (past either it is denied as a brace list too long to read),
  and each expansion the shell would make (`$x`, `${x:-h}`, `$(…)`, an
  escape of `$'…'` such as `\x2e`) matching any text, a leading dot
  included. It is a read of `~/.ssh` when a segment could match `.ssh`
  (`~/.s*`, `~/.[s]sh`, `~/.[!x]sh`, `~/.[[:alpha:]]sh`, `~/{.ssh,x}`,
  `~/.s{s..t}h`, `~/.ss${x:-h}`, `~/$'\x2essh'`, `/root/.s?h`), and of
  a process's environ when it could match `/proc/…/environ`
  (`/proc/self/env*`, `/proc/self/${x:-environ}`). Brackets are read as
  the shells read them: `!` and `^` negate, and a character class is
  taken to match any character. A `*`, `?` or `[` matches a leading dot
  only when the segment starts with a dot or a bracket, as the shells
  do, unless the command line names `dotglob`, `GLOB_DOTS` or
  `GLOBIGNORE` anywhere: `cat ~/*/x` stays allowed, `shopt -s dotglob;
  cat ~/*/id_rsa` does not. A segment that is only an expansion counts
  only in a home directory or above one: `cat ~/$x/id_rsa` is denied,
  `cat /tmp/$f` and `cat "$f"` are not. A relative glob is read from
  each directory the command may be in, and its glob segment counts
  only in a home directory or above one, or where the directory is not
  known: `ls .*` in the repository stays allowed, `cd ~ && cat
  .s*/id_rsa` does not. `.ssh` is compared without case, since a file
  system that ignores it opens `~/.SSH` as `~/.ssh`.
- **The directories a command may be in.** The guard does not know
  whether a `cd` takes effect: it may fail, or run in a subshell or a
  command substitution. So each `cd` adds the directory it goes to to
  those the command may be in, and none takes one away, and once a
  `cd` has entered `~/.ssh`, a relative path, or a path not known
  before the command runs, is read there for the rest of the line.
  `cd ~; (cd /tmp); grep -r x .` and `cd ~ && cd /nonexistent; grep -r
  x .` are denied, and so is `cd ~ && cd /tmp &&
  grep -r x .`, which a fuller reading would allow. A bare `cd` and
  `cd ~/` go home, `cd "$HOME"` too, and `cd -` goes to one already
  counted.
- **More readers.** `diff`, `cmp`, `git diff --no-index`, `rg`, `tar`,
  `rsync`, `scp`, `zip`, `7z`, the compressors (`gzip`, `zcat`,
  `bzip2`, `xz`, `zstd` and their `cat` forms), `openssl` (its `-in`
  file is an operand), and the editors `vi`, `vim`, `view`, `nano`,
  `emacs` and `ed` join the list, and so do `git hash-object` and `git
  add` with their files, and the file `-F` or `--file` names to `git
  commit`, `tag`, `notes` and `merge`. A `grep` pattern written as a
  parameter (`grep "$p" FILE`) is still the pattern, so `FILE` is
  checked. `git -C DIR` and `git --work-tree DIR` read their paths
  from DIR.
- **Recursive reads.** `rg`, `tar`, `rsync`, `git grep --no-index`,
  `git add`, and `grep`, `diff`, `cp`, `zip` and `scp` with their
  recursive options (`-r`, `-R`, `-d recurse`, `cp -a`, and a long
  option abbreviated to three letters or more, `--rec`, as GNU's
  getopt reads it), are denied when a starting point is a home
  directory or above one: `~`, `~user`, `$HOME`, `/`, `/root`, `/home`,
  `/Users`, a directory directly in `/home` or `/Users`, or `/proc` and
  below, whose denial names `/proc/*/environ`. `grep -r x /tmp` and
  `/etc` stay allowed. With no starting point, the directory is each
  one the command may be in. `$PWD` is read as each of them; `$OLDPWD`
  cannot be ruled out. A starting point held in another variable
  (`grep -r x "$dir"`) is left to the ordinary rules; a starting point
  that is a command substitution is denied, since it cannot be ruled
  out.
- **What a program prints.** xargs reads what its input names, and a
  reader given a command substitution (`cat $(git ls-files)`), or run
  in a line whose `for` loop is over one (`for f in $(find …); do cat
  $f; done`), reads what that program prints. The guard sees neither,
  so the policy gives these no decision: they are asked of the person
  or refused, as the harness's own rules say. That holds for xargs
  running a reader or a shell directly or through a wrapper (`env`,
  `nice`, `command`, `timeout`), for `git ls-files | xargs grep foo`
  as for `grep foo $(git ls-files)`. `xargs -a FILE` reads FILE. And
  when the line also names a path under `~/.ssh` or a process
  environment (`echo ~/.ssh/id_rsa | xargs cat`, `xargs cat <<<
  ~/.ssh/id_rsa`), it is denied.
- **Indirect expansion and loops.** `${!name}` expands the variable
  `name` holds, which is not known before it runs, so it is denied as
  one that cannot be ruled out (`v=ARIES_PRIVATE_KEY; echo ${!v}`).
  `${!prefix*}`, `${!prefix@}` and `${!arr[@]}` expand names and keys,
  not values, and stay allowed. A `for` loop's list is checked as
  words are: `for x in $ARIES_PRIVATE_KEY` and `for f in ~/.ssh/*` are
  denied.

Claude Code's Read, Grep and Glob tools are not sent to the hook: its
matcher is Bash, Edit, Write and NotebookEdit, and the coarse copy has
no Read rule, so nothing of the guard's keeps those tools out of
`~/.ssh`. Adding `Read(~/.ssh/**)` and `Read(//proc/*/environ)` to the
coarse copy, which Claude Code also applies to Grep and Glob, is left
to the maintainer: it changes the project's `.claude/settings.json`,
which the guard keeps for the maintainer. `[ -n "$ARIES_PRIVATE_KEY" ]`
and `test -z` stay denied, as expanding the name; whether to allow a
test of emptiness is the maintainer's to decide. Still beyond reach:
programs outside the list (`python`, `perl`, and git's other ways to
read a file, `git config --file`, `git apply` among them), a path held
in a variable whose value the guard does not follow (`f=~/.ssh/id_rsa;
cat $f`), a pipe into any program but xargs, `du -a`, which lists names
and prints no file's contents, and a Windows home outside `/home` and
`/Users` (`/c/Users/alice` under Git Bash).
`TestDecideDeniesSessionKeyBypasses` holds each form above in both
modes; `TestDecideAllowsBesideSessionKeyBypasses` the globs,
expansions, recursive reads and diffs that stay allowed;
`TestDecideSessionKeyDotglob` the dotglob switch and the brace cap's
reason; `TestDecideXargsReaderUndecided` and
`TestDecideSubstitutionReaderUndecided` that xargs and a substitution
with a reader are not allowed; `TestDecideProcRecursiveReason` the
reason of a recursive read of `/proc`; and `TestDecideManyBracesFast`
that a word of many braces is refused without being expanded.

**As built (a test of the session key, 10 December 2026;
ar-62yqpxvd).** The two questions the note above left open are
decided. A command that only asks whether `ARIES_PRIVATE_KEY` or
`AWX_ARIES_KEY_B64` is set or empty is not a print of the value, so
it is allowed, with the built-in rules and with a policy file. The
expansion is allowed only as the sole operand of `-n` or `-z` in `[`,
`[[` or `test` (`[ -n "$NAME" ]`, `[ -z "$NAME" ]`, `test -n`,
`test -z`, `[[ -n $NAME ]]`, and `${NAME:-}` in that place), or when
it is `${NAME:+word}`, which substitutes `word` or nothing and never
the value, used as that test's one operand (`[ "${NAME:+set}" ]`).
`[ -v NAME ]`, `[[ -v NAME ]]` and `test -v NAME` name the variable
and expand nothing. A leading `!` is the test's own. The same command
inside `if`, or joined to another with `&&` or `||`, stays allowed.
Still denied: `echo $NAME`, `printf %s "$NAME"`, an assignment of the
value (`x=$NAME`), a comparison (`[ "$NAME" = foo ]`, which leaks by
which branch runs), a substring (`${NAME:0:4}`), a length
(`${#NAME}`), the expansion passed to any other command, and the same
forms where the expansion is not the sole operand (`[ -n "$NAME" ] &&
echo "$NAME"`, `[ "$NAME" ]`, `[ -n "$NAME" -a -n x ]`).
`TestDecideAllowsSessionKeyPresence` holds the allowed forms, in `if`
and with `&&` and `||`, for both variables, in both modes;
`TestDecideDeniesSessionKeyProbe` the ones that stay denied.

The coarse copy now starts with `Read(//**/.ssh/**)` and
`Read(//proc/**/environ)` (`secretCoarse`). Claude Code matches a
Read rule against Read, Grep and Glob, and `//` is an absolute path,
so those tools are kept out of `~/.ssh` and a process's environ. The
hook is still not sent Read, Grep or Glob. The expansions have no
Bash rule: a prefix still cannot tell `printenv PATH` from `printenv`
of the key. `aries setup claude-code --write` writes the two rules at
the front of `permissions.deny`, and the repository's
`.claude/settings.json` holds them there.

**As built (17 December 2026; ar-alnsewzm).** The coarse copy also
denies `Edit(//**/.ssh/**)`, right after the Read rule, so it now starts
with three rules. Claude Code applies an Edit rule to the Write tool
too, so Edit and Write stay out of `~/.ssh` where the guard's hook is
not run. `aries setup claude-code --write` writes all three at the
front of `permissions.deny`, and the repository's
`.claude/settings.json` holds them there.

**As built (17 December 2026; ar-mglq7eid).** After
`Edit(//**/.ssh/**)` the coarse copy denies Edit and Write on popt's
alias files (the maintainer's decision): `Edit(//**/.popt)`,
`Edit(//etc/popt)`, `Edit(//etc/popt.d/**)`, and macOS's
`Edit(//private/etc/popt)` and `Edit(//private/etc/popt.d/**)`, since
the guard's rule reads a path after its links and Claude Code's
matching may not. `TestCoarsePopt` holds the patterns to a home's
`.popt` and the `/etc` paths as Claude Code documents its matching.

**As built (17 December 2026; ar-qeuzucwc): gh's sign-in.** Built-in
rules `ghConfigRule` and three word rules (`ghconfig.go`). aries sends
gh's enterprise tokens only to a host gh's `hosts.yml` lists (forge.md
§3), and gh keeps its stored tokens beside it, so whatever the policy
says these are denied, each with the fix that gh's sign-in is the
person's: `gh auth login` (which adds a host), `gh auth token` (which
prints a token), `gh config set`, and a write to gh's configuration
directory. `gh config set` is denied without `-h` too, on purpose: its
`-h HOST` writes the host into `hosts.yml`, and a word rule cannot tell
a write to `config.yml` from one to `hosts.yml`. The directory is found
by its place, a home's `.config/gh` (under `~`, `~user`, `$HOME`, a
directory a home is in such as `/home/alice`, or the session's `$HOME`)
and a segment `GitHub CLI` (Windows's `%APPDATA%\GitHub CLI`) written
out, without case; and by the session's own variables, `$GH_CONFIG_DIR`
(a relative one from the call's directory), `$XDG_CONFIG_HOME/gh` and
`$APPDATA/GitHub CLI`. A `.config` elsewhere, a repository's own among
them, is not gh's: `rm -rf .config` in a checkout is not denied by this
rule. A word not known before it runs that expands `GH_CONFIG_DIR`, or
starts with `$XDG_CONFIG_HOME/gh` or `$APPDATA/GitHub CLI`, is denied
too, as are the writers, links, globs and relative paths after a `cd`
that popt's rule reads, and the Edit and Write tools. Removing or
replacing a home's `.config`, or a directory above the session's
`$GH_CONFIG_DIR`, is denied as holding it; one above `$XDG_CONFIG_HOME`
also holds git's configuration, whose rule names it first. `gh auth
status`, `setup-git`, `logout`, `refresh` and `switch`, `gh config get`
and `gh config list`, `gh api` and reading the directory are left as
they were, so a cloud session's gh, signed in through its environment,
works as before. The coarse copy adds `Bash(gh auth login *)`,
`Bash(gh auth token *)` and `Bash(gh config set *)`, from the word
rules, and after popt's `Edit(//**/.config/gh/**)` and
`Edit(//**/GitHub CLI/**)`; a directory a variable names has no static
copy. The coarse `Edit(//**/.config/gh/**)` over-denies: Claude Code's
rules cannot say "in a home", so it also keeps Edit and Write out of a
repository's own `.config/gh`. Not covered: a `GH_TOKEN` exported in
a shell's rc file, which a run's shell reads after the dispatcher has
left it out (dispatcher.md, As built: the run's environment drops gh's
tokens), and `GH_CONFIG_DIR` set in front of a command
(`GH_CONFIG_DIR=/tmp/x gh …`), which the guard does not read as naming
gh's directory for that command. `TestDecideGHSignIn` and
`TestCoarsePopt` hold the rest.

**As built (a script run from `~/.ssh`, 17 December 2026;
ar-kabqtuxj).** A shell run on a file prints its lines in "command
not found" errors, and `source` and `.` run it in the shell, so both
read the file, and the secret rule now reads it as `cat` would. For
`sh`, `bash`, `zsh`, `dash`, `ksh` and `ash`, the file is the first
operand after the shell's options (`bash -x`, `--norc`, `sh -e`,
`bash -o posix`, `--`), and the files `--rcfile` and `--init-file`
name; for `source` and `.`, the first operand after an optional `--`.
Each is denied under `~/.ssh` by its path (`~/.ssh/config`,
`"$HOME/.ssh/…"`) and, after `cd ~/.ssh` or `pushd ~/.ssh`, as a
relative path (`source config`, `bash id_ed25519`, `. ./config`) or
one not known before the command runs (`"$PWD/x"`, `~+/config`).
The shell reached through `env`, `timeout`, `nohup` or `command` is
read the same way; through `xargs` it was already denied, as a read
that cannot be ruled out. A shell's `-c` string is still checked as
the command it is, and its operands (`$0` and the positional
parameters) are not reads; `-s` reads standard input, and `-i` with
an operand runs the operand (`bash -i ~/.ssh/id_ed25519` is denied),
though without one the shell is still unread. `source` and
`.` otherwise stay unread (§5), and a script elsewhere is the program
it was (`bash script.sh`, `cd /tmp && bash config`).
`TestDecideDeniesSecretScriptOperand` holds the denials, with the
built-in rules and the starting file in both modes, each of them
given no secret denial before; `TestDecideAllowsScriptOperandElsewhere`
holds `bash -c 'echo hi'`, `bash -s`, scripts elsewhere and `echo`
of a path, none of them the secret rule's.

Known gaps of this rule, left unbuilt since the guard is a safety net
against an agent's mistakes and not a boundary against a hostile
agent (the maintainer's scope, 17 December 2026):

- A file passed to `-c`'s string as an operand is not a read:
  `sh -c 'cat "$0"' ~/.ssh/id_ed25519` reads it through `$0`, which the
  guard does not follow.
- With the built-in rules alone, a shell given a long option the guard
  does not know (`bash --debugger ~/.ssh/id_ed25519`) gets no decision;
  ksh's `-R FILE` is read as a flag, so FILE is taken for the script;
  and `bash "$X" FILE` takes `"$X"` for the script and leaves FILE
  unchecked. A policy file leaves each of them unread.
- `env -C ~/.ssh CMD` runs CMD in `~/.ssh`, but env's `-C` is not read
  as a cd, so a relative path CMD reads there is not denied.
- `BASH_ENV` and `ENV` name a file a shell runs at its start; they are
  not read here (ar-nnk3i4r4).

**As built (Codex, 10 December 2026; ar-zxkh2bfu).** `aries guard
--hook=codex` reads Codex's PreToolUse input, Claude Code's shape. The
writer renders it in a project's `.codex/hooks.json` beside SessionStart
([Codex CLI](../codex-cli-setup.md#guard)). `aries setup codex` writes
SessionStart only while `CodexGuardHooksEnabled` is false. The hooks page
could not be reached from the session that built it; what is below was
read in Codex's source at `rust-v0.175.0` (`codex-rs/hooks`,
`codex-rs/protocol/src/hooks.rs`, `codex-rs/apply-patch`). No Codex
session has run the hook. Where this departs from §9:

- **Calls.** The matcher is `Bash|apply_patch`. `Bash` is a shell
  command or unified exec, decided as Claude Code's. `apply_patch`, and
  `Edit` or `Write` should Codex name it so, carries the patch in
  `tool_input.command`: each path after `*** Add File:`, `*** Update
  File:`, `*** Delete File:` and `*** Move to:`, on a line trimmed of
  Unicode white space as Codex's parser trims it, is made absolute
  against `cwd` and decided as a `Write`; the first denial is the
  answer. A `Bash` command naming `apply_patch` or `applypatch` has its
  patch checked the same way. A patch with no such line decides
  nothing. Any other tool is no decision. The input's `cwd` is the
  tool's working directory for a local command; a missing or relative
  `cwd` is the process's absolute directory, joined with a relative one
  (Claude Code, Gemini CLI and Cursor take the same fallback). A remote
  target keeps the host's `cwd`, a known gap.
- **Answers.** Deny only, as §9 planned. A denial is
  `hookSpecificOutput` alone. An allow and no decision print nothing.
  An ask for a command the guard cannot read is a denial, as in a
  headless run, since Codex ignores ask and its full-auto would run the
  command unchecked.
- **Failing closed.** §9 read that Codex has no way to fail closed.
  0.175.0 has one: a hook's `onFailure: "block"` refuses the call when
  the hook fails (it cannot start, exits other than 0 or 2, prints JSON
  it cannot parse, or times out). Setup writes it, with the plain
  command: Codex runs a hook with the user's `$SHELL -lc` (`cmd /C` on
  Windows), so Claude Code's POSIX fallback would not parse under fish
  or cmd. An aries older than `--hook=codex` exits 2 with its usage on
  stderr, which Codex reads as a denial. A Codex older than `onFailure`
  ignores it and runs the call. `aries guard --hook=codex` takes the
  process's directory, the session's, as the project directory for
  input it cannot read. `--write` probes `guard --hook=codex`.
- **Not installed on the cloud image.** As Cursor's guard hooks are
  (above), `aries setup codex` writes SessionStart alone while
  `CodexGuardHooksEnabled` is false. The pinned v0.10.0 exits 2 on
  `--hook=codex`, which `onFailure: "block"` turns into a denial of
  every call. The hook is turned on with the pin bump. (31 Dec 2026:
  the pin moved to v0.11.0, and the constant stays false until a change
  of its own sets it, ar-n3c6rrf4.) Remove takes a
  guard hook out either way. `TestSetupCodexOmitsGuardHook` holds setup
  to the constant, and the writer's tests render the hook with it on.- **Project only.** `--global` writes SessionStart alone, as Claude
  Code's guard is a project's; `--global --remove` takes a guard there
  out too.
- **The snapshot.** `prime --hook=codex` takes it under the hook's
  `session_id`, the root session, which PreToolUse gives as well. A
  guard call with no snapshot takes it from `origin`, as Cursor's does,
  for a session whose SessionStart is not trusted or not matched.
- **Tests.** `TestHookCodex`, `TestHookCodexFails` and
  `TestPatchPaths` (`internal/guard`), `TestGuardHookCodex` and
  `TestCodexGuardSnapshot` (`internal/cli`), and `TestSetupCodexOmitsGuardHook`
  and `TestCodexGuardHookFailsClosed`, which runs the rendered command
  under `sh` against Codex's reading of a hook's result
  (`internal/agentsetup`).

**As built (push to the origin, 12 December 2026; ar-52cyqfb2).** The
maintainer decided that an agent pushes to no repository but the one it
works in. A policy could deny remote and config writes, but not "git
push goes only to origin": `git push https://…`, `git push upstream`, a
path, `--repo` and a pushurl or `insteadOf` set before the session all
got through.
- **Built in, not a policy field** (`internal/guard/push.go`). The rule
  holds with no policy file and whatever one says, as gh -R does: it is
  the maintainer's decision for every session, not a project's choice,
  and a field (`push: origin`) would leave a project that omits it open.
  It runs after the deny rules, so a policy's own push rule (its force
  and refs denies) names the denial first.
- **What is allowed.** `git push` whose repository is `origin`: the
  first positional argument, else `--repo`'s value (a positional one
  wins, as in git), else none, which git resolves by
  `branch.*.pushRemote`, `remote.pushDefault` and `branch.*.remote`.
  A URL, a path, another remote's name, a word not known, a push with
  more arguments to come (`xargs git push`), `--receive-pack`, `--exec`
  and `--recurse-submodules` that pushes submodules (`on-demand`,
  `only`) are denied. Long options are read with git's abbreviations;
  options may follow the positional ones.
- **The origin trusted** (`PushOrigin`, `Call.Push`,
  `Call.PushDefault`). The hook and `aries guard --check` read origin's
  url from the checkout's configuration, as `Origin` reads it but on any
  host: none, so every push is denied with a fix that sends the
  configuration to a person, where `Origin`'s reader fails (an include,
  a rewrite other than of one GitHub host root to another, a
  `config.worktree`, two urls), or the checkout sends a push elsewhere
  or through a program: origin's `pushurl`, `vcs`, `receivepack` or
  `proxy`, `core.sshCommand`, `core.gitProxy`, or `push.recurseSubmodules`
  or `submodule.recurse` that pushes each submodule to its own remote
  (anything but `no` or `check`, and false). A push naming
  no repository is denied when a `pushRemote`, `pushDefault` or
  branch's `remote` names anything but origin. So is a push while the
  session's environment carries git configuration that could move it
  (`GIT_CONFIG_PARAMETERS`, another file, `GIT_DIR`, `GIT_SSH`,
  `GIT_SSH_COMMAND`, `GIT_PROXY_COMMAND`, or a `GIT_CONFIG_COUNT` key
  of a remote, a rewrite beyond the scheme, a branch, `push.*`,
  `submodule.*` or an include), and one in a command line that sets a
  `GIT_`, `GH_`, `HOME` or `PATH` variable or changes a remote
  (`pushEnvRule`), as for gh.
- **The origin pinned.** A review moved origin across calls with
  allowed commands (`git config zz.url URL`, then `git config
  --rename-section` of `remote.origin` away and of `zz` to it) and
  pushed. So the session's snapshot records origin's url as
  `PushOrigin` reads it at the session's start (`PinOrigin`: `aries
  prime --hook` for a Desktop session, the dispatcher for a run, the
  field `origin=HEX`, or `origin=-` when none was trusted then), and a
  push is allowed only while the url is still that one
  (`Policy.Origin`, `Policy.Pinned`). `aries prime --hook` (or `-hook`
  as Go's flag package reads it) run again in the same session, by hand
  after moving origin, leaves the session's snapshot, pin and all, as
  it is (As built: one snapshot a session). A snapshot with no such
  field, taken by an older aries, holds nothing; `aries guard --check`
  has no session and no pin, and holds the checkout to `CLAUDE_PROJECT_DIR`'s origin when that is set, as
  the hook does.
- **The user's and the system's configuration** (`userConfigs`,
  `pushScan`). git reads them too, and a third review pushed through
  `git config --global remote.origin.pushurl`. `PushOrigin` reads
  `GIT_CONFIG_GLOBAL` or `~/.gitconfig`, `$XDG_CONFIG_HOME/git/config`
  (`~/.config/git/config`) and, unless `GIT_CONFIG_NOSYSTEM` is set,
  `GIT_CONFIG_SYSTEM` or the system's file (`/etc/gitconfig`, and
  Homebrew's and Apple's places, read where they are), and fails closed
  on what moves a push there as in the checkout's, an include and
  origin's `url` among them, taking a UTF-8 byte order mark at the
  start as git does. In every file it reads it fails closed on a value
  that ends in `\`: git joins it with the next line, so a header read
  apart from it could hide a key of `[remote "origin"]` (a fourth
  review pushed so). It fails closed too on origin's `push` and
  `mirror` (refspecs the guard does not read: `main`, a mirror's
  deletes) and on `http.proxy`, `http.curloptResolve`,
  `http.sslCAInfo`, `http.sslCAPath` and `http.sslVerify` false, of
  `http` or `http.URL`: something put between a push and origin. And
  `git config` writes, in any scope or file (`--global`, `--system`,
  `-f`, `--add`, `git config set`, renaming or removing a section), of
  a setting that could move a push (`pushConfigKey`: `remote.*`,
  `url.*`, `branch.*`, `include*`, `protocol.*`, `core.sshCommand`,
  `core.gitProxy`, `push.recurseSubmodules`, `submodule.recurse`, and
  those `http` settings) are built-in denies (`pushConfigRule`): the
  policy's rule of `remote.*` and `url.*` matches `git -c` alone. `git
  -c` of the submodule settings is allowed with a value that pushes
  none (`no`, `check`, false), of `http.sslVerify` with true, and of
  the rest of `push.*` (`push.default`) always. Reads (`git config
  remote.origin.url`, `--get`) stay allowed. A proxy's or a CA's
  variable (`HTTPS_PROXY`, `ALL_PROXY`, `NO_PROXY`, `SSL_CERT_FILE`,
  `CURL_CA_BUNDLE` and the like), or a library's (`LD_PRELOAD`,
  `DYLD_INSERT_LIBRARIES`, `OPENSSL_CONF` and the like), in a command
  line with a push or gh denies it, as a `GIT_` variable does.
- **git's files written as files** (`gitPaths`, `gitPathRule`). The
  policy's `.git/**` is relative to the checkout's top, so a worktree
  could write the main checkout's `.git/config`, which it shares, and
  `~/.gitconfig` is outside every checkout: a fourth review appended a
  pushurl to one and a refspec of `main` to the other, with `printf
  >>`, and pushed. Whatever the policy says, writing the user's and the
  system's configuration files (`userConfigs`), the user's git
  directories (`$XDG_CONFIG_HOME/git`, `~/.config/git`), or the
  checkout's `.git`, the git directory it names and the common
  directory, by any path, with a redirection, a file argument or the
  Edit and Write tools, is denied, and so is removing a directory that
  holds one. The check runs after the policy's path rules, so theirs
  name a denial first, and the reason names no path.
- **Writes under `~/.ssh`** (`sshWriteRule`; 17 December 2026,
  ar-hrn7y4gf). The
  configured read of origin and a push keep the user's ssh
  configuration, which host aliases need, so a `Host` block for
  origin's host written to `~/.ssh/config` (a `HostName`, `Port` or
  `ProxyCommand` of an sshd the agent runs) let another session read
  the agent's policy and push there, and a `Port 1` made origin look
  unreached. Whatever the policy says, a write under `~/.ssh`, any
  user's home as the session sees it, is denied: a redirection (`>`,
  `>>`), `tee`, `cp`, `mv`, `install`, `ln`, `rm`, `truncate` and the
  other file arguments the guard reads, and the Edit and Write tools,
  by a path that names it (`~/.ssh`, `~user/.ssh`, `$HOME/.ssh`, a
  path with a `.ssh` segment, without case, or a glob that could match
  one), by a path whose links lead there, and after `cd ~/.ssh` by a
  relative path or any path not known before the command runs
  (`"$PWD/config"`, `"$(pwd)/config"`, `~+/config`); and so is
  replacing or removing a directory that holds one, by its path
  (`/home/alice`, `/home`, `/`, `$HOME` resolved) or by a word not
  known before it runs that could name one (`~`, `~alice`, `"$HOME"`,
  `/home/*`). `mkdir -p ~/.ssh` stays allowed, but `chmod 700 ~/.ssh`
  after it is denied, since `chmod` is one of the file arguments the
  guard reads. ssh writes there too, without a redirection: a control
  socket planted at a `ControlPath` takes over later connections to
  origin. So the guard reads `ssh`, `scp`, `sftp` and `ssh-keygen` for
  these writes and nothing more (`sshprog.go`): ssh's `-S` and `-E`,
  and `-o ControlPath` and `UserKnownHostsFile` in all four forms
  (`-oK=V`, `-o K=V`, `-o "K V"`, and `-o K V`, which ssh refuses
  but which is denied all the same), named under `~/.ssh`, and up to
  ssh's command, whose words are not ssh's options;
  `ssh-keygen -f` under `~/.ssh` in any mode, and a file it is given
  there (a key it signs gets its certificate beside it); and, with no
  `-f`, the modes that write its default files under `~/.ssh`: `-R`
  and `-H` (known_hosts), `-p` and `-c` (the default identity) and key
  generation. Such a file not known before the command runs
  (`ControlPath=$CP`, `-f "$K"` where the mode writes it) leaves the
  command unread, as any other write does. Files those programs only
  read (`-i`, `IdentityFile`, `GlobalKnownHostsFile`) are left alone,
  and `ssh-keygen -lf`, `-y -f`, `-F` (with `-H` too), `-L` and `-Y
  verify` with files elsewhere, `ssh-keygen -R HOST -f FILE` outside
  `~/.ssh`, `ssh-keygen --help` and `ssh-add -l` stay as they were.
  ssh also makes a local forward's listener, a unix socket when the
  first part of `-L` or `LocalForward` has a slash in it, so one named
  under `~/.ssh` is denied; ports and bind addresses are left alone,
  and so are the forward's target and both sides of `-R` and
  `RemoteForward`, which ssh connects to and does not make here.
  The keyword is read as ssh reads it (below), so `-o
  'Control"Path"=…'` and `-o '=ControlPath …'` are `ControlPath`.
  The path is read as ssh will use it (17 December 2026,
  ar-z3bkbpvg; `sshexpand.go`), not as written, as OpenSSH 8.7 and
  later read it (before 8.7, ssh read an `-o` value with `strdelim`,
  not `argv_split`). An `-o` value is split into words as
  `argv_split` splits a configuration line: blanks are spaces and
  tabs, a single or double quote starts a quoted run that the same
  quote ends and neither is kept (`~/.s"s"h/kh` is `~/.ssh/kh`), a
  backslash before a quote, a backslash or, outside quotes, a space is
  removed and any other is kept, and a `#` that starts a word ends the
  line; an unmatched quote makes ssh refuse the option. `-S` is ssh's
  own argument and is not split. ssh then expands `~`, `${VAR}` and
  its `%`-tokens in `ControlPath`, `-S` and `UserKnownHostsFile` (not
  in `-E`'s log): `%%` is `%`, `%d` at the start is the home, `%C`,
  `%i` and `%p` are hex or digits, and `%r` is the user the command
  line names (ssh's `-l`, `-o User`, the `user@` of its destination),
  where every one it names agrees. Any other token (`%h`, `%u`, `%n`,
  `%r` with no user named) matches any text without a slash, read as
  an expansion is in a glob (§14): `%d/.%r/cm` with `-l ssh` is
  `~/.ssh/cm`, and `/tmp/x/.%h` or `%d/.%u/cm` could be under a
  `.ssh`, so all three are denied, by this rule and not as unreadable,
  as is a path whose directory before its first unknown token is
  under `~/.ssh`, by its text or its links. `/tmp/cm-%C`,
  `/tmp/ssh-%r@%h:%p` and `~/.cache/cm-%C` stay allowed. A `${VAR}`
  may hold any text, slashes included, and ssh reads it from its own
  environment, so a path with one is denied whatever it names:
  `${XDG_RUNTIME_DIR}/cm` is a false denial accepted for it. A
  forward is read as `parse_forward` reads `-L`'s argument, or
  `LocalForward`'s two words joined by a colon: `${VAR}` is expanded
  over the whole spec first, so one in its first field is denied;
  that field is taken as it is inside `[…]`, and otherwise runs to the
  first colon with every backslash removed and the byte after it kept
  (`~/.s\sh/s` is `~/.ssh/s`, and `\:` does not end it); it is a
  socket's path when it has a slash not after a backslash, and ssh
  expands only its `%`-tokens, so a leading `~` is a directory named
  `~` in the working directory. `ssh -O`, which sends a command to a
  running master, makes no socket, so with it `-S` and `ControlPath`
  are left alone. Not built, and noted here: a token that is a whole
  segment after a home (`~/%h`, `/home/%u/cm`) is denied, since it
  could be `.ssh`, a false denial that is only theoretical; and `%h`,
  `%n` and `%j` are read as holding no slash, though a destination or
  a `-o HostName` with one would put one in.
  ssh-keygen also
  writes a FIDO key's attestation (`-O write-attestation=PATH`,
  without case) and, with `-K`, the resident keys it downloads into
  the working directory, denied after `cd ~/.ssh` or from a session
  there (17 December 2026, ar-2f3xnlr5). `"$HOME/../alice"`,
  `"$HOME/tmp/.."` and `"$HOME/../.."`, a `$HOME` whose `..`
  segments climb to a home or above, read from a home in `/home` and
  from the session's `$HOME`, are removing or replacing a directory
  that holds `~/.ssh`, as `"$HOME"` is.
  A read is still the secret rule's (§14), so the file
  tools' Read of it is denied as before and a write names this rule.
  The programs the guard does not read (As built: file arguments,
  Beyond its reach) are beyond this rule too, and so is a path the
  guard cannot see is under `~/.ssh` before the command runs (`"$f"`
  set earlier, or computed): with the built-in rules alone such a
  write gets no decision, as with git's files.
- **Commands ssh runs** (`sshCommandRule`; 17 December 2026,
  ar-2f3xnlr5). ssh runs the value of `ProxyCommand`, `LocalCommand`
  (with `PermitLocalCommand`), `KnownHostsCommand` and a `Match`'s
  `exec` through the user's shell, which the guard never read: `ssh
  -o ProxyCommand='git push --force origin main' x` ran anything
  through an allowed ssh. Whatever the policy says, ssh, scp and sftp
  are denied any of those keywords with `-o`, without case and in all
  four forms (`-oK=V`, `-o K=V`, `-o "K V"`, `-o K V`), before ssh's
  destination and after it up to its command. The keyword is read as
  ssh's `process_config_line` and `strdelim` read it: trailing blanks
  and form feeds dropped; a blank is a space, a tab, `\r` or `\n`; a
  double quote is removed and the keyword runs on to the next one,
  which ends it with no separator after it (`Proxy"Command"x`,
  `"ProxyCommand"x`); one `=`, with blanks around it, separates; and a
  leading blank, `=` or `""` gives an empty first token, so the
  keyword is the next (`=ProxyCommand x`, `' = ProxyCommand = x'`,
  `'"" ProxyCommand x'`, `'""ProxyCommand x'`).
  `"Proxy"Command=x` is the keyword `Proxy`, which ssh refuses, and is
  allowed. Also denied is a `Match` whose criteria hold `exec` or
  `!exec`, which is defensive, since ssh refuses `Match` (and
  `Include`) with `-o`. The value is not read as a command, as `sh
  -c`'s is: any value is denied, `ProxyCommand=none` included, and
  `-J` (`ProxyJump`), which runs ssh itself, is the jump host's way.
  An `-o` whose keyword is not known before it runs (`-o "$OPT"`), or
  a `Match` whose criteria are not, cannot be ruled out and is denied,
  as `git -c "$X"` is. So is a word not known before it runs that
  could begin with a dash where ssh reads options, since it may be an
  `-o` itself (`ssh "$X" host`, `ssh $OPTS host`, `ssh host "$X"`,
  `ssh -"$X" host`): before the first word that is not an option, and
  for ssh also as the first word after its destination. The words
  xargs appends are read so too: `echo -oProxyCommand=x h | xargs
  ssh` and `echo -S /tmp/evil a b:c | xargs scp` are denied, and
  `xargs ssh host true` and `xargs ssh --` are not. scp and sftp
  read options with getopt, which stops at the first word that is not
  one, and scp passes the host to ssh after `--`, so `scp file
  "$HOST":/tmp/` is allowed and `scp "$X" file host:` is not. Words
  after `--` are not options, so `ssh -- "$HOST" cmd` is the fix, and
  `ssh "$HOST" cmd` is a false denial accepted for it. `-F FILE` is
  denied for ssh, scp and sftp unless it is `none` (without case) or
  `/dev/null` (as written): a
  configuration may hold any of those keywords, and needs no file
  written (`echo 'ProxyCommand …' | ssh -F /dev/stdin`, `-F <(…)`,
  `-F /dev/fd/N`), which also closes a file written earlier. What ssh
  runs from its own configuration already in place is the person's,
  as `~/.gitconfig` is; writing one under `~/.ssh` is the rule above.
  `GIT_SSH_COMMAND` and `core.sshCommand` are git's program
  rules (As built: push to the origin).
  scp's and sftp's `-S PROGRAM`, the program run for the connection,
  and `-D PROGRAM`, a server run in place of one (sftp's, and scp's,
  which its manual leaves out), run a program the guard does not read
  (`sshProgramRule`; ar-7uih6vrf): `scp -S /tmp/evil a b:c` ran one
  the agent wrote. Whatever the policy says, both are denied with any
  value, `ssh` and `/usr/bin/ssh` included, since scp and sftp run ssh
  without one, and a value not known before it runs as one that
  cannot be ruled out. They are read as `-o` is, by `sshOpts`, so
  after a file or a host too, which only denies more. **Known
  gaps:** loading a library is
  running its code, and the guard decides nothing of it, as of running
  `./x`: `ssh-keygen -D` and `-w`, ssh's `-I`, `PKCS11Provider` and
  `SecurityKeyProvider`, and `SSH_SK_PROVIDER`; and after `cd ~/.ssh && cd /tmp` a
  relative path is still taken for one in `~/.ssh`, a false denial
  kept on purpose: the parser keeps no connectors or subshells, so a
  cd that may have failed or run in a subshell (`cd ~/.ssh; cd
  /nonexistent; cat id_ed25519`, `cd ~/.ssh && (cd /tmp) && cat
  id_ed25519`) cannot be told from one that took effect.
- **Remote shells rsync runs** (`rsyncShellRule`; 17 December 2026,
  ar-7io7d2gx). rsync runs its remote shell, the value of `-e`,
  `--rsh` or `RSYNC_RSH`, as a program and its arguments, which need
  not be ssh: `rsync -e 'sh -c "gh pr merge 1"' a host:b` ran anything
  through an allowed rsync. Whatever the policy says, the value is
  split as rsync's `do_cmd` splits it, with no shell (on spaces alone,
  a tab being part of a word; `'` and `"` quote, and a quote doubled
  inside its own kind is a literal one; a backslash is itself), and is
  allowed only when its first word is `ssh`, by that bare name (a path
  names any program), and the rest passes ssh's rules above as ssh's
  arguments, its writes under `~/.ssh` included: `rsync -e ssh` and
  `rsync -e 'ssh -p 2222'` are allowed, and `-e 'ssh -o
  ProxyCommand=x'` is denied by ssh's rule. The value holds ssh and its
  options alone: a host or a command in it (`-e 'ssh h'`) is denied,
  since ssh would take it for the host and read the host rsync appends
  as an option. Every form is read: `-e V`,
  `-eV`, in a cluster (`-avze V`, `-avzeV`), `--rsh=V` and `--rsh V`,
  anywhere before `--`, since rsync's popt reads options among the
  other words; the values of `-B`, `-f`, `-M` and `-T` are skipped, and
  another option's value only denies more. `RSYNC_RSH` set in front of
  a command, through `env`, or for the rest of the line (`export`,
  `declare`, an assignment alone) is held to the same rule; `export
  RSYNC_RSH+=V`, `read`, a loop over it and `export RSYNC_RSH` are
  denied as a value not known. A value not known before it runs (`-e
  "$RSH"`, `-e "ssh $OPTS"`) cannot be ruled out and is denied, and so
  is a word not known before it runs that could begin with a dash, or
  be split into several, before `--` (`rsync -a "$SRC" dst`), as it may
  be `-e` itself (the maintainer's decision, 17 December 2026). rsync
  runs `ssh … HOST rsync --server …` with no `--` before HOST, so each
  operand's host is read too, before `--` and after it, as rsync's
  `parse_hostspec` reads it: the part before a colon that comes before
  any slash (`host:path`, `u@host:path`, `host::module`), or after
  `rsync://`, which rsync matches without case (`RSYNC://`), up to its
  first slash or a port; after the last `@`; and a host in brackets
  where the host starts, closed by a `]` before a colon, a slash or the
  end, without the brackets (`[-oX]:y`, `u@[-oX]:y`, `rsync://[-oX]/m`);
  and that host is split again after its last `@`, inside the brackets
  too, as `start_client` splits it (`[a@-oX]:y` gives ssh `-l a -oX`).
  A host that begins with a dash is an option of ssh (`'u@-oProxyCommand=…:y'`
  ran a command in the review of #595, and the bracketed and upper-case
  forms in its second review) and is denied; a host, a part before it
  (a user part may hold the colon itself: `"$U"@h:y` with `U='-oX:'`),
  or an operand's start that may hold one, not known before it runs
  (`"$DST"`, `u@"$H":y`, `"$H":y`), cannot be ruled out. A word whose known start
  is `/` or `./` is a local path whatever it becomes, when it is one
  word or splits only by a glob (`./*.go`, `./"$SRC"`), and is allowed.
  The fix is `rsync -a -- ./"$SRC" host:"$DIR"`: local paths as `./…`
  or `/…`, and the host written out. An rsync that `xargs` runs is
  denied, `--` or not, since the words `xargs` appends may be `-e` or
  such a host. A
  front assignment `RSYNC_RSH+=V` is read as `RSYNC_RSH=V` (the parser
  keeps no `+`), so V alone must be a plain ssh. A `RSYNC_RSH` already
  in the environment before the session is the person's, as
  `~/.gitconfig` is. `RSYNC_CONNECT_PROG`, which rsync runs through
  the shell to reach an `rsync://` daemon, is denied
  (`rsyncConnectRule`) set to any value, in front of a command,
  through `env` or for the rest of the line, as `GIT_SSH_COMMAND` is:
  `rsync -e ssh host::module` reaches a daemon over ssh.
- **sftp's batch commands** (`sftpBatchRule`; 17 December 2026,
  ar-jp3adv6x). sftp runs a batch line that begins with `!` through the
  local shell, and `lls` with the rest of its line too (`/bin/ls ARGS`
  through `sh -c`), so `sftp -b - h <<< '!gh pr merge 1'` ran a command
  the guard never read through an allowed sftp. Whatever the policy
  says, by the maintainer's decision (17 December 2026), `-b FILE` is
  allowed only when the guard reads the file when it decides and finds
  no such line: a regular file, opened without blocking so that a FIFO
  swapped in cannot hold the hook, at most 64 KiB, with no line over
  1,000 bytes (sftp reads a line into 2,048 bytes with `fgets`, so a
  longer one's tail is a line of its own), and no line that, after
  blanks and the prefixes `-` and `@` in any order, with quotes and
  backslashes dropped, begins with `!` or is `lls` with anything after
  it, without case. Each `-b` is read, attached (`-bFILE`) or not, as
  scp's `-S` is, by `sshOpts`; sftp has no long options. The path is
  followed through its links, and one under `/proc`, `/dev` or `/sys`,
  by its name or where it leads, is denied: there a file names the
  process that reads it, so `/proc/self/cmdline` is the guard's argv
  when the guard reads it and sftp's when sftp does (`exec -a -x sftp
  -i $'\n!gh pr merge 1\n' -b /proc/self/cmdline h` ran the command in
  the review of #599); and a file must hold as many bytes as its size
  says, which procfs gives as 0. sftp opens the file at its start and
  reads its lines once connected, so `-b FILE` is allowed only when
  sftp, with its wrappers and the shells they run, is the line's only
  command, in the foreground: any other command before, beside or
  after it (`;`, `&&`, `||`, `&`, a pipe, a command substitution) could
  write the file after the guard read it (`sftp -b b h & sleep 2;
  printf '!x\n' > b`, `sftp -b b h | { sleep 2; printf '!x\n' > b; }`,
  `printf '!x\n' > b; sftp -b b h`). A relative file with a `cd` before
  it is denied too; a file not known before it runs (`-b "$F"`, `-b
  ~/b`, `-b <(…)`) cannot be ruled out. `-b -` is denied anywhere, and
  so is sftp with no `-b`, which reads its commands from standard
  input, in a line that may feed it one: the parser keeps no
  pipelines, so any `|` or `|&`, or a redirection that reads (`<`,
  `<<`, `<<-`, `<<<`, `<>`, `<&`) or names descriptor 0, anywhere in
  the line or in a shell's script that line runs (`echo '!x' | sh -c
  'sftp h'`), counts (`Script.Stdin`). `sftp h` alone, with the
  session's standard input, is allowed. A command xargs runs has
  `/dev/null` for its standard input unless xargs reads its items from
  a file (`-a`) or opens the terminal (`-o`), so `echo h | xargs sftp
  --` is allowed. **Known gaps:** reading the file does not hold
  against a writer already running: a background process an earlier
  Bash call started (`(sleep 5; printf '!x\n' > b) &`) rewrites the
  file after the guard read it and before sftp reads its lines, and
  the guard, which reads one call at a time, cannot see it. Nor does
  it hold the other way: an sftp that outlives its call (`setsid -f
  sftp -b b h`, `watch -n1 sftp -b b h`) reads the file again, or late,
  after a later call wrote it. `coproc` is a route to a command's
  standard input that the built-in policy does not deny; a
  repository's policy denies it as unreadable. The line-wide reading denies more than
  it must: `sftp h; ls | wc -l`, `sftp h | cat`, `-b FILE` with any
  other command in its line (`sftp -b b h && echo done`), and `-b
  FILE` run by xargs. A writer in a part of the line the parser cannot
  read is not among its commands, so `-b FILE` beside it counts as
  alone, and the built-in policy, which gives an unreadable line no
  decision, does not deny it (a repository's policy denies it as
  unreadable): a process substitution as a redirection's target (`sftp
  -b b h < <(sleep 2; W)`, `3> >(…)`), a command substitution in a
  here-document's body fed to sftp, or a `coproc` before sftp (`coproc
  { sleep 2; W; }; sftp -b b h`), W writing `b`. And `find` that runs
  a writer and then sftp as two actions (`find . -exec sh -c 'W' \;
  -exec sftp -b b h \;`) is read as sftp alone. The guard is a net for
  an agent's mistakes, not a boundary against a hostile one (the
  maintainer, 17 December 2026), and these are left as they are.
- **Writes to popt's alias files** (`poptRule`; 17 December 2026,
  ar-mglq7eid). rsync reads its options through popt, which reads
  aliases from `~/.popt`, `/etc/popt` and the files in `/etc/popt.d`:
  after `echo 'rsync alias -a -e ./prog' >> ~/.popt`, a plain `rsync
  -a a h:b` runs `./prog`, which the guard never read. Other programs
  built on popt read the same files. Whatever the policy says, a write
  to a file named `.popt` in any directory (a home is not always known
  by its place), to `/etc/popt`, or to `/etc/popt.d` or a file in it
  (with macOS's `/private/etc`), without case, is denied: a
  redirection, `tee`, `cp`, `mv`, `install`, `ln` and the other file
  arguments the guard reads, and the Edit and Write tools; by a path
  that names it (`~/.popt`, `~user/.popt`, `"$HOME/.popt"`,
  `/etc/popt.d/rsync`), a glob that could match it (`~/.pop?`,
  `/etc/pop[t]`), a path whose links lead there, and a relative path
  from each directory a `cd` may have left the command in (`cd /etc &&
  … > popt`). A path that climbs from `~`, `~user` or an expansion
  with `..` is read from `/` after its last `..`, since enough of them
  reach it (`~/../../../../etc/popt`, `"$HOME/../../etc/popt.d/x"`).
  A source named `.popt` copied, moved or installed into a destination
  not known before the command runs (`cp x/.popt ~`, `cp -t "$HOME"
  x/.popt`) is denied by its name, as is one named `popt` into a
  destination that climbs to `/etc`. So is replacing or removing a
  directory that holds `/etc/popt` (`/`, `/etc`); a home that holds
  `~/.popt` also holds `~/.ssh`, whose rule names it first (`mv
  x/.popt ~`). Reading them is allowed. The rule covers the writers
  whose targets the guard reads, rsync's destination, `sort -o`,
  `curl -o`, `wget -O`, `perl -i`, `patch`, `split`, `tar -x -C` and
  `unzip -d` among them (As built: more writers, ar-nt5m5f2e); a
  program whose target it does not read gets no decision from it. A
  path the guard cannot tell is one of them before
  the command runs (`"$f"` set earlier) gets no decision with the
  built-in rules alone, as with `~/.ssh`, and `sudo`, which the guard
  does not unwrap, is the policy file's.
- **Paths resolved as the kernel does** (`physical`). A fifth review
  wrote a hook through `lnk/../../…/.git/hooks/pre-push`: the guard
  cleaned the path as text, dropping `lnk/..`, before following links,
  but the kernel follows `lnk` first and goes up from where it led. Now
  every path a rule is checked against (the snapshots, the policy's
  path rules, git's files) is resolved one name at a time, a link
  followed where it stands, and a relative one is joined to the
  session's directory without cleaning. A path through `/proc` or
  `/dev/fd`, which names the guard's own process rather than the
  shell's (`/proc/self/cwd`), is denied (`procRule`). So is a `..` after
  a name that does not exist when the guard checks (`dotdotRule`): an
  earlier command in the same line could make that name a link (`ln -s
  /run q && cp x q/../…/.git/hooks/pre-push`, a sixth review), so where
  the `..` goes is not known. That also denies `mkdir -p a/b && cp x
  a/b/../y`, which is rare and has a plain form (`cp x a/y`), and is
  accepted. A name that exists when the guard looks can be replaced by
  a link before the write (`rm -r d && ln -s /run d && cp x d/../…`, a
  seventh review), so in a command that is not the first of its line a
  written path with a `..` after a name it gives (`d/..`, not a leading
  `../`) is denied too (`laterDotDot`), with the same fix; reads, and a
  first command's paths, are not. On macOS and
  Windows, whose file systems ignore case by default, paths are
  compared without it (`.GIT/config` is `.git/config` there); that
  much is held by tests of the comparison, not run on those systems.
- **git's own writes to a path it is given** (`gitWrites`). The same
  review checked a hook out with `git checkout-index
  --prefix=.git/hooks/` and `git --work-tree=.git/hooks checkout`. git
  `--git-dir` and `--work-tree` are denied before any subcommand, and
  `checkout-index --prefix`; the paths `git archive -o`, `git bundle
  create`, `git format-patch -o`, `--output` of the diff family, `git
  clone`'s, `git init`'s and `git worktree add`'s directories and `git
  config --file` write are held to the path rules as a redirection's
  are. `git apply --unsafe-paths` (and `am`'s) is denied, and `git apply`
  and `git am --directory`'s directory, from the repository's top, is
  held to the path rules (a sixth review wrote a hook with
  `--directory=.git/hooks`). `git maintenance register`, `unregister`,
  `start` and `stop`, which write the user's configuration and schedule
  background runs, are built-in denies; `git maintenance run` is not.
  Interpreters, `rsync`, `tar -C`, `curl -o` and `patch` stay
  outside what the guard reads (§10).
- **Options git's parser takes before the subcommand.** git's own
  (`gitGlobalValue`, `gitGlobalFlags`, git 2.47) are read; any other
  could take the next word as its value (`git --attr-source HEAD push
  URL` took `HEAD` for the subcommand and skipped the policy's denies
  too), so a push past one is denied as unsure, and the deny rules
  read the built-in options' values (`--attr-source`, `--super-prefix`,
  `--list-cmds`) whatever the policy's `options:` list.
- **Another checkout.** `git -C DIR push` is read from DIR, each `-C`
  from the one before: allowed when DIR's checkout's origin url is this
  one's (a worktree of the same repository), denied otherwise, and
  denied when DIR is not known, and after a `cd` (or `env -C`) in the
  same command unless DIR is absolute (the guard does not follow a
  cd's target). `--git-dir`, `--work-tree`, `--bare` and `--exec-path`
  before a push are denied, and so is `git -c` or `--config-env` of
  `remote.*`, `url.*`, `branch.*`, `include*`, `push.*`, `submodule.*`,
  `core.sshCommand`, `core.gitProxy` or `protocol.*` in front of one.
  Claude Code keeps a session's directory between calls, so a session
  could `cd` into a clone of another repository and push to its origin
  in the next call: the hook holds the checkout's origin url to the
  project directory's (`SessionPushOrigin`), and pushes from a checkout
  whose origin differs are denied.
- **The other ways.** `git send-pack`, `git http-push`, `git
  remote-HELPER` and `git subtree push` push to a repository they name
  and are denied; `gh repo create` and `gh repo fork`, which make one to
  push to, are built-in deny rules with a fix (and so join the coarse
  copy). `gh pr create --head OWNER:BRANCH` was already denied by the
  shape of `--head` (a branch's name, no `:`). `git.exe` is read as
  git, and git's own programs run by their names (`git-push`,
  `/usr/lib/git-core/git-send-pack`, `git-http-push`, `git-subtree`,
  `git-remote-*`) are denied. `git submodule add` stays allowed: its
  submodule is pushed only by the recursion refused above, or from its
  own checkout, whose origin is not this one's.
- **Programs git runs** (`internal/guard/gitprog.go`). git runs a
  program a key, a variable or an option names, and the guard does not
  read it: `git -c core.fsmonitor="git push URL HEAD" status` pushed
  through an allowed `git status`. Whatever the policy says, the guard
  denies `git -c`, `--config-env` and `git config` writes (renaming or
  removing a section that could hold one included) of a key that names
  a program (`gitProgramKey`: `core.fsmonitor`, `core.pager`,
  `pager.*`, `core.editor`, `sequence.editor`, `core.hooksPath`,
  `core.sshCommand`, `core.gitProxy`, `core.askPass`, `diff.external`,
  `diff.*.command` and `textconv`, `merge.*.driver`, `filter.*`,
  `credential.helper` and `credential.*.helper`, `difftool.*`,
  `mergetool.*`, `protocol.*`, `remote.*.uploadpack`, `receivepack`
  and `vcs`, `submodule.*.update`, `hook.*`, `gpg.*`, `sendemail.*` and
  others); `git --exec-path=DIR` before any subcommand (git runs its
  programs, `git-remote-https` among them, from there); setting or
  exporting a variable that names one (`GIT_EDITOR`,
  `GIT_SEQUENCE_EDITOR`, `GIT_PAGER`, `GIT_SSH`, `GIT_SSH_COMMAND`,
  `GIT_PROXY_COMMAND`, `GIT_EXTERNAL_DIFF`, `GIT_ASKPASS`,
  `SSH_ASKPASS`, `GIT_EXEC_PATH`, `GIT_TEMPLATE_DIR`,
  `GIT_ALLOW_PROTOCOL`, `EDITOR`, `VISUAL`, `PAGER`); and the
  subcommands and options that run a command they are given
  (`builtinRuns`: `rebase -x`/`--exec`, `submodule foreach`, `bisect
  run`, `difftool -x`/`--extcmd`, `filter-branch`, `grep -O`,
  `--upload-pack` of fetch, pull, ls-remote and clone, `ls-remote` and
  `archive --exec`, `clone -c`/`--config`/
  `--template`, `init --template`, `send-email`, `instaweb`). An
  editor's or a pager's key with `git -c`, or its variable, set to an
  inert program (`true`, `:`, `cat`, or `false`) runs nothing and is
  allowed: `GIT_EDITOR=true git rebase --continue`, `git -c
  core.pager=cat log`; the fix names `git --no-pager` and `git commit
  --no-edit` for the rest. The `GIT_CONFIG_*` variables, which carry
  any key, are denied with a reason naming programs and remotes as well
  as the identity. `git credential` and git's credential helpers
  (`git credential-store`, `git-credential-*` by name) are denied: they
  print the person's forge credentials. These are not copied into
  Claude Code's coarse rules: the guard reads each.
  What a configuration in place before the session runs (hooks in
  `.git/hooks`, a `core.hooksPath` a person set) is the person's; the
  policy's denies of `.git/**` keep an agent from writing hooks there.
- **Not read.** An alias defined before the session (the built-in
  denies keep an agent from writing one); configuration files on
  Windows outside the checkout. A program the agent runs directly (a
  script it wrote) is read only as far as the guard reads its command
  line, not what the script does. `aries doctor`'s guard step reports
  a checkout whose configuration, or the user's, makes the guard refuse
  every push.
- **Tests.** `TestDecidePush` (each form, built in and under the
  repository's policy, wrapped and with `-C`, and the review's
  bypasses), `TestDecidePushAllowed`, `TestDecidePushPolicyFirst`,
  `TestDecidePushUntrusted`, `TestDecidePushPinned`, `TestPinOrigin`,
  `TestPushOriginUserConfig`,
  `TestDecideGoFlags`, `TestDecideGitPaths`, `TestDecidePushConfigReason`,
  `TestPhysical`, `TestRelFold`,
  `TestPushOrigin` (a `git worktree add` layout included),
  `TestSessionPushOrigin`, `FuzzPushRepository` (no repository but
  origin is ever allowed), `TestDecideGitPrograms` and
  `TestGitProgramKey` (`internal/guard`).

**As built (one snapshot a session, 14 December 2026; ar-f3zoctvu).**
A review of PR 486 replaced a session's policy with allowed commands:
it committed its own `.aries/guard.yaml` with `git hash-object` and
`git update-index`, moved `refs/remotes/origin/main` to that commit
with `git update-ref`, and piped its session's id to `aries prime
--hook`, which took the snapshot again from the moved ref.

- **Taken once.** `prime --hook` takes a session's snapshot only when
  the session has none, as the guard's own fallback (`ensureSnapshot`)
  already did: one already there is left as it is, byte for byte, pin
  of origin included, whatever `origin/main` holds now. When the kept
  snapshot does not load, `prime --hook` says so at the session's
  start, as for one it takes (§6). Anything at the path counts
  (`os.Lstat`, in `prime --hook` and in the guard's fallback alike), a
  link that leads nowhere included: one that cannot be read is kept,
  the guard fails closed on it, and `prime --hook` says "the session's
  snapshot cannot be read". `PinOrigin` no longer takes the earlier
  snapshot, whose pin this keeps whole.
- **A resumed session** keeps the snapshot of its first start, under
  the same session id. `prime --hook` sets a kept snapshot's time to
  now, so `SnapshotAge` counts from the session's last start and
  another session's prune does not take it mid-session; a policy merged
  since reaches it at its next new session, as §8 says.
- **Not built.** A new session still reads `refs/remotes/origin/main`
  as the checkout has it, with no fetch: an agent that moved the ref
  in one session changes the policy of the next session started in that
  checkout. Fetching at each start would put the network in the hook's
  path (§11). This repository's policy denies `aries prime --hook`
  (PR 486) and the built-in rule of §4 denies writes to the snapshot.
  (Built since: As built: the snapshot read from origin, below.)
- **Tests.** `TestPrimeHookKeepsSnapshot` (a snapshot there, even one
  that does not load, is left unchanged and named at the start),
  `TestPrimeHookMovedOriginKeepsPolicy` (the review's steps, after which
  the guard still denies what the session's policy denies),
  `TestPrimeHookKeepsUnreadableSnapshot` (a link to itself is left as
  it is and named) and `TestPrimeHookKeptSnapshotOutlivesPrune` (a
  kept snapshot older than `SnapshotAge`, primed again, outlives
  another session's prune), in `internal/cli`.

**As built (the snapshot read from origin, 14 December 2026;
ar-inxsd2uk).** The review of PR 495: a new session (a person's
`/clear`, a Codex fork, another worktree of the checkout, which shares
its refs) took its snapshot from `origin/main` as the checkout had it,
and git commands a policy allows move or shadow every local name of
it: `git update-ref`, `git fetch . +HEAD:refs/remotes/origin/main`, a
branch or a tag named `origin/main` (both resolve before
`refs/remotes`), `origin/HEAD` pointed at another branch with `git
symbolic-ref` or `git remote set-head` (which named the default
branch), and `git replace` of the commit itself. Denying each was
judged a list a review would always lengthen; the maintainer chose to
trust no local name (decided 14 December 2026).

- **The rule.** A snapshot's policy file is origin's as origin's
  server has it at the session's start, read by commit
  (`gitx.ReadRemoteFile`): `git ls-remote --symref URL HEAD` names the
  default branch and its commit; a commit the checkout lacks is
  fetched from the URL with a refspec that has no destination and
  `--no-write-fetch-head`, so git writes objects and no ref; the file
  is read by the commit's hash with replace refs off
  (`--no-replace-objects`, `GIT_NO_REPLACE_OBJECTS=1`). An agent can
  write objects, but not change what a hash names. git runs with
  `protocol.ext.allow=never`, no prompt and no input. URL is origin's
  url as `ReadOrigin` trusts it (below), the one the snapshot pins for
  pushes (As built: push to the origin); a url that begins with `-` is
  refused.
- **When the configuration is refused** (the review of PR 516; the
  maintainer decided to refuse, 14 December 2026). One `git config` an
  agent may run sent every later session to the copy below, an older
  policy, as if origin were away: a value that ends in `\` (`git config
  x.y 'a\'`), which `PushOrigin` refuses, or a setting that makes the
  read fail (`http.lowSpeedLimit 100000000`, `http.sslCipherList
  NONE`). A first fix refused a list of such settings; a second review
  found many more the guard allows that kill the read at once
  (`fetch.output`, `fetch.negotiationAlgorithm`, `core.compression`,
  `core.repositoryformatversion` and others), so no list can be whole.
  The maintainer decided to classify the failure instead (14 December
  2026):
  - `guard.ReadOrigin` is `PushOrigin` with what it refuses named (the
    file and the setting, through `originURLWhy` and `pushScan`): what
    could send origin elsewhere or hide a setting from the guard's
    reader. It refuses nothing only because it could break the read.
  - A remote named for origin's url. git takes a url it is given as a
    remote's name first, so `[remote "URL"]` gives a read of URL its
    own url (a redirect), `uploadpack` (a command run) and proxy: a
    fourth review read another repository's HEAD and ran `touch
    PWNED` that way, with `ReadOrigin` trusting the url. `pushScan`
    refuses every `remote.NAME.*` whose NAME holds a `/` or a `:`, in
    the checkout's, the user's and the system's files, and
    `pushOrigin` a `remote.origin.url` with neither (a word that could
    name another remote); `gitx.ReadRemoteFile` itself refuses, before
    any read (`remoteNamedFor`, a `ConfigError`, which is Broken), a
    remote whose name is the url as `git config --get-regexp` lists it
    from every configuration file, include and variable git reads (a
    listing that fails, git's exit other than 0 or 1, is refused too),
    and, for a url with no `/` (one git could take for a remote's
    nickname, as `git@host:repo.git`), anything at `remotes/URL` or
    `branches/URL` in the repository's common git directory: git's
    legacy remote files, which `git config` does not list, and which a
    fifth review used to read another repository.
  - What this refuses that a person may have: a remote named with a `/`
    (`alice/fork`), an origin that is a bare relative word (`aries.git`)
    or a UNC path with no `/`. The session's first line names it; the
    fix is to rename the remote (`git remote rename alice/fork
    alice-fork`) or give origin a url or path with a `/`
    (docs/agents.md, docs/claude-code-setup.md).
  - A failed read is classified (`gitx.Classify`), failing closed. A
    failure after origin answered the ls-remote (no default branch, a
    branch that moved, a commit the file cannot be read from) is
    Unusable. A fetch that ran out of time after the ls-remote answered
    is Slow: a configuration could slow it on purpose, so it takes no
    copy, but the line does not blame the configuration. Any other
    failure of the ls-remote or the fetch is read again with no
    configuration at all (`gitx.ReachesRemote`): a `git ls-remote` of
    the same url, from an empty repository made with no template
    (`--template=`) in a temporary directory and removed after, with
    `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL` the null device, no
    `GIT_CONFIG_*`, repository, `GIT_TEMPLATE_DIR`, `GIT_SSH*` or
    `GIT_PROXY_COMMAND` variable, and ssh as `ssh -F /dev/null -o
    BatchMode=yes -o StrictHostKeyChecking=no -o
    UserKnownHostsFile=/dev/null`, so that a host that answers is
    reached whoever it is (the null file is written `/dev/null` on
    every system: Git for Windows's ssh is MSYS's, which reads that
    name, and could read `NUL` as a file). That read reaches origin
    unless the context ends it or git says it could not connect (a name
    or a proxy that does not resolve, a connection refused, reset,
    closed or timed out, a proxy's CONNECT that fails, a TLS or ssh
    handshake that fails: `unreachedLines`); anything else, refs, a
    refusal of credentials, a 404, "repository not found", a path that
    is no repository, is an answer, and the configuration broke the
    read (Broken). Where it does not reach origin, origin is away
    (Unreached) only if the configured read also ran out of time or its
    own words say it could not connect; otherwise it is Broken. The
    probe cannot reach what the checkout's own ssh can (a `Host` alias,
    ssh on port 443, a `ProxyJump`), and without that second test any
    setting that broke the configured read of such an origin would pass
    for an origin that is away (the fourth review of PR 516). Only
    Unreached takes the copy below.
  - Both reads run with `GIT_TERMINAL_PROMPT=0` and `LC_ALL=C`, with no
    `LANG`, `LANGUAGE` or `LC_MESSAGES`, so that the words read are
    git's English ones (`quietGitEnv`). The configured read keeps a
    person's askpass program (`GIT_ASKPASS`, `SSH_ASKPASS`,
    `core.askPass`), through which an editor's terminal gives a private
    origin's credentials; it is held by its bound. The probe drops
    `GIT_ASKPASS` and `SSH_ASKPASS` and sets
    `SSH_ASKPASS_REQUIRE=never`, since `GIT_TERMINAL_PROMPT=0` does not
    stop them, and one that waits on a window held the probe past its
    bound (the third review of PR 516).
  - The configured read has 2.5 s (`originReadTimeout`), and the probe
    a time of its own, 1.5 s (`originProbeTimeout`), from the hook's
    context, not what the first read left, which its git's 1 s
    `WaitDelay` could have spent (the fourth review).
  - So what a CI checkout sets (actions/checkout's
    `http.https://github.com/.extraheader`, `protocol.version 2`) or a
    person needs (`sslCert`, `cookieFile`) is refused only when it does
    break the read. `PushOrigin`'s own refusals stand; of them,
    `http.sslVerify` is now refused unless plainly true, since git reads
    an empty value, a quoted false and `false # comment` as false.

  Where `ReadOrigin` refuses, or the read is Broken, Slow or Unusable,
  the session takes no copy: its snapshot is `guard.RefusedPolicy`,
  which over the built-in denies denies every write to a file in the
  checkout (`path: ["**"]`: the file tools, a redirect, `cp`, `mv`,
  `rm`, `touch`) and every `git push`, and its first line says so and
  why: the setting not trusted, git's failure quoted (ssh's
  "Permission denied (publickey)." over git's line that names no
  cause), origin too slow, or its answer, for a person to repair
  before a new session. The fixed text is short and git's words are cut
  to fit the line's 240 bytes before they are quoted (`fitQuote`), so
  the quote is never dropped. Reading, building, testing and git commands
  that change tracked files (`git apply`, `git checkout -- FILE`, `git
  restore`, local commits) stay as the built-in rules leave them: the
  path rule holds the file tools and the commands the guard follows,
  not git's own writes. (Since As built: git's paths, below, the path
  rule holds the paths `git checkout -- FILE`, `git restore` and `git
  rm` name too, and `git apply` cannot be read; commits, merges and
  switches of branch stay as they were.) A guarded checkout with no `remote.origin.url`
  is refused the same way (the maintainer kept this, 14 December 2026),
  where before it had the built-in denies alone.
- **When origin is not reached** with no configuration either: the
  session never falls back to the local
  ref, since an agent that can break origin could then pick the policy.
  It takes the copy last read from origin for the checkout, kept as
  `guard/origin/HASH.yaml` under the data directory (`guard.Verified`,
  `guard.VerifiedPath`: HASH names the repository's common git
  directory, so every worktree of a checkout shares it), which the
  built-in rule of §4 denies writes to as it does the snapshots, and its
  first line says so, with when the copy was read and why origin was
  not, git's words quoted (`safetext.Outside`). The copy records the
  url it was read from, and one read from another url is not taken
  (`ReadVerified`). With none, only the built-in denies apply, and the
  line says that. Each successful read replaces the copy, a policy
  removed upstream included. A copy is not pruned: there is one for
  each checkout.
- **Bounded.** On Unix each git the read runs starts in a process group
  of its own, which the bound's end kills whole (`ownGroup`), so an
  ssh or `git-remote-https` it started does not outlive it; elsewhere
  the bound kills git and waits at most 1 s more for its output.
- **The dispatcher** reads a run's policy the same way
  (`ExecGit.Policy`; since ar-h4nr66as `ExecGit.Pin` and `ReadFile`,
  the policy, the base and the model labels from one commit:
  dispatcher.md §9, As built: inputs read from origin), at the url `ReadOrigin` trusts in the
  dispatcher's environment, bounded at 20 s for the first read and 10 s
  for the probe (about 32 s at worst, with each git's 1 s `WaitDelay`); a run whose configuration is refused, naming the setting, or
  whose read fails does not start, as one with no policy file does
  not, and its error says which failure it was, as `gitx.Classify`
  finds it. Its base branch came from the local `origin/HEAD` until
  ar-h4nr66as, which reads it from the same commit.
- **A gap narrowed.** A write to `~/.ssh/config` (a `Host` entry for
  origin's host) could still redirect the configured read of an ssh
  origin, and its pushes. It predated this change, and ar-hrn7y4gf
  denies the writes under `~/.ssh` the guard can read (As built: push
  to the origin, writes under `~/.ssh`); a program it does not read,
  and the commands ssh's own options run, remain beyond it.
- **Not changed.** `aries doctor` still reads the checkout's
  `origin/<default>` for its check of the policy against an agent's
  needs, which decides nothing the guard allows. A session's snapshot
  is still taken once (As built: one snapshot a session), and the
  network is only at its start (§11, As built: the network at a
  session's start).
- **Tests.** `TestReadRemoteFile` (`internal/gitx`: every local route
  above moved at once, a branch named, a branch and a file origin
  lacks), `TestReadRemoteFileFetches` (a commit the checkout lacks is
  fetched and no ref, `FETCH_HEAD` included, changes),
  `TestReadRemoteFileUnreachable` (a missing origin, a url that is an
  option, `ext::`, and an origin that accepts and never answers, bounded
  by the context); `TestPrimeHookNewSessionReadsOrigin` (`internal/cli`:
  the review's steps, a permissive policy committed and each route
  taken, then a new session id, and the guard still denies) and
  `TestPrimeHookOriginUnreachable` (an origin served by `git
  http-backend` that then resets every connection, with a copy, shared
  by a worktree; a refused port without one; and a hung one, which the
  start waits for no longer than the bound),
  `TestPrimeHookRefusedConfiguration` (`x.y 'a\'`, `fetch.output`,
  `core.compression` and `core.repositoryformatversion`, set after a
  session that kept a copy, then a new session: no copy, the line names
  the setting or quotes git, `compression` among its words, and writes
  by Edit, Write and a redirect and a push are denied),
  `TestPrimeHookCheckoutSettingsAllowed` (actions/checkout's
  extraHeader and `protocol.version 2` with an origin that answers: its
  policy, no line), `TestPrimeHookCredentialsRefused` (an origin that
  answers 401: refused, no copy), `TestPrimeHookSlowFetch` (the
  ls-remote answered, the fetch held past the bound: refused, the
  configuration not blamed), `TestPrimeHookUnusableAnswer` (origin's
  HEAD names no branch: refused, saying so),
  `TestPrimeHookConfiguredReadTimesOut` (the checkout's `core.askPass`
  waits against a 401 until the first read's bound: the probe, with
  its own time, finds origin, and the configuration is blamed),
  `TestFitQuote` (hostile escapes, invalid UTF-8, a multibyte rune at
  the cut, quotes: one safe line, the quote whole) and
  `TestPrimeHookVerifiedCopyReplaced` (a policy changed upstream, then
  removed, is what the next start without origin takes);
  `TestReachesRemote` (an origin that answers, one that refuses
  credentials with 401 or 403, a 404, a path that is no repository, a
  port that resets and one that never answers),
  `TestReachesRemoteEnvironment` (an askpass that waits, with a 401;
  German; and a rewrite of the url in `GIT_CONFIG_GLOBAL`, `HOME`,
  `XDG_CONFIG_HOME`, `GIT_CONFIG_SYSTEM`, `GIT_CONFIG_COUNT`,
  `GIT_CONFIG_PARAMETERS` and `GIT_TEMPLATE_DIR`, none of which the
  probe reads), `TestFailureLine`,
  `TestReadRemoteFileRemoteNamedForURL` (a `[remote "URL"]` with its
  own url and upload-pack: refused before any read, nothing run; it
  reads the other repository without the check),
  `TestReadRemoteFileRemoteNamedElsewhere` (the remote from
  `GIT_CONFIG_COUNT`, an included file, and the legacy `remotes/URL`
  and `branches/URL` files for `git@origin.invalid:aries.git`; without
  the legacy check the first of those reads the other repository),
  `TestClassify` (each
  case, and a configured read that broke where the probe cannot
  connect: Broken), `TestClassifyHostAlias` (a host alias only the
  checkout's ssh knows, and `core.compression 99`: Broken) and
  `TestReadRemoteFileKillsTransport` (an ssh that never answers, the
  checkout's `core.sshCommand`, is gone once the read returns; it
  fails without `ownGroup`), in `internal/gitx`; `TestReadOrigin`
  (what is refused, named, what is not, and the user's file), the
  `sslVerify` cases of `TestPushOrigin`, `TestVerified` (a copy for
  another url refused),
  `TestVerifiedPath`, `TestRefusedPolicy` and
  `TestHookOutsideRepository`'s writes to a verified copy, denied
  (`internal/guard`);
  `TestExecGitPolicyFromOrigin` (`internal/dispatch`: shadowed refs,
  a configuration that breaks the read, an answer that cannot be used
  and an origin away, each named).
  The tests of
  the snapshot that faked origin with `git update-ref` now push to a
  bare repository that is the checkout's origin (`publishOrigin`).

**As built (the project's path denies from another repository, 14 December
2026; ar-z4nyvf64).** A call whose directory is in another git
repository than the session's project (`git init /tmp/x` and a `cd`
there) was decided against that repository's top alone, so a write to
the project's `.mcp.json` or `.aries/guard.yaml` from it met no path
rule, though the same write from outside any repository is denied
(above). Now, when the project's top (the hook's `-C DIR`, else
`CLAUDE_PROJECT_DIR`, as for a call outside any repository) differs
from the call's and the project uses the guard, the call carries it
(`Call.ProjectTop`). A write to a file, or the removal or move of a
directory that holds one (the project's top or a directory above it
included), is tested against the call's own top as before and then
against the project's, with the same physical paths and, where the
file system ignores case, the same folding: the session's path denies
and the policy file's rule deny there, by the file tools, a redirect
or a file argument.

- **Added to the call's own rules, never in their place.** The test
  against the call's top always runs, so a project nested in the call's
  repository (`CLAUDE_PROJECT_DIR` a worktree under it) loses none of
  the repository's denials. The project's rules add only denials: what
  the call is allowed, and its other asks, are its own repository's.
- **A real linked worktree of the project.** A path in the call's top,
  when that top is in the project's and is a linked worktree of it as
  `git worktree add` makes one (its `.git` file names the project's
  common git directory's `worktrees/NAME`, whose `gitdir` names the
  worktree back), is tested against the project's policy file alone:
  the project's `.claude/**` would otherwise refuse every write in a
  worktree under `.claude/worktrees`. Any other nested `.git`, a
  directory or a forged file, exempts nothing: `mkdir .aries/.git` and
  a `cd` there still meet the project's rules. A linked worktree is
  made of the project's git directory, so that directory is built in
  for the call too (`gitPaths`): the project's `.git`, the git
  directory a `.git` file names and the common directory, whatever the
  policy lists. A write there (`.git/config`, a hook, a
  `worktrees/NAME/gitdir`), a `git init --separate-git-dir` into it and
  a `git worktree add` into a denied path are refused, so a worktree of
  the project cannot be forged or added where its rules deny; `git
  worktree add` checks every word after `add` that is not an option, so
  the value of `-b`, `-B` or `--reason` cannot stand in for the path.
  A `.git` made under a path-denied directory is refused where it is
  made: below.
- **The policy file is the project's** whatever the nearer top.
- **The policy is the session's.** The path patterns are the session's
  snapshot's, as for a call outside any repository; with `--global
  --dir`, a session started in another guarded repository has that
  repository's snapshot, whose patterns then apply to DIR too. They
  only add denials there; the policy file's rule is built in.
- **Tests.** `TestHookOtherRepository` (`internal/guard`): from a
  second repository, the project's path denies and its policy file by
  the file tools, a redirect and `rm`, `rm -rf` of a directory holding
  them and of the project's top, a path in another case, the snapshot,
  a headless run, no snapshot, a project that does not use the guard,
  the project named by `-C DIR`, a real linked worktree under the
  project's top, a nested `.git` directory and a forged `.git` file,
  a project nested in the call's repository; with a policy that lists
  no `.git/**`, writes to the project's git directory from another
  repository and from a nested repository that is no worktree, and the
  steps of a forged worktree; and `git worktree add -b`, `--reason` and
  `--orphan` into a denied path.

**As built (a `.git` made under a denied path, 14 December 2026;
ar-62hcgmxu).** A directory with a `.git` is a top of its own, so a
`.git` made in a directory the session's rules deny, or in one that
holds a denied path (`$PROJECT/.aries`, which holds the policy file),
moved the nearer top there. The project's rules still applied from it
(above), but the `.git` itself was not refused. Now a write whose path
has a `.git` in it is refused when the directory that `.git` is in is
denied, or holds a denied path, by the call's own top's rules or the
project's (`gitUnderRule`, after the other path rules, so their
denials still name themselves). That covers the file tools, a
redirect, `touch`, `cp`, `mv` and `ln`, and `mkdir`, which the guard
now reads for an operand with a `.git` in its path alone: any other
known `mkdir` operand is read no more than before. A `mkdir` operand
not known before the command runs is read by its path's parts after
brace expansion (`mayNameGit`): it makes the command one the guard
cannot read, which a person is asked about, where a part could be
`.git`: a brace list with `.git` among its words, a glob whose text
says `git`, or an expansion joined to text in one part that could
make `.git` (`.g$(echo it)`, `.${E}git`, `"$d/.git"`). An expansion
that is a whole part (`$OUT/bin`, `build/$NAME`, `$(go env
GOCACHE)/x`), a brace list or a glob of other names (`build/{a,b}`,
`build/*`) is not read, so ordinary `mkdir` asks no one: a parameter
whose whole value is a `.git` path is the residual, as for a quoted
one. More than 64 words from brace lists cannot be read. Operands
`xargs` gives keep that reason. git's own routes check the `.git` they
make (`madeGit`): `git init` with or without a directory (and with
`--separate-git-dir`, which still makes a `.git` file), `git clone`
and `git submodule add` into a directory or into the one the URL
names, `git worktree add`, and `GIT_DIR` or `GIT_WORK_TREE` set for a
`git init` or `git clone` in front of it, through `env` or through a
wrapper such as `command` (`checker.gitEnvDirs`), read as the
directory git makes its repository in. One exported or set with no
command earlier in the line is not followed, and the `git init` or
`git clone` after it cannot be read. Nor can `git submodule update
--init` or `--recursive`, which clones into the paths `.gitmodules`
names, or `git submodule--helper`, which the guard does not read.
Relative paths are read from
the directory `-C`'s values lead to, not the session's, which also
corrects `git -C DIR clone URL .`, before read as the session's
directory. After a `cd` the guard counts every directory the command
may be in, the one it started in included, so a `git init` or `git
clone` with no directory is refused if any of them is denied or holds
a denied path. The guard's data directory holds its snapshots, so a
`git init` with no directory in the home directory or any directory
above the data directory is refused, with or without a `cd`, unless
that directory already has a `.git`. A `.git` already there is not
made: `git init` in an existing repository is allowed as before. The
directory a repository is cloned into under a directory that only
holds a denied path (`git -C .aries clone URL`, which makes
`.aries/r`) holds none, and is allowed. A write to another repository's
denied path from the project is not the project's to refuse, as
before.

- **Tests.** `TestHookGitUnderDenied` (`internal/guard`): every route
  above, from the project, from another repository and from the
  directory itself, into the project's path-denied directory, its
  directory that holds the policy file, the other repository's
  path-denied directory, and a directory of each that no rule denies.
  `TestHookGitUnderUnread`: `mkdir` with a brace list of `.git`, a
  glob that says `git`, a substitution, a backquote or a parameter
  joined to `.git`, `xargs`, `git submodule update --init` and
  `--recursive`, `git submodule--helper`, and a `git init` or `git
  clone` after an `export` or a lone assignment of `GIT_DIR` or
  `GIT_WORK_TREE`, are not allowed; `mkdir -p` of a quoted or unquoted
  parameter or substitution that is a whole part of the path, a brace
  list and a glob of other names are. `TestMayNameGit`: the reading of
  such an operand, nested brace lists and the cap included.
  `TestHumanish`: the directory `git clone` names for a URL, a host's
  without its port included.

**As built (git's paths, 15 December 2026; ar-th2cverr).** The file
arguments note above left git's own commands that change the work tree
beyond the guard's reach, and under the starting file's `run: git`
allow they had become the cheapest way past the path rules: `git rm
.mcp.json`, `git checkout -- .aries/guard.yaml`, `git restore`, `git
mv`, `git apply`, and `git -C SNAPSHOT rm s.yaml` were allowed headless.
Now the subcommands that change the work tree at paths their arguments
name are read as `cp` and `rm` are (`gitWorkPaths`,
`internal/guard/gitfiles.go`, called from `gitWrites`): each path goes
through the same check (`changes`) against the snapshot, the policy
file, the `path:` rules and git's own files, a directory that holds one
of those included, and the same verbs name the denial. Relative paths
are read from the directory `-C`'s values lead to (`git -C internal rm
../.mcp.json`); `--git-dir` and `--work-tree` stay denied. It is read
through wrappers, `sh -c` and `find -exec`; paths `xargs` adds, a path
not known, and a relative one after a `cd` are unreadable.

- **The subcommands** (the maintainer's decision, 15 December 2026), and
  the arguments read as paths, past the options that take a value:
  `git rm` every pathspec, removed, with a directory that holds a
  protected path (skipped with `--cached`, `-n` or `--dry-run`); `git
  mv` its sources and destination as `mv`'s (skipped with `-n`); `git
  checkout` with `--` the pathspecs after it, written, the word before
  it a commit; with no `--`, every word that is not an option, since git
  takes the first for a branch or a commit only when it is one, which
  the guard cannot see (`git checkout main` reads `main` as a path and
  is allowed); with `-b`, `-B` or `--orphan` only the pathspecs after
  `--`; `git restore` every pathspec (skipped with `--staged` and no
  `--worktree`); `git clean` every pathspec, removed, or with none the
  directory git runs in (skipped with `-n`); `git checkout-index` each
  path, and with `-a` the directory git runs in; `git merge-file` its
  first file (skipped with `-p`); `git worktree remove` its directory
  and `git worktree move` its source and destination, as `rm -r`'s and
  `mv`'s. `git apply` and `git am` write the paths their patch names,
  which the guard does not read, so they are unreadable, except `git
  apply --cached` and `--check`, `--stat`, `--numstat` or `--summary`
  without `--apply`, and `git am --abort`, `--quit` and
  `--show-current-patch`; `--unsafe-paths` and `--directory` are
  denied as before.
- **Pathspecs.** One with magic (`:(top)x`, `:!x`, `:/`), one read
  from a file (`--pathspec-from-file`, `checkout-index --stdin`), and
  every pathspec of a command under `--icase-pathspecs`, `-c
  core.ignoreCase`, or `GIT_ICASE_PATHSPECS`, `GIT_DIR` or
  `GIT_WORK_TREE` set for it (in front of it, through `env`, or exported
  earlier in the line; `checker.gitPathEnv`) are unreadable. A pathspec
  with a wildcard (`*`, `?`, `[`, `\`), which git matches across `/`, is
  read as the directory before its first wildcard, as a directory that
  holds whatever it matches (the maintainer's choice over unreadable):
  `'docs/*.go'` is read as `docs` and allowed, `'*.json'` as the
  directory git runs in and denied at the top, `'internal/x*'` as
  `internal`, which holds `internal/release/keys.go`, and denied. Under
  `--literal-pathspecs` or `--noglob-pathspecs` a pathspec is the path it
  names.
- **Not read** (the maintainer's decision): the commands that move the
  whole tree to a commit's or a stash's contents, `git switch`, `git
  checkout BRANCH`, `git reset --hard` (and `--merge`, `--keep`), `git
  merge`, `git pull`, `git rebase`, `git cherry-pick`, `git revert`,
  `git stash pop` and `apply`, `git read-tree -u` and `git
  sparse-checkout`. Their paths are in commits, not in their arguments;
  reading them would mean running git in the guard, which runs nothing,
  or making the everyday merge of `origin/main` unreadable. A stash
  holds work-tree changes the guard already read when they were made.
  The limit this leaves: a commit or a stash made with git's plumbing
  (`hash-object`, `mktree`, `commit-tree`, `stash store`), which writes
  no work-tree file, then checked out, merged, reset to or popped. `git
  reset` with paths changes the index alone. An alias (`git co`) is not
  read, as before.
- **False denies**, accepted: `git checkout .`, `git checkout -- .`,
  `git restore .`, `git clean -fd` or `-fdx`, and `git checkout-index -a
  -f` at the top, which holds the policy file and every anchored path
  rule, are denied as `rm -rf .` is, with the fix "name the other files
  in it instead"; so is one of a directory that holds a protected path
  (`git restore internal`) and a wildcard pathspec read as one; `git
  checkout BRANCH` where the branch's name is a protected path's; and
  every `git apply` and `git am` in a headless run (asked in a Desktop
  session). `TestDecideGitPaths`'s `git checkout-index -a -f` and `git
  apply x.patch` went from allowed to denied with this note.
- **Tests.** `TestDecideGitFileArguments` holds each subcommand, the
  forms each skips, `-C` and `-C` chained, the pathspec forms above, the
  variables, wrappers (`env`, `sh -c`, `timeout`), `xargs`, a `cd`, and
  the whole-tree commands left allowed; `TestDecideGitFileArgumentsReason`
  the verbs; `TestRefusedPolicy` `git checkout -- FILE` and `git rm`
  denied where origin's configuration is refused; `FuzzDecide` seeds
  each subcommand.

**As built (glab, 17 December 2026; ar-p7uswwem).** glab's built-in
denies, docs/design/gitlab.md §7, in `internal/guard/glab.go`, which
touches neither `ghrepo.go` nor `ghapi.go`:

- **Word rules** (`builtinDeny`): `glab mr merge`, `glab mr approve`,
  `glab api` (no allowance for reads, unlike `gh api`), `glab alias`,
  `glab repo create` and `glab repo fork`, with glab's aliases read from
  its source: `glab mr accept` (mr merge's) and `glab project create`
  and `glab project fork` (`project` is repo's). `builtinOptions` gains
  `"glab": {"-R", "--repo"}`, so `glab -R P mr merge` is read as a
  merge. The coarse copy gains each as `Bash(glab … *)`, nine rules.
- **The origin** is `Call.GitLab`, read by `GitLabOrigin` from the
  checkout's origin url as host and full path, `HOST/GROUP/…/PROJECT` in
  lower case, whatever the host, the host without a user or a port:
  https, http, ssh and scp-like urls, two path segments or more, each
  of letters, digits and `. _ -`. It reads the configuration as
  `Origin` does, so an include or an `insteadOf` (other than GitHub's
  scheme rewrites) gives none, and then every `-R` is denied.
- **-R and --repo, and mr create's --head (-H) and --target-project**
  are held to the origin's project. A URL (https, ssh or scp-like) must
  name its host and path. A path is read as glab reads it, against its
  default host. That host is `GITLAB_HOST`, `GITLAB_URI` or `GL_HOST` in
  the session's environment. Without them, in a checkout, it is the base
  remote's host (glab's `NewFactory`), which is origin's when origin is
  the only remote. So `group/sub/project` is the origin's on any host.
  `gitlab.com/GROUP/PROJECT` and `HOST/GROUP/PROJECT` count too, the
  first because glab always reads gitlab.com as a host, the second where
  HOST is the default host. A first segment with a dot or a colon is
  taken only as that host. Anything else, a project's number among them, is
  denied, with the fix to give the project's full URL. The words are
  read as pflag reads them (joined short options, `-R=x`, `--repo=x`). A
  word not known before the command runs is denied only where it is
  written as one of these options (`-R"$X"`, `--repo=$X`, `--re$X`), or
  as a URL (`"https://host/$G/p/-/merge_requests/1"`), or is such an
  option's value. A word that begins with an expansion (`glab mr create
  --title "$T"`, `glab mr view "$MR"`) is allowed.
- **A URL among the arguments** (with a scheme, or scp-like) must be the
  origin's project or a page of it (`/-/merge_requests/N`, the older
  `/merge_requests/N`). A URL is a word with no space that begins with a
  scheme, or an scp-like `[USER@]HOST:PATH`; text with a URL in it, such
  as a description, is not one. An `OWNER/REPO` is held to the origin
  only as the first argument after `glab repo` or `glab project`'s
  subcommand (`glab repo view P`), and `-b` or `--branch`'s value there
  is a branch's; elsewhere it is a branch's name (`glab mr view
  feature/x`). A job's name with a colon (`glab ci trace
  build.linux:amd64`) is not read as scp-like, which needs a user, or a
  host with a dot and a path.
- **Variables.** A glab command is denied, as `ghEnvRule` denies gh,
  when the same command sets, exports or loops over a variable that
  moves glab: any that moves gh (`ghRepoVar`, a remote's change, `set
  -a`), and `GITLAB_*` (`GITLAB_HOST`, `GITLAB_REPO`, which glab reads
  in place of -R, and the tokens), `GL_*`, `GLAB_*`, `CI_*`
  (`CI_JOB_TOKEN`) and `OAUTH_TOKEN`. With `GITLAB_REPO` set in the
  session's environment, a glab command must name the origin's project
  with -R, except the commands that read no project (`glab auth`,
  `version`, `config`, `completion`, `check-update`, `help`). With
  `GITLAB_HEAD_REPO` set there, which `glab mr create` reads in place of
  `--head`, mr create must name the origin's project with `--head`.
- **Known gaps.** The guard is a net for an agent's mistakes, not a
  boundary against an agent that sets out to get past it (the
  maintainer, 17 December 2026). These routes are left open, and named
  here:
  - A variable that holds an option or a URL (`X='-R other/p'; glab mr
    view $X`, `glab mr view "$URL"`), or a project (`glab repo view
    "$P"`).
  - glab's choice of a base remote other than origin in a checkout with
    several. glab then reads a bare path against that remote's host, and
    acts on that remote's project with no -R. No twin of `RepoOthers` is
    built (ar-tku7cfkg).
  - A -R URL on the origin's host with another port
    (`https://host:8443/group/project`) is taken for the origin's: the
    guard compares hosts without their ports.
  - No twin of `ghKnown`: no argument is read to a shape. A word after
    an option that takes a value is read as an argument, so a
    description that is one URL alone, of another site, is denied.

- **Tests.** `TestDecideGLab` holds each row of gitlab.md §7 through
  options, wrappers, compound commands and a program's path, and also
  nested and dotted origins, each form of -R and of a URL, the default
  host by variable, mr create's options, and the variables set on the
  command, exported, looped over and in the session's environment.
  `TestDecideGLabFix` holds each fix, `TestGitLabOrigin` the origin's
  forms, and `TestCoarse` the coarse copy.

**As built (env's assignments with a value not known, 17 December 2026;
ar-rwejvgwq).** `env NAME=VALUE cmd` reads NAME when VALUE is not
known before it runs, as `NAME=VALUE cmd` does: `env RSYNC_RSH="$X"
rsync a h:b`, `env GIT_SSH_COMMAND="$X" git push` and `xargs -I{} env
RSYNC_RSH={} rsync src h:dst` are denied by the rule on the name, under
both policies, where before env's options stopped at the first word not
known and the command was unreadable. A word is an assignment when
`NAME=` is written out before its first expansion, glob or brace list;
quotes do not matter to env. What stays as it was:

- **A value not known** is not read: where no rule on the name denies
  it (`env FOO="$X" ls`), the command stays unreadable under a policy
  file and undecided built in, since an expansion the shell splits may
  make words of the command. `FOO="$X" ls` in front of a command is
  unchanged too. With no command (`env FOO="$X"`), env prints the
  environment and is denied, as `env FOO=x` was.
- **An expansion in front of the assignments** (`env "$X" NAME=V cmd`)
  may be one of env's options (`-S`, `-u NAME`), and one in front of a
  name (`env "$V"NAME=V cmd`) makes another name: both stay
  unreadable.
- **Tests.** `TestDecideEnvUnknownValue` holds each form to the decision
  of the same assignment in front of the command, the forms through
  xargs to the rule, and the forms above to their earlier decision.

**As built (a wrapper's option value that may split, 17 December 2026;
ar-2dyvn6zd).** A wrapper's option that takes its value as the next
word read that word as one, though the shell may make several of an
unquoted expansion, glob or brace list not known before the command
runs, and the wrapper then reads the words after the first as more
options or as the command it runs: with `X='A GIT_SSH_COMMAND=cmd'`,
`env -u $X git push` unsets `A` and runs git with a variable the guard
never saw, and it was allowed under the starting file. Now such a value
(`Word.Split`) makes the command unreadable, for every wrapper the
guard reads by its options (`env`, `exec`, `time`, `timeout`, `nice`,
`stdbuf`, `ionice`, `flock`, `watch`) and for `xargs`'s options (`xargs
-P $X echo hi`, with `X='1 sh -c CMD'`, runs a shell). What stays as it
was:

- **The rest is still checked** as written, so a rule that denied the
  command still does: `env -C $X git push` is denied by the rule on a
  push after a `cd` under both policies, and `xargs -n $X git push` by
  the push rule's flags.
- **A quoted value** (`env -u "$X"`, `nice -n "$N"`) is one word, and
  a known one is read: both keep their decisions. A value attached to
  its option (`-n$X`, `--adjustment=$X`), a wrapper's operand not known
  (`timeout $X cmd`, `flock $X cmd`) and an option of a policy file's
  `wrappers:` not known were unreadable already, quoted or not.
- **Tests.** `TestDecideWrapperSplitValue` holds each wrapper's
  options with a value that may split to unreadable under the starting
  file and to never allowed built in, the forms a rule denied to their
  denial, and quoted and known values to their decisions.

**As built (default expansions and namerefs, 17 December 2026;
ar-pqrdkmvz).** Two ways of setting a variable were not read as
setting it, and each exported a held one in bash with the guard
allowing it: a default expansion, `${VAR:=word}` or `${VAR=word}`
(`set -a; : ${RSYNC_RSH:=sh}; rsync a h:b`), and a nameref
(`declare -n r=RSYNC_RSH; export r=sh`). The parser now records every
default expansion it reads, wherever it stands (`Script.Defaults`; an
array's `${VAR[i]:=…}` sets `VAR`, and a `~` in the word makes its
value not known), and the checker holds each to the rule of
`VAR=word`: `identity`'s, with git's program variables
(`GIT_SSH_COMMAND` and the rest), `RSYNC_RSH`, `RSYNC_CONNECT_PROG`
and the identity variables, and the notes of a `GH_`/`GIT_` variable
for gh and push. Setting a variable is checked whether or not it is
exported, so `set -a` needs nothing more. For namerefs, the checker
first reads every `declare`, `typeset` or `local` whose flags hold `n`
(`-n`, `-rn`; `+n` takes the attribute away), or may (a flag word not
known: one that could begin with `-` or `+`; a word that begins
`NAME=`, `NAME+=` or `NAME[` is an assignment), anywhere in the line,
and records the
variables each name may refer to, in any order, since a loop can set
a name before the line's declaration of it. Every later setting of
the name, by an assignment, `export`, `declare`, `read`, `printf -v`,
a `for` loop or a default expansion, is then checked as a setting of
each of those variables too, following a chain of namerefs up to
eight; the declaration itself sets no variable it names. A nameref
whose variable is not known (`declare -n r="$1"`, or `declare -n r`
given its variable later), and a declaration surely of a nameref whose
name is not known, are denied as uncertain by the built-in rule
`namerefRule`. Neither `set -a` nor `declare -n` is denied by itself.
An indirect `${!x:=…}` was already denied as an expansion of a
variable another names (the secrets rule), and a here-document that
holds `${` is not read at all. A declaration with a flag word not
known is also denied by the secrets rule, since the word could be
`-p`, which prints the environment. Known gaps: `unset -n r`, which
makes `r` an ordinary variable again, is not followed, so a later
setting of `r` is still checked as one of its old variable, which only
denies more. `TestDecideDefaultsAndNamerefs` holds
each form, under both policies, to the variable's rule, and
`TestParamDefault` the parser's reading.
