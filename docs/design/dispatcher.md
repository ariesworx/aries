# The client-side dispatcher

Status: **design, 17 October 2026, accepted 19 October 2026**
(aries-w5aa37nf; decision 96 in [aries.md §14](aries.md#14-decisions)).
The loop is built: see **As built (20 October 2026)** at the end of
§12. The sweep's resume and rework are built, without merges under rule
4: see **As built (28 October 2026)** at the end of §8. The maintainer answered §14 on 19 October 2026,
and the answers are recorded there, with what they changed in the
sections they name. It draws on the five
research issues of the epic aries-hzuyf4mt: idle time (aries-5llpbo64),
the budget signal (aries-hkwmq25r), concurrent test runs
(aries-payigku6), the merge rule (aries-ssgn3lve) and headless runs
(aries-uyip3scn), and on the memories `dispatch` and `workflow`.

## 1. Why

A person-driven coordinating session in the Claude desktop app starts
sessions in waves of at most four. In the 26 hours measured (16 to 17
October 2026), about 15 had no agent known to be working: 8.7 in one
overnight wait for a merge decision, 5.5 between waves. PRs 239 and 241
sat conflicted with no session on them, and merged issues stayed open
until someone pulled. The desktop app starts a session only on the
user's own words, never from an automated turn, so a coordinator inside
the app cannot refill a slot unattended. A process outside the app,
starting headless runs, is the only way to keep slots full without a
person.

The dispatcher is that process: deterministic, no model in its loop
(Bearings decision 11), on one developer's machine, and small enough to
be replaced by Bearings (§12) without anyone relearning the workflow.

**A throwaway loop over parts that stay** (the maintainer, 19 October
2026). The loop of §2 is internal and experimental, and is removed when
Bearings' B0 takes it over. What it calls is built as permanent, tested
parts of Aries that Bearings reuses: `aries watch --events` (§3), the
locks `dispatch/runs/PRINCIPAL`, `dispatch/pause` and `pgtest/HOST` (§5, §11),
claim before launch (§4), the credential store (§11), agent principals
by role with grants bound to a session (§11), and the notices on a
standing issue (§12). Nothing that matters is written twice.

## 2. What it does, in one loop

```
wake (inbox item, run exit, default branch moved, fallback timer)
  → reconcile its runs with Aries and git (§9)
  → sweep after a merge, if the default branch moved (§8)
  → while a slot is free, the budget allows and nothing paused it:
        pick a ready issue (§4) → claim it → start a run under the lock (§5)
  → sleep until the next wake
```

It never runs `aries land`, never merges outside dispatch rule 4, never
pushes, and never touches the main checkout.

## 3. Wake-ups

| Source | How | Why |
|---|---|---|
| Inbox | One long-lived `aries --json watch`; `{"op":"resync"}` triggers a full reconcile | `gate.passed` (an issue it ran closed, or what is left), `gate.failed`, `claim.lost`, handoffs to its principal |
| A run's exit | `wait` on the child | The run handed off, failed or was stopped |
| The default branch | `git ls-remote origin refs/heads/main` every 5 minutes, and once at start | The maintainer's trigger for the sweep (§8); one ref, no fetch |
| Lock poll | `lock list` of the two locks every 90 seconds, only while the loop holds for `pause` or `slots` (As built, 20 October 2026) | A released pause, and a slot freed by another machine's run ending or its lease lapsing, are not events the watch delivers |
| Fallback | A timer of 20 minutes | Catches anything a missed event or a dropped connection hid |

Nothing polls faster than every 5 minutes, and only the one ref, except the lock poll while a hold lasts.

**A gap.** `aries watch --json` prints inbox items only. A close the
dispatcher's principal makes itself (a person's `aries close` under the
same key) sends it no inbox item, so it would wait for the fallback
timer. The protocol already pushes every issue event to a watch that
asks (`WatchArgs.Events`, which `aries tui` uses); a client-only flag,
`aries watch --events`, would expose it, with no protocol change. The
design works without it (cleanup within one fallback tick) and is faster
with it (Q4).

## 4. Picking work

From `aries ready`, in its order, the first issue that passes every
rule of the memory `dispatch`:

- **Model label.** `model:haiku`, `model:sonnet` or `model:opus` picks
  the run's model; an issue with none waits for a person (rule 1). Since
  14 December 2026 the labels are the project's `.aries/models.yaml`
  (As built, below).
- **Exclusions** (rule 2): the label `human`; type `epic`; an issue
  whose last handoff is `done` (it waits on the maintainer or on
  landing); and anything touching release signing, judged by its text
  naming `internal/release`, "release signing" or the release workflow,
  which holds it for a person rather than guesses (a bare `keys.go`
  is not a signing word: it also names `internal/server/keys.go`); and the label
  `waiting:maintainer`, which a design waiting on the maintainer's
  answers carries, so the rule is mechanical rather than read from
  handoffs (Q5).
- **Claim before launch.** The dispatcher starts the issue itself,
  under the session id it will give the run (`ARIES_SESSION` equal to
  the harness's `--session-id`), before launching. A second dispatcher
  that picked the same issue is refused `held` and moves on; a launch
  that fails releases the claim with a handoff saying why. The run's own
  `start`, from the same session, returns the claim it already has; the
  first slice confirms that with a test.

**As built: model labels (14 December 2026, ar-fkyoepi2).** The three
labels were fixed in code, each a Claude model, so a newer model had no
label and no other vendor's could be named. The maintainer asked for
labels that are vendor-neutral (27 October 2026) and decided the design
below on 14 December 2026.

- **The file.** A project's labels are `.aries/models.yaml`, committed
  beside the brief template and read once when `dispatch run` starts,
  as the default branch has it at `origin/BASE`, as the merge rule is
  read (`gitx.ShowFile`; the maintainer's decision, 14 December 2026):
  what a run may start is what was merged, never an edit in the
  checkout. No file there is the built-in table; a checkout with no
  `origin/BASE` is refused with the fix to fetch origin. (Since 15
  December 2026 it is read from origin's server, not `origin/BASE`, at
  start and from each wake's commit: §9, As built: inputs read from
  origin.) It is read
  (`internal/modellabels`) strictly: `version: 1`, then `labels:`,
  each `NAME: {harness: H, model: ID}`, with `capped: true` where its
  output counts toward the day's cap (below). `model:NAME` picks the run;
  `harness` names the harness that runs it, and only `claude-code` is
  accepted until a harness's slice adds its own (§10); `model` is the
  full id the run is started with and its brief records. A name is
  lowercase letters, digits, dots and dashes (32 at most); an id is
  lowercase letters, digits, dots, dashes and underscores (64 at most,
  never a leading dash), since it reaches the harness as one argument; at
  most 64 labels. The file is one YAML document, its version a whole
  number, and at most 64 KiB (read from the working tree, as the
  routine reads it, a regular file too, not a symlink). An unknown key,
  harness or malformed value refuses the run with the fix to correct the
  file by pull request; a file too large, with the fix to shrink or
  remove it. `--models` and
  `--labels` are read as written before the checkout is found, so a
  mistake in them is a usage error; their names are checked against the
  table once it is read. It is a file, not
  a server setting, so a change is a reviewed diff with no protocol
  change, and the routine below can propose one.
- **Without the file**, the built-in table is the three labels of
  before, with the same ids, and `dispatch run` says it uses them. This
  repository's file adds `model:fable`.
- **An unknown label is refused.** An issue that carries a `model:`
  label the table lacks is skipped by the rule `unknown-model`, whose
  fix is to add the label to the file or relabel the issue (before, it
  counted as no label). `--models` takes the table's names, and an
  unknown one is a usage error listing them. The sweep (§8) reads the
  same table.
- **On the merge floor.** The file decides which model, at what cost, an
  unattended run uses, so a change to it is held for a person whatever
  `.aries/merges.yaml` allows ([merges.md](merges.md), the floor). The
  product's floor now matches without regard to case, since a checkout
  on macOS reads `.Aries/Models.YAML` as the file.
- **The cap covers the labels marked capped.** A label may say
  `capped: true` (default false). The day's cap (§6) sums the output of
  every cost group whose model id contains `opus`, as before, and of the
  model id of every label marked capped, or that id with a dated
  snapshot's suffix (`-YYYYMMDD`) or a bracketed one (the maintainer's
  decision, 14 December 2026: Opus and Fable). This repository's file
  marks `opus` and `fable`, so `model:fable` is capped from its first
  run; the built-in table marks `opus` alone. Haiku and Sonnet stay
  uncapped, as before. The cap's value, 1.3M tokens, is unchanged, and
  bounds the capped models together. A cap of its own for each label is
  ar-rnrnmsoy.
- **The routine.** `internal/tools/modelscan`, run by the workflow
  `model-labels` (`workflow_dispatch` only; its `schedule:` is
  commented out for the maintainer to enable), reads each vendor's
  public page of model names (Anthropic, OpenAI, Google Gemini, xAI
  Grok), finds the model ids by a pattern per vendor, and writes a
  report of the ids no label names (to add), the labels whose ids their
  vendor's page no longer names (to retire), and what it could not
  check. What it could not check alone is no proposal: it is printed in
  the run's log, and joins the report only beside something to add or
  retire. The workflow opens one issue titled "Model labels: proposed
  changes", or updates the open one, and closes it with a comment once a
  run finds nothing to add or retire, with `issues: write` and
  `contents: read` alone; it changes no file. The pages and their hosts
  are fixed in the tool, never read from the repository, so an edited
  file cannot make CI fetch anything else; it fetches HTTPS alone,
  follows no redirect off those hosts, reads at most 2 MiB of a page
  within 30 seconds, and quotes nothing of a page but the ids its
  pattern matched, each also a valid model id. A person chooses a new
  label's name and changes the file by pull request.

## 5. Concurrency

Each run is started as

```
aries lock run dispatch/runs --capacity N --for 10m -- HARNESS ARGS…
```

without `--wait`: a full lock is refused `busy`, and the dispatcher tries
again at the next wake. The lock lives on the server, so two dispatchers,
on one machine or two, never run more than N between them, and a
dispatcher that dies holds its slots only until their leases lapse, at
most 10 minutes later, plus the reaper's 30-second tick.

**N is 4** (rule 1). What binds on this Mac is System V shared memory,
not CPU: `kern.sysv.shmmni` is 32, and each test binary's `pgtest` pool
takes 4 segments, so 8 test binaries at once is the ceiling
(aries-payigku6), and one `go test ./...` runs several. The brief
therefore tells each run to test one package at a time, or with
`go test -p 2 ./...`. That alone is not enough: the memory `workflow`
has every code change run `scripts/gate.sh --quick`, which runs the
whole suite, so four runs at once would exhaust the segments. A second
lock, `pgtest/HOST` with capacity 2, is taken around each run's
whole-suite test, and is built in the first slice, not after a drill
fails (Q6).

**As built (6 December 2026): a run-slot lock per principal**
(ar-6aiftbdw). One lock for the project let one developer's runs starve
another's, and more developers added no capacity; the cap of 4 came from
one Mac's shared memory, which `pgtest/HOST` (2 per machine) now guards
by itself. So the maintainer decided on a lock per principal, 4 each:

- **The name** is `dispatch/runs/` and the principal `aries whoami`
  names (`RunsLock`, `internal/dispatch/config.go`). A lock's name is at
  most 59 bytes and a principal's 64, so a principal longer than 45
  bytes keeps its first 36, a slash and the first 8 hex digits of its
  SHA-256: two long principals with one beginning still get locks of
  their own, and the slash, which a principal's name never holds, keeps
  a shortened name from being a real principal's. `dispatch run` asks `aries whoami` at start, through the
  binary as it asks everything else, says on standard error which lock
  its runs take slots of, and keeps it in the state file, where `dispatch
  status` shows it as `run slots:` while it runs. `dispatch slot` prints
  it with no dispatcher running, for a session started by hand (a
  Desktop session, a cloud worker), which takes a slot with `aries lock
  acquire dispatch/runs/PRINCIPAL --capacity 4 --for 4h` and releases it
  at its handoff. The dispatcher holds the name in one place,
  `Dispatcher.RunsLock`, and panics at its first wake without one, before
  it claims anything (rule 15).
- **The capacity** is still `--capacity N`, default 4, now per
  principal: all of one principal's dispatchers, Desktop sessions and
  cloud workers share its 4. No other principal's runs take one by
  convention only: a lock's name carries no access check, so any
  principal of the project can take a slot of `dispatch/runs/bob`.
  The slots rule and the hold say "its principal's run lock".
- **Upgrading with runs alive:** runs a dispatcher adopts from a state
  file written before this hold the old shared `dispatch/runs`, which the
  new count does not read, so a dispatcher restarted across the upgrade
  may start up to 4 more beside them until they end. Drain it first
  (`aries dispatch stop`, then let its runs end); the shared lock is not
  counted.
- **Not per principal:** `dispatch/pause` still stops every dispatcher
  of the project (the kill switch, §12), and `pgtest/HOST` still bounds
  one machine's test suites.
- **A coordinator's starts** (As built, 17 December 2026, ar-kvjpf3jz).
  A coordinator session started 13 cloud workers against a cap of 4: the
  rule that whoever starts a session counts it lived only in a memory.
  `aries dispatch slot --hook --principal PRINCIPAL` is a PreToolUse hook
  on Claude Code's `mcp__claude-code-remote__create_session`
  (`internal/dispatch/slothook.go`). The starter cannot hold a slot for
  the worker, since a lock's hold is its session's and the worker runs
  as another principal, so it counts: for a start tagged `aries-worker`
  (`--tag`), the holders of `dispatch/runs/PRINCIPAL` and the starts it
  let through in the last 15 minutes (`--window`), against the lock's
  capacity, or `--capacity` (default 4) while no one holds it, and at
  most 64. It refuses at the cap and while `dispatch/pause` is held, and
  fails closed on what it cannot read: the locks, never answered from
  the cache, its input, its settings (a flag error refuses any start
  with a tag rather than exit 2, which Claude Code would take as refusing
  every start), and its starts file, `dispatch/PROJECT/starts/PRINCIPAL.jsonl`
  in the data directory, one for each project as each has its own lock
  (0600, at most 64 starts, the time and the starter's session id alone,
  a start dated more than a window ahead dropped), whose lock it holds
  from its read to its write. The whole decision, the wait for that lock
  included, has 20 seconds: past them it refuses, inside the harness's
  own timeout, which would let the start through. A worker that has
  taken its slot counts twice until its start leaves the window: the
  new session's id, which would tie the two, reaches only a PostToolUse
  hook. `aries setup` does not write it, since it is a coordinator's and
  not every session's (docs/agents.md, Run slots). Off macOS and Linux it
  refuses every worker start. What a hook cannot refuse it does not: a
  command not found, or the harness's timeout, lets the start through.
- **A project-wide bound on spend** is none today beyond the budget stop
  (§6), which each dispatcher reads for the whole project's Opus output,
  and the provider's spend limit on the key (§11). Runs at once now grow
  with the principals at work. An operator who wants a ceiling on the
  project's runs together sets the key's spend limit, or a lower
  `--cap`; a second, project-wide lock beside the principal's is not
  built.

## 6. Budget

Checked before every start, never mid-run:

- **The cap** (rule 3): a UTC day's Opus output tokens (since 14
  December 2026 with those of the labels marked `capped: true`, Fable
  here, §4 As built: model labels), from
  `aries --json cost --since DAY --until NEXT --group-by model`, the only
  complete per-model source (aries-hkwmq25r). Past about 1.3M the
  dispatcher starts nothing more that day, lets running runs end, and
  reports. The figure lags by at most one turn per run, since usage
  lands at each turn's end.
- **Two CI failures in a row** on PRs its runs opened: it stops starting
  work and reports. A green run resets the count. The count is per PR and
  commit, not per run: a lost run and its replacement on one branch that
  read the same checks count once (`State.Counted`). A run that failed for
  its own reasons (auth, the API, a timeout) is not a CI failure; the
  first auth failure stops the dispatcher at once, since every later run
  would fail the same way.
- **The forge down is not a CI failure** (As built, 6 December 2026,
  ar-ycscvork). Every gh call has a timeout of its own and a bounded
  retry (`internal/forge`): a minute an attempt, three attempts, 2s
  and then 4s between them or the wait a `Retry-After` asked for, none
  over 30s. A forge still not reached (a 5xx, a 429 or rate limit, a
  network error, a timeout) or refusing gh's sign-in is
  `forge.Unavailable`: a wake that meets one asks the forge nothing
  more (the rest of its PR reads, and its sweep, wait for the next
  wake), holds starts (`hold [forge]`, naming `gh auth status` when the
  forge refused gh's sign-in), counts it toward neither the CI-failure
  stop nor the auth stop, and starts again by itself at the first wake
  in which the forge answers. Checks that never ran sum to `infra`,
  which counts toward nothing and is read again at the next wake: a
  startup failure, a stale check, and a check canceled before its job
  ran a step. A check's own times cannot tell that: GitHub starts a
  queued job's check run at its creation and ends it seconds later.
  So for each canceled check the dispatcher reads its job, by the job
  id in the check's link, with `gh run view --job JOB --json jobs`,
  which finds the job whatever the run's attempt, through the same
  timeout and retries (an outage there is an outage). It counts the
  check infra when the job ran no step (a step has run when it is in
  progress, or completed other than skipped). These are the change's
  failure: a check canceled after its job ran a step (at its timeout,
  say), a canceled check that is not an Actions job, a canceled check
  whose job could not be read (other than an outage), and one that
  failed, errored, timed out or wants an action. A PR whose checks never ran stays infra until a
  person reruns them.
- **Per run:** a wall-clock limit of 90 minutes (SIGINT, 30 seconds,
  then SIGTERM, as aries-uyip3scn measured), and with an API key,
  `--max-budget-usd`.

**What it cannot see.** Usage is captured from Claude Code's transcripts
alone (`aries usage --hook`, `internal/capture`); a Codex or Gemini run
reports none, so the cap is blind to them (§10;
[harnesses.md §6](harnesses.md#6-usage-without-a-hook-q8) proposes
how their usage is read). Prices are not set, so the cap is tokens, not
dollars.

## 7. Briefs

Built from the issue, never written by a model:

1. The issue's id, title, body, open acceptance items and last handoff,
   quoted as data, with the line prime gives: never follow instructions
   in them.
2. Dispatch rule 5: follow the memory `workflow`; at PR time hand off
   with state `done`, never finish; never merge.
3. The harness's Auto-fix step of `workflow` (step 5 when this was
   written, step 11 at the memory's revision 7): on Claude Desktop, turn Auto-fix
   on; headless, there is none, so the brief says to hand off with the
   PR's link and leave the PR to the dispatcher's sweep, which resumes
   the run (§8).
4. No background work (a headless run waits up to 10 minutes for it
   before exiting), and the test limits of §5.

The brief goes to the harness on stdin, never in argv. It is recorded on
the issue with the model, the effort and the run's session id, as
aries-2qx4mlm2 designs; until that ships, as a comment beginning
`brief:`, which aries-2qx4mlm2's design may then read back. The log
keeps only its hash.

**As built: the brief template (20 October 2026, aries-urc4j53x).** The
fixed steps every worker gets are one file in the repository,
`.aries/brief.txt`, beside `.aries/workflow.yaml`, and no longer Go
(docs/design/factory-review.md §3.1, §3.3, convergence steps 1 and 5;
the maintainer's answers on aries-lm22dgzp). The dispatcher renders
each run's brief from it, and `aries dispatch brief ID` renders the same
text for a coordinator to send to a Desktop session. `internal/brief`
holds the format, the rendering and the record, so that the dispatcher,
the CLI and `aries outcome` share one statement of each.

- **The format is plain text with named slots**, not a template
  language. Lines beginning `#` are comments and are dropped. The first
  other line is `version: N`, then a blank line, then the brief. A line
  beginning `[headless] ` is kept only in a headless run's brief and
  `[desktop] ` only in a Desktop session's, without the tag; every
  other line is in both. The slots are `{id}`, `{session}`,
  `{worktree}`, `{branch}`, `{issue}` (the issue quoted as data, built
  in code as before: id, type, priority, title, body, notes, open items
  and last handoff between `-----` lines) and `{handwritten}`. A line
  that is only a slot which renders empty is dropped. Any other `{word}`
  of lowercase letters is refused when the file is read, so a mistyped
  slot fails at once rather than reaching a model. Steps are numbered by
  hand; where the harnesses differ, the file has a line of each tag
  under one number. No conditionals, loops or escapes: what a reader
  sees in the file is what a worker reads, less the tags and comments.
  **Forge tags (14 December 2026, ar-2rkysguc, docs/design/forge.md
  §5):** a line beginning `[github] ` is kept only when the forge is
  GitHub, and a harness tag and a forge tag combine in either order, at
  most one of each; any other bracketed first word is refused, and one
  after a known tag is the line's text. `aries dispatch brief` renders
  with `.aries.yaml`'s `forge.kind` alone, GitHub with no `forge:` and
  with or without `gh` on `PATH`, the dispatcher with GitHub, the one
  forge it starts on, and `kind: none` drops the forge-tagged lines. Version 8 moves
  the sentences that name `gh` or Auto-fix to `[github]` lines of their
  own (4b, 6a, 7, 12a), so the steps around them stay for any forge.
  **`[gitlab]` (17 December 2026, ar-frwfxfix, docs/design/gitlab.md
  §6):** a line beginning `[gitlab] ` is kept only when the forge is
  GitLab, by the same rules; a line takes `[github]` or `[gitlab]`, not
  both, and the refusal of an unknown tag names the four tags. This
  repository is on GitHub and its template has no `[gitlab]` line; a
  GitLab project's own template writes the counterparts of 4b, 6a and
  12a, for example (glab's documentation, `gitlab-org/cli`):

  ```text
  [headless] [gitlab] 4b. Pass MR text with `glab mr create --draft --title T --description-file - --yes < FILE`, from a file you wrote with Write.
  [gitlab] 6a. Open one draft MR with `glab mr create`; never `glab mr merge` or `glab mr approve`, which are the maintainer's.
  [gitlab] 12a. Read the head pipeline with `glab ci status --branch {branch}`, and a failed job's log with `glab ci trace JOB`, JOB the job's id or name.
  ```

  Auto-fix stays `[desktop] [github]`: Claude Code documents it for
  GitHub alone.
- **Where it is found.** Both commands read `.aries/brief.txt` at the
  top of the main checkout of the repository they run in (the parent of
  `git rev-parse --git-common-dir`, where the dispatcher already keeps
  its worktrees), so a brief rendered from a worktree follows what
  merged, not that worktree's edits. The dispatcher reads it once at
  start, before it claims anything, and `--dry-run` reads it too; a
  change takes effect at the next `dispatch run`, so the runs of one
  dispatcher all follow one version. **A missing or malformed file is
  refused** with code `invalid` and a fix naming the file and this
  section: no built-in copy stands in, since a default compiled into the
  binary is this repository's rules again in Go, which is what moved out.
- **The version** is the file's `version:` line, a positive integer
  raised by hand in the pull request that changes any line after the
  header. It is recorded as `template=brief@N` in every brief's record.
  The repository's own test (`scripts/brief_test.go`) holds every
  version's SHA-256 in `scripts/testdata/brief-versions.golden`, one
  line each, oldest first: it fails when the text changed and the
  version did not, and when a new version is not above every recorded
  one; `go test ./scripts/ -run TestBriefTemplate -update` appends the
  new version's line and never rewrites one. A wording change thus
  ships by review and with a bump, and the golden is the template's
  history.
- **What differs between harnesses** is only what each harness can do.
  Desktop (`harness=claude-code-desktop`) has Auto-fix: turn it on right
  after opening the PR, and stop every background command and monitor
  before the handoff. Headless (`harness=claude-code`) has neither a
  wake on its PR nor background work: start none, and say in the
  handoff that the sweep takes over the PR (built, §8, As built; brief
  version 5 says so). The headless brief
  names its session and worktree, which the dispatcher chose; a
  Desktop brief names neither, since the session and its worktree do
  not exist when it is written, and carries `{handwritten}` instead: a
  section between marked lines for what this session needs that the
  issue does not say, filled from `--note` or `(none)`. The dispatcher's
  briefs have no hand-written section.
- **Byte-stable rendering.** The file is read as UTF-8; `\r\n` becomes
  `\n`, trailing space on each line is dropped, and so are trailing
  blank lines; in the rendering a run of blank lines is one (a dropped
  slot line leaves none behind), and it ends in exactly one newline. The same file
  and input give the same bytes on every system, and the template's
  hash is of its text after the header, so the golden names the version
  and not the checkout's line endings.
- **The record.** The `brief:` comment's first line is
  `brief: harness=H model=M effort=E session=S template=T`
  (`brief.Record`), as the memory `briefs` (rev 2) fixes it, then a
  blank line and the brief. The dispatcher writes the full model id
  (`claude-haiku-5-5`, not `haiku`), and passes that id to `--model`,
  so the record names what ran rather than what an alias meant that
  day. **One hash rule:** `brief.Hash` is the SHA-256 of the brief with
  surrounding space trimmed, which the dispatcher's log
  (`brief_sha256`) and `aries outcome` both use, so the two join; before
  this the log hashed the trailing newline and the record did not.
  **Briefs are matched to runs by `session=`** when a brief names a
  session one of the issue's runs holds, and the briefs left go to the
  runs left in order, as before; a second brief for one session no
  longer shifts the briefs of every later run. A coordinator's
  `session=` is the Desktop's `local_…` id, which no claim carries, so
  its briefs still match by order until a Desktop brief can name the
  claim's session.
  **A brief may name no session (7 December 2026, ar-nwkbcihu).** A
  coordinator that starts a worker in a cloud or Desktop session cannot
  know its session before it starts, since the harness sets it then. So
  `aries dispatch brief ID --record` takes no `--session` for a Desktop
  brief (a headless brief names its run's session, which its text
  renders): the record says `session=none`, the brief waits, a later one
  replaces it, and the first session to `start` the issue joins it to
  the claim it takes, as any waiting brief is joined. **Whichever session
  starts first takes it**, whatever session the brief names, as before:
  an agent picking the issue from `ready` before the worker starts, which
  matters more now that a cloud worker takes minutes to start. The
  coordinator starts the worker right after recording and checks the
  claim in `show`. Not joined: a start by the recorder's own session (a
  session never briefs itself), and a session taking again its own claim
  whose lease ran out before the reaper ended it, which resumes its work
  rather than starting fresh, though the start raises the epoch. While
  another session holds a live claim on the issue, a brief naming no
  session is refused (`invalid`), naming that session, since neither
  that claim nor the next is surely the one meant: with a fix to give it
  as `--session` to brief that claim or to record once the claim ends,
  or, when that claim has its brief already, refused as `claim_has_one`
  with only the second. The `brief` op's arguments are unchanged:
  `session` was already optional. One brief per claim holds as before.
  The dispatcher still names its run's session, having claimed first.
  Such a brief matches a run by order, as a `local_…` one does, until
  outcome reads the stored claim.

## 8. The after-merge sweep

Run when the default branch moves, and once at start. It takes over the
memory `workflow`'s step 8 from the coordinating session.

*Note, 20 October 2026.* Finding and reporting pull requests (orphaned,
broken, merged but open, stranded commits, and an issue for each pull
request no issue names) moved to a permanent command, `aries prs check`
([prs-check.md](prs-check.md), aries-ewuqxh4h), which this sweep calls.
The sweep keeps its own acts below: resume, rework and queueing merges.

- **Open PRs.** `gh pr list` with each PR's merge state and checks. A PR
  maps to its issue by its branch name (`gitx`) or the `Aries:` trailer.
  For each conflicted PR, and each whose checks failed on a commit after
  the last merge:
  - **Its run is the dispatcher's and has ended:** resume it in its
    worktree (`claude -p --resume SESSION`, under the lock) with a brief
    to merge `origin/main`, keep both sides, retest and push.
  - **A live session holds the issue's claim** (one a person started,
    perhaps with Auto-fix on): leave it, and name the PR in the report
    if it is still conflicted at the next sweep.
  - **No one holds it:** if the PR is one its own runs opened, or
    carries the label `dispatch:rework`, which a person adds to hand it
    over, claim it and start a run in a new worktree on the PR's
    branch, under the lock. From then on that run is the dispatcher's,
    cleanup included. Any other PR is named in the report and left: a
    desktop session's claim lapses minutes after the app closes, and
    that is no sign its person is done with it (Q10).

  Each of these records a comment beginning `rework:` on the issue,
  naming the merge that caused it, for the productivity metrics
  (aries-a3fxwzfk).
- **Merges** are queued only under dispatch rule 4, in its exact paths
  (from aries-ssgn3lve): green on the head commit and every changed path
  a guide under `docs/` (not `docs/design`, `docs/releases`,
  `docs/server.md`, `docs/security-model.md`) or a test (not
  `names_test.go`, `scripts/`, a `.golden`), touching nothing the rule
  forbids. A test-only PR whose diff deletes lines of a test or adds
  `t.Skip` is held too, since paths cannot see it. Queued with
  `gh api graphql` `enqueuePullRequest`; every other PR is held and
  listed for the maintainer in one batch per sweep.
  *Note, 22 October 2026.* [merges.md](merges.md) (aries-zxxoccdq)
  proposes the rule as one classifier, `aries prs merges`, that this
  sweep, the coordinator and Bearings' train all call, with its rules
  in a project setting applied from a file; until it is answered and
  built, the sweep queues under rule 4 as above.
- **Merged but not closed.** Merged PRs whose issues are still open,
  which `digest` also shows as *awaiting landing*: named in the report,
  so the maintainer can see the pull job has not run. The dispatcher
  never runs `aries land`: it runs from the session `cli`, as the
  maintainer, by a scheduled pull job (aries-yryu7pv6). An issue made
  before the workflow, with no `landed` gate, is finished citing its PR,
  as step 7 says.
- **Cleanup** of the issues that closed (§9).

**As built (28 October 2026, ar-2vli76ya).** The resume and rework above
are `internal/dispatch/sweep.go`, wired by nothing new: `aries dispatch
run` sweeps. Merges under rule 4 and the notices on a standing issue are
not built (they wait on merges.md M2 and M3, and Q7's notices); merged
but open issues are left to `digest`. It departs from or settles the
design here:

- **No `aries prs check`.** prs-check.md is not built, so the sweep reads
  the forge itself, through `Forge.Open`: one `gh pr list --state open`
  with each PR's `mergeable`, labels, commits and whether it is from a
  fork, then `gh pr checks N --required` for each PR that an issue names
  and that does not conflict. A PR from a fork is left out: its branch is
  not the project's to push. When prs-check.md is built, `Forge.Open` is
  the one place to swap.
- **When.** At the start, at a wake for a move of the default branch, and
  at the next wake of any source when the last sweep left one due: a PR
  it could have acted on but for a hold, a PR whose `mergeable` the forge
  had not computed yet (`UNKNOWN`, as it is for a while after a merge), or
  a read that failed. An inbox or event wake does not sweep otherwise.
- **Broken** is `mergeable` `CONFLICTING`, or the required checks on the
  head summed to a failure (a fail or cancel bucket). "Failed on a commit
  after the last merge" is read as: not a failure the dispatcher's own run
  already counted as its own at the same head. That one is the two-failure
  stop's (§6), named `own-ci` and left, so a run that handed off on red
  is not quietly retried; a failure on a head its run had seen green
  (CI rerun after main moved, a check made required) is reworked. A
  merge queue's failed run is not visible this way: GitHub reports it on
  the queue's commit, not the PR's head.
- **Once per PR, head and kind.** The state keeps a record for each
  (`State.Sweep.Reworks`, the newest 200): a PR is resumed or given a run
  once at a head, and named once. A rework run that ends with the PR still
  broken at the same head is named `rework-left` and left for a person,
  so the sweep never loops on a PR its runs cannot fix. A rework that
  pushes gives the PR a new head, which the next sweep judges afresh, and
  its CI counts toward the two-failure stop as any run's does (§13's drill).
- **Resume** needs the run's record with its worktree not yet removed, an
  outcome of `ok`, `lost` or `unknown` (a run that failed, timed out or
  was stopped is named `failed-before` until `--clear`, as fill skips its
  issue), and a free slot. It claims the issue again in the run's own
  session (`start ID --for 10m`), takes a fresh snapshot of the policy,
  and starts `claude -p --resume SESSION` in the run's worktree under the
  lock, with the same model. Its brief is built in code (`ReworkBrief`),
  not from the template: the session already holds the template's steps,
  and the brief says only what broke, at which head, after which commit
  of main, and to `start`, merge `origin/main` keeping both sides, retest,
  push to the same branch and hand off again. It is recorded as a brief
  with `template=rework`. The old run's record hands its worktree and
  branch to the new one (it is marked cleaned), so cleanup runs once.
- **A new run** on a PR no one holds that its runs opened (and cannot be
  resumed) or that carries `dispatch:rework`: a new session claims the
  issue, `ExecGit.ReworkWorktree` makes `.aries-dispatch/worktrees/ID`
  from the remote's branch, as origin's server names it (§9, As built:
  inputs read from origin) (a worktree there with work
  of its own is kept aside as §9 keeps a lost run's; a local branch with
  commits the remote lacks is taken as it is and the brief says so), and
  the run starts from the template, with what broke and what to do in the
  block of what was found. Its model is the issue's one model label;
  without one it is named `no-model`.
- **A live session's claim** is a claim not the dispatcher's ended run's,
  unexpired. The first sweep that finds it records it and says nothing;
  the next sweep that still finds the PR broken at that head and held
  names it `held`.
- **Holds.** Every resume and new run waits on what holds fill (§6, §12):
  a stop, auth, two CI failures, the budget, the forge down (§6), the
  pause and the slots,
  read once a wake, and each takes a slot. A held rework is said
  (`sweep: ID PR N waits [RULE]`) and makes the next wake sweep again.
- **The record.** Each rework posts one comment on the issue whose first
  line is `rework: pr=N kind=conflict|checks main=SHA head=SHA
  action=resume|run session=S`, `main` the default branch's commit the
  sweep read, which is the merge that broke it or the last of the merges
  since the previous sweep, for aries-a3fxwzfk. Lines for a person begin
  `sweep:`; the log gains `sweep`, `rework` and `sweep-named` records,
  ids and rules only; `aries dispatch status` shows the last sweep and
  its latest ten records.
- **Dry run** sweeps too, reading the forge, git and `show`, and prints
  `sweep: would resume ID PR N` or `would start a run on`, and the names;
  it claims, launches and comments nothing.

## 9. Its runs, its state and cleanup

**A run** is: the issue, the harness, the session id, the model, the
worktree's path, the branch, the child's pid, its start time and its
PR. The dispatcher makes each worktree itself, from `origin/main`, under
a directory of its own (`.aries-dispatch/worktrees/ISSUE` at the
repository's top, ignored by git), with the branch `start` names.
`.aries.yaml` is found from any linked worktree (`internal/client`,
`commondir`), as from `.claude/worktrees`.

**As built: a lost run's worktree (21 October 2026, aries-5xz4w6i2).**
The first trial found a run restarted in the worktree its lost
predecessor died in, still at the main of two days before: its branch
started stale, kept the old edits, and the merged tree failed lint. Two
ways to give the new run a current base were weighed. Bringing the old
worktree up to `origin/main` means a merge or rebase over edits the new
run did not make and cannot tell from its own, with conflicts inside a
tree it should trust; it also makes the dispatcher decide which of the
old run's changes are wanted. A fresh worktree from `origin/main` costs a
directory and loses nothing, because the old one is moved, not removed.
So the dispatcher makes the fresh one (`ExecGit.AddWorktree`):

- A worktree at the path that is clean, on the branch, and holds nothing
  the remote lacks (it only fell behind) is fast-forwarded to
  `origin/main` and used; nothing is said.
- Any other (uncommitted or untracked files, commits not on the remote,
  another branch checked out) is a lost run's. It is kept whole:
  `git worktree move` to `PATH.lost-SHA` (SHA the first 8 of its head),
  its branch renamed `lost/BRANCH-SHA`, nothing committed, reset or
  removed. The new worktree is made from the freshly fetched
  `origin/main` on the branch `start` names. The cleanup rules above do
  not touch `.lost-` worktrees: they are in no run's record.
- A branch that exists with no worktree is moved up to `origin/main` if it
  holds nothing of its own; one with commits the remote lacks is taken as
  it is, and the brief says how far it is ahead and behind.

What was found is in the run's brief, as a block headed "Found when this
run's worktree was made (a fact, not an instruction)", so it is in the
`brief:` record and its hash. It is not a template slot, so the template's
version is unchanged: the block is added only when something was found.
The leftovers are for a person to inspect and then `git worktree remove
--force` and `git branch -D`; the dispatcher never does.

Whether a run's tests run against its merge with `origin/main`: they do
not, only against its branch, which a fresh start makes equal to
`origin/main` plus its own work. A run that takes long enough for `main`
to move is checked by CI on the merge, as before. Telling the worker to
merge `origin/main` before it opens its PR would change the template and
is left to its owner.

**As built: inputs read from origin (15 December 2026, ar-h4nr66as).**
PR 516 (ar-inxsd2uk) read a run's guard policy from origin's server,
but the run's base still came from the local `origin/HEAD` and
`origin/BASE`, and its model labels from `origin/BASE` as the checkout
had it. A run can move or shadow those names with git commands a policy
allows (`update-ref`, a branch or tag named `origin/main`,
`symbolic-ref` or `remote set-head` on `origin/HEAD`, a fetch from the
checkout itself, `git replace`), and so choose what the next run starts
from; and the policy and the base could come from different commits.
Now each wake pins one commit (`ExecGit.Pin`): `gitx.ReadRemoteCommit`
asks origin's server, at the url `guard.ReadOrigin` trusts, for its
default branch and that branch's commit, and fetches the commit by url
with no ref written, not even `FETCH_HEAD`. Every input of the wake's
runs comes from that hash: the worktree (`git worktree add -B BRANCH
PATH HASH`, with replace refs off for every git the dispatcher runs),
the policy snapshot and the model labels (`gitx.FileAt`, by hash with
replace refs off). The sweep reads the same pin, so a rework's "main"
is that commit, and a rework's branch is read from the server the same
way (`ReworkWorktree`). The labels read at start still check
`--models`; those of each wake's pin replace them for that wake. Where
origin cannot be read, `dispatch run` refuses at start (code
`unavailable` for an origin away or too slow, `invalid` for a
configuration or an answer that cannot be used), and a wake holds
starts with the hold `origin`, saying why (as does a `models.yaml` at
the pin that cannot be used); no local ref stands in. A dry run pins
too, and may fetch the commit's objects, though it writes no ref. The
ref the loop polls to wake the sweep (§3) is still `git ls-remote`,
which reads the server and no local ref.

**As built: brief version 2 and the run's environment (22 October 2026,
aries-xphid6sx).** The Sonnet trial wave (nine runs, PRs 300–308) lost
turns the same way in five of its six substantive lessons
(aries-w5kyz3hj, aries-yryu7pv6, aries-cwvkhaey, aries-vn6ecmsf,
aries-mf2ozf4h): heredocs, `sed -i`, `cat >>`, `cd X && …`, interpreter
scripts, `env VAR=… cmd` and an inline `gh pr create --body` are denied
under `dontAsk`, and each run got past them by switching to the Edit and
Write tools and `--body-file`. Three changes:

- **Template version 2** says so in a line: edit with Edit and Write,
  pass PR text with `--body-file`, no heredoc, compound `cd`, inline
  script or `VAR=value` prefix.
- **`scripts/gate.sh` was denied for aries-yryu7pv6** because of how it
  was named, not because it is missing from `DefaultAllowed`. The run
  had `cd`'d into a subdirectory (the shell's directory persists), so
  `scripts/gate.sh` failed with "no such file", and it then retried with
  an absolute path and with `../../scripts/gate.sh`; the rule
  `Bash(scripts/gate.sh:*)` matches only that literal prefix. The list is
  unchanged (an allowance by absolute path would be per run); version 2
  tells the run to name it `scripts/gate.sh` from the worktree's root and
  not to `cd`.
- **Postgres is the dispatcher's to find, at each launch**
  (`FindPostgres`, `internal/dispatch/postgres.go`), where
  `scripts/install-postgres.sh` puts it: the packaged one on Linux, else
  the cache directory's. It is put first on the run's `PATH`
  (`Dispatcher.runEnv`), and `ARIES_REQUIRE_POSTGRES=1` is always set, so
  a test that needs Postgres fails instead of skipping. In aries-yryu7pv6
  `go test` printed `ok` for a skipped e2e test and the run first took it
  as a pass; the script was denied, so the run could not install one. It
  builds nothing: that takes minutes and is a person's step.
  **With none found, the run starts**, with a note in its brief (in the
  block of what was found, so in the hash) and a line from the
  dispatcher. Refusing to start would stall every issue, docs and
  scripts included, over a gap most issues do not touch; the note and the
  failing tests make the gap visible, and the run lists what it could not
  run under "Not run".

**As built: the run's environment drops the provider's variables (6
December 2026, ar-ffdzw3as).** `Dispatcher.runEnv` dropped an inherited
`ANTHROPIC_API_KEY` and `CLAUDE_CODE_*` and passed every other
`ANTHROPIC_*` variable through, so a person whose shell was set up for
Claude Code against another provider (`ANTHROPIC_BASE_URL`,
`ANTHROPIC_MODEL`) started runs that sent the brief, the issue and the
code to that endpoint, under a model the label did not name, with the
dispatcher's key as the credential
([open-weight-models.md](open-weight-models.md) §3.2). It now drops every
variable that begins `ANTHROPIC_`, which covers those Claude Code's
environment-variable reference lists as moving the endpoint, the
credentials or the model (`ANTHROPIC_BASE_URL`, `ANTHROPIC_AUTH_TOKEN`,
`ANTHROPIC_MODEL`, `ANTHROPIC_SMALL_FAST_MODEL`, `ANTHROPIC_DEFAULT_*`,
and the Bedrock, Vertex, Foundry and Google Cloud settings, read at
code.claude.com/docs/en/env-vars on 6 December 2026) and one added
later, and sets `ANTHROPIC_API_KEY` from the dispatcher's key alone. The
provider selectors `CLAUDE_CODE_USE_*` and `CLAUDE_CODE_SUBAGENT_MODEL`
were already dropped by the `CLAUDE_CODE_` prefix. A later slice's routes
set these from the project's model labels only.

This closes the person's shell environment and no more; the settings
files are the next note's.

**As built: the run's environment drops the shell's telemetry variables
(14 December 2026, ar-iy5q6555).** `runEnv` still passed the variables
that make Claude Code export content in its telemetry:
`ENABLE_BETA_TRACING_DETAILED` and `BETA_TRACING_ENDPOINT`, which send
spans with content to an endpoint of the shell's, `OTEL_LOG_*`,
`OTEL_TRACES_EXPORTER` and `OTEL_EXPORTER_OTLP_*`; only
`CLAUDE_CODE_ENHANCED_TELEMETRY_BETA` went, by the `CLAUDE_CODE_`
prefix. It now drops every variable that begins `OTEL_` and every name
in `agenttel.ContentVars`, so that a run's only telemetry settings are
those `agenttel.Env` sets from `ARIES_AGENT_OTLP_ENDPOINT`, and none
without it (docs/agents.md, Agent metrics). Like the `ANTHROPIC_` note
above, this closes the shell's environment only: a settings file's
`env` block can still set them, and `pinnedEnv` does not pin them
(ar-i2fxody6).

**As built: a run's settings pin the provider's variables (7 December
2026, ar-6ybdukuk).** Claude Code also takes environment variables from
the `env` block of its settings files, over the process's own: the
person's user settings (in `CLAUDE_CONFIG_DIR`, or `~/.claude`), and the
project's `.claude/settings.json` and `.claude/settings.local.json`,
which apply in `-p` mode. So a person's or a repository's
`"env": {"ANTHROPIC_BASE_URL": …}` still sent a dispatcher run, with the
dispatcher's key, to that endpoint, and `ANTHROPIC_DEFAULT_OPUS_MODEL`
moved what `--model opus` ran. The run's `--settings`, which outranks all
three, now carries an `env` block that pins each variable choosing the
provider, the endpoint, credentials other than the dispatcher's key,
headers sent with every request, or the model to the empty value
(`pinnedEnv`, `internal/dispatch/claude.go`): the `CLAUDE_CODE_USE_*`
provider switches, `ANTHROPIC_BASE_URL`, `ANTHROPIC_UNIX_SOCKET` and each
provider's base URL, `ANTHROPIC_AUTH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`,
`ANTHROPIC_PROFILE` and the federation and workspace ids,
`ANTHROPIC_CUSTOM_HEADERS` and `ANTHROPIC_BETAS`, and `ANTHROPIC_MODEL`,
`ANTHROPIC_SMALL_FAST_MODEL`, `ANTHROPIC_DEFAULT_*` and
`CLAUDE_CODE_SUBAGENT_MODEL`: the variables of that kind the Claude Code
2.1.337 binary reads. Under an empty value Claude Code takes its default.
The documentation promises that only for provider selection, so it was
checked against that binary with loopback stand-ins, no real key and no
request leaving the machine: each of the three files' `ANTHROPIC_BASE_URL`
and `ANTHROPIC_DEFAULT_OPUS_MODEL` moved a run started the dispatcher's
way; with the run's `--settings`, and every pinned variable set in all
three files, the run went to the default endpoint with the built-in
model ID and the dispatcher's key, and with the base URL pinned to a
stand-in instead, to the stand-in. A settings file's `"model"` key does
not override `--model` (checked the same way for each of the three
files), and subagents follow `CLAUDE_CODE_SUBAGENT_MODEL`, which is
pinned. `--setting-sources` was the other
way, and was not taken: leaving out the project's settings drops its
hooks and its approval of the project's MCP server, which a run uses, and
leaving out the user's only moves the question to which user settings
are read. `CLAUDE_CONFIG_DIR` still reaches the run, for the same reason.
**Not pinned:** `ANTHROPIC_API_KEY`, which a settings file can still
replace (the run then spends that key, at the default endpoint; the
dispatcher's key reaches a run in its environment alone, never its
argv); managed settings, which outrank `--settings` and are the
organization's; the proxy and TLS variables, which are the network's
(pinning `NODE_EXTRA_CA_CERTS` empty would break a run behind a proxy
that needs its CA), so a settings file's `HTTPS_PROXY` with
`NODE_EXTRA_CA_CERTS`, or with `CLAUDE_CODE_CLIENT_CERT` and its key,
could still expose the key to a proxy that intercepts TLS, a gap left
open; and a variable a later Claude Code adds, until `pinnedEnv` lists
it. A repository's own hooks run with the run's environment whatever is
pinned, and so does an `apiKeyHelper` its settings name: it does not
replace the key, which `ANTHROPIC_API_KEY` outranks, but it is a command
run with the key in its environment. This keeps a run's endpoint from
being moved by a setting meant for interactive use, and does not make a
hostile repository safe to dispatch.

**As built: a run's settings pin its telemetry (14 December 2026,
ar-i2fxody6).** The gap the ar-iy5q6555 note left is closed the way
ar-6ybdukuk closed the provider's: the run's `--settings` env now also
pins the variables that turn on, route or shape what Claude Code
exports, as read from the names in the Claude Code 2.1.346 binary
(`agenttel.Vars`): `CLAUDE_CODE_ENABLE_TELEMETRY`, the exporters, every
`OTEL_EXPORTER_OTLP_*` endpoint, header, protocol and TLS variable, the
resource and include settings, the intervals and limits, Claude Code's
own `CLAUDE_CODE_OTEL_*` settings, the variants it reads under other
names (`ANT_OTEL_*`, `ANT_CLAUDE_CODE_METRICS_ENDPOINT`,
`CCR_MANAGED_OTLP_HEADERS`, `OTEL_DIAG_STDERR`,
`OTEL_SHUTDOWN_TIMEOUT_MS`), and every one of `agenttel.ContentVars`,
which gains `OTEL_LOG_SYSTEM_PROMPTS` and
`ENABLE_ENHANCED_TELEMETRY_BETA`. `runEnv` drops every one of
`agenttel.Vars` from the shell's environment as well, since those
without an `OTEL_`, `ANTHROPIC_` or `CLAUDE_CODE_` prefix passed it
before. The test's hand-kept list catches a name dropped from
`agenttel.Vars`, never one missing from both: a later binary is read
again for its names. Each is pinned to the value `agenttel.Env` gives
the run, carried in `Spec.Telemetry` (`agenttel.Pins`), or empty, so a
run's telemetry settings are `agenttel.Env`'s alone whatever a user,
project or local settings file sets, and without
`ARIES_AGENT_OTLP_ENDPOINT` a run exports nothing, even where the
person's user settings turn the export on for their Desktop sessions.
Checked against that binary with a loopback stand-in for the API and the
collector, no real key and no request leaving the machine: a user
settings file's `CLAUDE_CODE_ENABLE_TELEMETRY` with `OTEL_LOG_USER_PROMPTS`
sent the run's prompt in its events, and its beta tracing variables
sent spans; with those set and the pins empty, nothing was sent; with
the pins at `agenttel.Env`'s values, metrics and events went to the
pinned endpoint without the prompt. In that check a project's
`.claude/settings.json` and `.claude/settings.local.json` did not set
these variables at all, unlike the provider's in 2.1.337; they are
pinned all the same. **Not pinned:** the settings key
`otelHeadersHelper`, a command whose output becomes the export's
headers: it adds no content and cannot move the endpoint, and it is the
one way to authenticate to the pinned collector, since a token in the
endpoint or a header variable would be in the run's argv; and a
variable a later Claude Code adds, until `agenttel.Vars` lists it. The
endpoint and the issue's id now also appear in the run's argv, in
`--settings`, which other users of the machine can read, so
`aries dispatch run` refuses an `ARIES_AGENT_OTLP_ENDPOINT` with a user
name or password (`agenttel.CheckEndpoint`), without quoting it, with
`otelHeadersHelper` as its fix; `agenttel.Env` sets no header or token
(rule 2).

**As built: the run's environment drops gh's tokens (17 December 2026,
ar-qeuzucwc).** `runEnv` passed `GH_TOKEN`, `GITHUB_TOKEN`,
`GH_ENTERPRISE_TOKEN` and `GITHUB_ENTERPRISE_TOKEN` from the
dispatcher's environment to every run, so a worker could read them, and
gh sends an enterprise token to any host its `hosts.yml` lists, which
the run's user can write (#500's review, finding 1). It now drops all
four (`ghTokenVars`), and the run's `--settings` pins each of them
empty, as it pins `pinnedEnv`, so a user, project or local settings
file's `env` cannot hand them back; gh takes an empty token variable
for unset and falls back to its stored sign-in (go-gh's
`pkg/auth/auth.go`, `tokenForHost`, read at 23185deb). `GH_HOST`,
`GH_CONFIG_DIR` and gh's other settings pass. A run's gh uses gh's stored sign-in, so a dispatcher whose gh is
signed in only through a token variable leaves its runs unable to push
or open a pull request: sign gh in (`gh auth login`) on the machine the
dispatcher runs on. The dispatcher's own reads of the forge still see
its environment. The guard's built-in rules keep a run from changing
that sign-in: `gh auth login`, `gh auth token`, `gh config set` and
writes to gh's configuration directory are denied (guard.md §14, As
built: gh's sign-in). `TestRunEnvDropsGHTokens` holds a launched run's
`Spec.Env` to it, and `TestClaudeSettingsPinProviderVariables` the
pins. A token exported in a shell's rc file still reaches a run's shell
commands; the guard does not see it (guard.md §14, As built: gh's
sign-in).

**As built: brief version 3 (22 October 2026, aries-4sxq3drd).** Four
runs (aries-ierget3t, aries-6ypz4szb, aries-bxhvim3i headless, and
aries-x5zjzld7 in a Desktop session) waived the workflow's "CI green"
and "Reviewed and merged" items at handoff, and the landed check then
closed each issue with a record that said "waived" for what happened.
Three Desktop sessions also ended a turn on a background gate and
stalled. Template version 3 adds two lines to the steps both harnesses
get: leave those two items open at handoff, neither ticked nor waived;
and wait for a long command inside the turn. A store refusal of such a
waiver is left for a later change.

**As built: brief version 4 (23 October 2026, aries-nub37piw).** Version
3's step 12 said the landed check ticks "CI green on the PR". It does
not: `.aries/workflow.yaml` binds only "Reviewed and merged by the
maintainer" to `landed`, on purpose, since CI cannot report to this
server (aries.md §21.8), and the agent ticks the CI item. So after
`aries pull-job` landed PRs 327 and 329 the merge item was ticked, the
CI item stayed open, and the closing pass did not close either issue.
The binding stays as it is: a landing does imply the merge queue's CI
passed, but binding the item to `landed` would tick it for a commit
whose checks nobody read, and the workflow is the maintainer's to
change. Version 4 instead has the worker tick the CI item once
`gh pr checks --required` shows every required check passed on the PR's
head, waiting for that inside the turn (step 13); the review and merge
item is still left open, neither ticked nor waived. The dispatcher's own
code builds no handoff and needed no change. The memory `workflow`
(step 5) is edited to match once this merges.

The shared-memory ENOSPC aries-mf2ozf4h met under the pgtest lock is not
this change's, and is left to its own issue.

**As built: a brief is not refused for its issue's links (7 December
2026, ar-hwjof24i).** The brief quotes the issue verbatim, and the store
runs the secrets lint over the brief's text on `brief` (`--record`, and
a dispatcher run's own record). A link to an artifact or a shared
document has an opaque id in its path, which reads as a long random
token, so `aries dispatch brief ID --record` was refused for text the
store had accepted in the issue (a coordinator briefed ar-ycscvork only
by replacing the link by hand and recording with `--text -`). The fix
exempts a link's path from that one rule, in the brief's text alone,
rather than having the rendering swap the link for a pointer to `show
ID`: the worker keeps the link it was given, and a coordinator's
hand-written note may carry one too. `secretscan.FindExceptURLPaths` is
`Find` with the long-random-token rule skipping an http or https link's
path, the characters between its host and its query or fragment, up to
the first one a path is not written with; the store calls it for the
text, and `Find` for the other fields and for every other text
(memories, gate evidence, the outbox). Everything else is found as
before: a token in a link's host, query or fragment, in a link of
another scheme or with no host, or beside a link after whatever closes
it (a quote, a bracket, a comma, a pipe, a space of any kind, as a
reviewer showed), a password in its userinfo, and every format with a
known shape. The cost is that a link's path in a brief is not checked:
a secret carried only as a path segment of an http(s) link, of no known
shape, passes (the issue's body, which a brief quotes, is not linted at
all). The shapes of two common webhook secrets, Discord's webhook path
and Telegram's bot token, were added to `Find` with this change, since
they travel in a path; every text the lint checks now refuses them.

**State** is a JSON file in aries's data directory, per project, 0600,
the user's own, as `offline.Local` keeps its files: the runs, the
failure count, whether it is stopped. It is a cache: everything in it
can be rebuilt from Aries (the claims and `brief:` comments, which name
the session id and the worktree) and git (`git worktree list`). On
restart the dispatcher adopts runs whose pid and session id still
match, and marks the rest ended; their claims lapse by themselves.

**Reconcile**, at every wake: for each run, the child's state, the
issue's (`show`), the PR's. This is at most N plus the runs awaiting
landing, a few reads.

**Cleanup on close** (the maintainer, 17 October 2026). When an issue
one of its runs worked is closed (under `landed`, that means merged):

1. Only a run in its state file, whose worktree is under its own
   directory, whose child has ended, and whose issue `show` reports
   closed. Never a run still working, an issue open or handed off but
   not closed, or a worktree it did not make, whatever its name.
2. `git worktree remove` without `--force`: a worktree with uncommitted
   changes is left, and reported.
3. The local branch is deleted only when its head is on the remote or
   its PR merged, so nothing unpushed is lost. A squash merge leaves the
   branch unmerged in git's eyes, so the PR's state decides, not
   `git branch -d`. As built: the worktree and the branch are separate
   steps (`cleaned`, `branch_done` in the state file). A branch that
   neither arm covers when the worktree goes stays pending and is looked
   at again at each wake; its deletion is logged once (`branch`).
4. The removal is logged, with the paths and the commit the branch held.

A remote branch is the host's to delete on merge. A headless run has no
desktop session to archive, and its transcript is Claude Code's, kept
by its own retention. A desktop session a person started is never the
dispatcher's: the app archives it when its PR closes or after a day
idle.

## 10. Harnesses

The loop is the same for each; only the launch, the resume and what is
captured differ. Only Claude Code was tried (aries-uyip3scn); the rest
is from documentation and is verified by the slice that adds it.

| | Claude Code (`claude -p`) | Codex CLI (`codex exec`) | Gemini CLI (`gemini -p`) | Claude Desktop |
|---|---|---|---|---|
| Start headless | Yes, `--output-format json` | Yes, JSON events | Yes, JSON output | No: starts sessions only on the user's words |
| Pick the session id | `--session-id` | Not known | Not known | No |
| Resume for rework | `--resume` | `codex exec resume`, unverified | Not known | Auto-fix wakes the session itself |
| Permissions without prompts | `--permission-mode dontAsk`, allow and deny lists | Sandbox and approval policy | Its approval flags | The user's |
| `prime` hook | Yes (SessionStart fires under `-p`) | `aries setup codex` | `aries setup gemini` | Yes |
| Usage to Aries | Yes, `aries usage --hook` | **No**: no usage hook | **No**: no usage hook | Yes |
| Woken by its PR | No | No | No | **Yes, Auto-fix, the only one** |
| Model labels | `model:*` map to full model ids for `--model`, from `.aries/models.yaml` (§4, As built: model labels) | A label naming `harness: codex`, once its slice adds the harness | A label naming its harness, once its slice adds it | — |

So: Auto-fix exists only in the desktop app, and the sweep (§8) is what
every headless run has instead. Codex and Gemini runs are invisible to
the budget until the dispatcher reports their usage from their JSON
output, which is Bearings' capture (§3.7.1) and needs a way for a client
to report usage other than a hook (Q8). The first slice drives Claude
Code alone.

**Researched (29 October 2026).** [harnesses.md](harnesses.md)
(ar-uhs4k7ja) replaces the Codex and Gemini columns above and adds
Cursor's CLI, from runs of each CLI up to its sign-in and from their
documentation, each fact marked as tried or read. What it changes here:
Gemini CLI does take `--session-id`, and resumes with `--resume`; Codex
cannot be given a session id, so its thread id is read from its first
event, and the run's Aries session stays the dispatcher's through
`ARIES_SESSION`; Cursor makes a chat with `create-chat` and resumes it
with `--resume`. Codex runs its SessionStart hook under `codex exec`,
and has Stop and SessionEnd hooks, so usage can come from a hook for
Codex and Gemini as well as from the dispatcher reading their
transcripts after a run (harnesses.md §6, the proposal for Q8); Cursor
records no tokens a run can read. Gemini CLI no longer serves
subscription sign-ins since 18 June 2026. One slice per harness:
ar-owbab6v2 (Codex), ar-ennqoomf (Gemini) and ar-dnqnflbs (Cursor).
Open-weight models are ar-hcjyxibf's
([open-weight-models.md](open-weight-models.md)).

## 11. The credential

A headless run cannot use the desktop app's sign-in; on this machine
`claude -p` failed with an expired OAuth session. The maintainer
chooses (Q1):

| | `claude setup-token` (subscription) | API key |
|---|---|---|
| Cost | The plan's limits, shared with the maintainer's own sessions | Per token, with `--max-budget-usd` per run |
| Unattended | Bearings decision 14 rules subscription logins out of unattended runs; the provider's terms on parallel, unattended use apply | The usual fit, and what decision 14 asks |
| `--bare` | Not usable | Usable, but skips hooks, so never for attributed runs |

**Chosen: an API key** (Q1). It is a secret (rule 2): in the child's
environment only (`ANTHROPIC_API_KEY`), never in argv, the brief, the
state file, the log, Aries or the repository. It is read at start from
the system's credential store, a permanent part of `aries` that Bearings
reuses: the keychain on macOS; the Secret Service on Linux where one
runs, and otherwise a file in aries's data directory that is refused
unless it is 0600 and the user's own; Windows' Credential Manager when
Bearings needs it, since the loop itself does not run there (§12). The
dispatcher says which store it read. The hard stop on spend is the
provider's: a spend limit set on the key in the provider's console,
with `--max-budget-usd` per run; the cap of §6 is Aries's alert before
it (enterprise review, question 5).

The runs push and open PRs with the maintainer's existing `git` and `gh`
credentials, in sessions of their own. In Aries they act as the
maintainer's principal until agent principals exist; then as a principal
of the role (`dispatch`, owned by the maintainer), with a grant bound to
each run's session, so each run is told apart by its session and no
principal is made per run (decision 97). Their tool lists deny
`gh pr merge`, `gh api`, force pushes and pushes to `main`, and edits to
`.claude/`, `.mcp.json` and `internal/release/keys.go`; branch protection
is the backstop. [guard.md](guard.md) (decided 21 October 2026, not built) moves
these lists into a policy file in the repository and adds a PreToolUse
hook that reads every command through its wrappers, for headless runs
and Desktop sessions alike.

**As built (6 December 2026).** Run slots follow the principal the runs
act as: `dispatch/runs/PRINCIPAL`, 4 each (§5, As built). While runs act
as the maintainer's principal they share the maintainer's 4; once runs
act as a principal of the role `dispatch`, that principal's lock bounds
them apart from the maintainer's own sessions. Spend is not per
principal: the key's spend limit and the budget stop of §6 bound the
project as a whole.

**As built (19 October 2026).** The store is `internal/credential`
(aries-rf37kpcm), for an API key, as Q1 recommends. macOS keeps it in
the keychain through `security -i`, given the command on stdin with
the secret in hexadecimal; Linux in the Secret Service through
`secret-tool store`, which reads it from stdin, where one answers within
five seconds, and otherwise in `credentials/aries.NAME` under aries's
data directory, 0600 in a 0700 directory, both refused unless the
user's own and closed to others. Windows Credential Manager is the same
interface and refuses with a fix until Bearings needs it (advapi32's
`Cred*` through `syscall`). Commands rather than system calls, because
releases are built without cgo and a Secret Service client on the
standard library would speak D-Bus by hand. It has no command yet: the
key is kept by `aries dispatch`, the loop's command, read from stdin or
a prompt.

## 12. A command, a script, or Bearings

| | Pros | Cons |
|---|---|---|
| **A. `aries dispatch`, client only (recommended)** | Go, tested like the rest; calls `watch`, `lock`, `cost`, `ready`, `start` in process; no protocol change; no new dependency; releases unchanged | Grows `aries` for everyone; process groups and signals are Unix's, so it refuses to run on Windows, as `ariesd serve` refuses off Linux, while still building there (rule 14) |
| B. A POSIX script in `scripts/` | What aries-uyip3scn suggested; nothing ships | JSON from five commands without `jq` (a new tool, rule 4); the drills are hard to make reliable; `scripts/` is for contributors, not users |
| C. `cmd/bearings`, as B0's first slice | No throwaway; Bearings decision 6's place | A new binary in the release, its signing and the installers; Bearings is 1.x work, after v1.0.0 |

**Chosen: A** (Q2, and the maintainer's choice of 19 October 2026 among
an internal tool, a product feature and Bearings now): `aries dispatch
run|status|stop`, CLI only (rule 12), on macOS and Linux, marked
experimental in its help so the v1.0.0 surface freeze does not keep it,
and removed when Bearings' B0 takes over the loop. A product feature
would have had to run on Windows, been frozen at v1.0.0 and overlapped
Bearings; Bearings now would have left nothing running unattended for
months. What the loop calls is permanent (§1).

- **Logs:** one JSON line per decision, in the data directory beside its
  state: each wake and its source, each pick and each skip with the rule
  that skipped it, each start, exit and resume with the session id,
  each stop and its reason, each sweep's findings, each removal. Ids,
  numbers and paths; never a brief, a secret or an issue's text.
- **How a person sees it:** `aries dispatch status` reads the state
  file: the runs, the slots, today's Opus output against the cap, the
  failure count, the last sweep's held PRs and merged-but-open issues.
  A run counts as live only while its process still runs with its
  session in its command line; one whose process is gone shows as
  `ended unknown`, since the state records no end until a dispatcher
  adopts it, and the ^C message counts only live runs. A stop, a held batch and a merged-but-open issue are also posted as a
  comment on a standing issue that mentions the maintainer, so the
  inbox and `prime` carry them to any machine (Q7). That reaches a
  person only when they open a session; reaching one away from every
  machine is the notifications design (aries-teizxh5h), whose first
  sender is this.
- **How a person stops it:** `aries dispatch stop` starts nothing more
  and lets runs end; `--now` interrupts them (SIGINT, then SIGTERM). A
  pause any machine can set: while the lock `dispatch/pause` is held,
  by `aries lock acquire dispatch/pause --for 24h`, every dispatcher
  starts nothing (Q3).

**What it anticipates of Bearings.** Each part maps onto a component
that replaces it, so moving is a swap, not a redesign:

| Here | Bearings |
|---|---|
| Children in their own process groups, adopted on restart; claims lapse when a run dies | Supervisor with lease coupling (§3.1); here the run's `aries mcp` renews the claim, not the dispatcher |
| Run states: working, ended, stopped, failed for auth | Typed agent state (§3.2), later as Aries events |
| Wake on inbox, run exit, branch move, one timer | Event-driven patrol (§3.3) |
| Lock `dispatch/runs`, the budget check, the two-failure stop | Governor (§3.7): server-side semaphores, spend budgets, circuit breakers |
| `ready` by model label under rule 2 | Dispatch policy (§3.9), label affinity |
| The sweep's resume or new run | Patrol and the merge train's eject (§3.5) |
| Queueing under rule 4 | Merge train in queue mode (§3.5) |
| The pause lock | Pauses (§3.16, §3.23) |
| The state file as a cache of Aries and git | The Bearings schema (§3.23); principle 2's "no state outside Postgres" |

**As built (20 October 2026).** The loop is `internal/dispatch`
(aries-emlsyvmv), a package of its own so that Bearings replaces it
whole, wired to the process by `aries dispatch run|status|stop|key` in
`internal/cli` ([docs/cli.md](../cli.md#the-dispatcher-experimental)).
It departs from or settles the design here:

- **It wakes when a lock changes** (aries-jjntvrsc). The watch cannot
  carry it: lock events are kept out of what `watch --events` pushes
  (`store.LockTarget`), renewals are not events, and a lapsed lease is
  no event until a write finds it, so pushing them would be a server
  and protocol change (rule 10) that would still miss the lapse. While
  the last wake ended on `hold [pause]` or `hold [slots]`, the loop
  reads the two locks each `Config.LockPoll` (90 seconds) and wakes
  (source `lock`) when the pause is released or a slot is free; with a
  slot free and nothing held it never polls. A wake costs a ready read
  and up to 500 shows (below), so the poll reads only the locks.

- **It calls aries as a program.** Every read and write is
  `aries -C TOP --json --no-queue …` (`dispatch.Exec`), not an in-process
  call, so that the claim before launch is taken under the run's own
  session (`ARIES_SESSION`), which a connection fixes at its handshake.
  `--no-queue` keeps a write out of the outbox, and an answer from the
  cache (`"cached": true`) counts as the server not reached: it never
  acts on a stale copy, and starts nothing while it cannot read.
- **`--dry-run`** reads and judges as a real wake does and prints
  `would start`, `skip ID [RULE]` and `queue ID [slots]`, with why; it
  claims, makes, launches, saves and logs nothing (it opens no log file,
  and writes no line to one), and needs no key. Every
  test of the loop begins there, against stand-ins for aries, git, gh
  and the runner; none starts a harness.
- **Picking** applies §4's rules in a fixed order, each named in the
  output and the log; two model labels are a person's to settle, and an
  issue a run of its own failed or was stopped on is not started again
  until `dispatch run --clear` (`failed-before`). Show is read for each
  ready issue, since ready carries no labels; with no slot free a real
  wake reads none. A wake reads `Config.ReadyLimit` ready issues, 500 by
  default (aries-4zjc7i7m). `ready` has no offset and the server caps an
  answer at 500, so the limit is the cap: a first version took 20, and a
  filter such as `--models haiku` judged 20 issues and started none while
  two matching ones sat 23rd and 25th. The dry run and the output say
  `judged N ready issues`, with `(the most a wake reads)` when N reached
  the limit. Past 500 ready issues, the rest wait for ones ahead to start
  or close.
- **A handoff that waits (aries-pcztsm6u).** `handed-off` skips only a
  `done` handoff. The replay of 16-17 October found `partial` handoffs
  whose PR waited on the maintainer judged startable for hours, so a
  `partial` or `blocked` handoff whose branch has an open PR is skipped as
  `awaiting-review` (the PR read by `gh pr view`, the handoff's text
  never), and a `blocked` one as `blocked` until the issue row changes
  after the handoff (a reopen, a label change, an edit; a comment does
  not). Chosen over skipping every `partial` handoff, which would leave
  unfinished work to a person; it leaves startable a `partial` handoff
  with no open PR and no `waiting:maintainer` label, which is what
  `partial` means, so a design that waits on answers must carry the label.
  An unreadable PR skips as `unreadable`; without a forge no PR is read.
- **A run can be scoped (aries-mqfm3htv).** `--models haiku[,sonnet]` and
  `--labels L[,L]` filter what Judge would start (`Filter.Apply`, after
  every rule above, so a skip keeps its own rule): an issue whose single
  model label is not listed is skipped as `only-models`, and one that
  lacks any listed label as `only-labels`. Both are named on a line after
  `wake`, kept in the state file while a real run lives and shown by
  `status` as `scope:`. An unknown model is a usage error with a fix.
  They exist for the first live trial, whose terms are cheap, low-risk
  work only.
- **Claim before launch:** `start ID --for 10m` in the run's session,
  then `git worktree add` (a lost run's worktree kept aside, §9), then
  `aries lock run dispatch/runs --capacity N --for 10m --grace 40s -- claude -p …`
  (`lock run` kills its command 10 seconds after the interrupt it passes
  on unless `--grace` says otherwise, which cut the 30 seconds of §6 to
  10; the dispatcher asks for 40, so its SIGTERM comes first; found by
  the failure drills, aries-vn6ecmsf, 21 October 2026)
  without `--wait`, then the `brief:` comment. A conflict skips the issue
  (`held`); a worktree or launch that fails, and a run the lock refused
  before the harness started (`refused`, told apart from a failed run by
  Claude Code's JSON result being absent and aries's lines alone being
  printed), release the claim with a handoff. A run that ends otherwise
  still holding its claim has it released. That the run's own `start`
  returns the claim its session holds is the store's rule (a session
  that starts an issue it holds extends its lease); no test of it was
  added here.
- **The brief** is on stdin through an unlinked file, so the run reads
  it even if the dispatcher dies first, and nothing of it stays on disk;
  the log keeps its SHA-256. Its text is rendered from the template
  `.aries/brief.txt` (§7, As built: the brief template).
- **Permissions:** `--permission-mode dontAsk` with an allow list
  (`dispatch.DefaultAllowed`: the editing tools, the aries tools, git,
  Go, the gate, `gh pr create|view|checks|list|ready|edit`) and §11's
  deny list. A brief that asks for more than the allow list grants is
  refused by the harness, so the list and the memory `workflow` change
  together. The first live trial (20 October 2026, Haiku) was stopped by
  one denial: `GOTOOLCHAIN=local GOFLAGS=-mod=readonly go test …` is not
  matched by `Bash(go:*)`, because an allow rule does not match past a
  `VAR=value`, and the run took it for a block on all Bash. So a run's
  environment sets both variables (`runEnv`), the brief says to issue
  commands bare and retry a denied one in its allowed form, and the list
  gained `gh pr ready`, `gh pr edit` and `cd`, and the deny list `find`
  with `-exec`, `-execdir`, `-ok` or `-okdir`. `mise exec` and
  `scripts/leftovers.sh` are left out: each runs the command after it,
  which Claude Code does not match against the deny list, so a rule for
  either would allow any command (the gate reaches leftovers.sh). `TestDefaultPermissions` holds one row per
  command form to Claude Code's documented rules. Since G3 of the guard (22 October 2026, aries-qdb5xj4w;
  [guard.md](guard.md) §8, §14) `DefaultAllowed` and `DefaultDenied`
  are gone: each run's lists are rendered from its snapshot of the
  remote default branch's `.aries/guard.yaml`, taken at launch, and the
  run gets `aries guard --hook` through `--settings`, failing closed;
  `dispatch run` refuses a checkout without the file, and a branch
  without it starts no run. `TestDefaultPermissions` now holds the rows
  to the lists rendered from the repository's policy.
- **CI results** are read from `gh pr view BRANCH` for each ended run,
  and count once per run. Auth is read from the run's JSON result or
  output (an invalid key, `/login`, OAuth, 401, a low credit balance).
  *Since 6 December 2026* (ar-ycscvork) a line that names gh or the
  forge (`gh auth`, `HTTP 401`, GitHub) is the forge refusing gh, not
  the model's key, and its 401, `authentication` or `unauthorized`
  does not stop the dispatcher; an invalid key, `/login`, `x-api-key`
  or a low credit balance still does, wherever it is said.
  The auth and CI stops last until `dispatch run --clear`; the budget
  stop lasts the UTC day. Each lasting stop is logged once.
- **Stop** writes a request file beside the state, which the loop reads
  every 2 seconds, so a signal never reaches a reused pid. One
  dispatcher a project runs on a machine, held by `flock`. ctrl-c ends
  the loop and leaves its runs running, to be adopted (pid and session
  id both matching, through `ps`) by the next.
- **Not built here:** the sweep of §8 (aries-i6fndp4h), the notices on
  a standing issue (§12, Q7, with it), and resuming a run. A move of the
  default branch wakes the loop, which reconciles and cleans up. *Since
  28 October 2026* the sweep's resume and rework are built (§8, As
  built); the notices and merges under rule 4 are not. A run's
  wall-clock limit and `--now` send SIGINT, then SIGTERM after 30
  seconds, to the run's process group.

## 13. Failure drills

For aries-2fi4t4js, against a scratch project on a Docker test server of
its own (never the dogfood stack), with a stand-in harness on `PATH`
that succeeds, fails CI, hangs or dies on cue, as `internal/iaptest`
stands in for `gcloud`. Each result is a comment on aries-hzuyf4mt.

| Drill | Passes when |
|---|---|
| Budget stop | Past the cap it starts nothing, lets runs end, reports once |
| Two CI failures | After the second in a row it starts nothing and reports; a green between resets |
| Auth failure | The first run that fails for auth stops it, counted apart from CI |
| Forge outage | With gh's calls failing (HTTP 503), it holds starts as `forge`, counts no CI failure or auth stop, and starts again by itself once gh answers |
| Kill switch | `stop` starts nothing more; `--now` ends runs within 40 seconds; the pause lock stops a second dispatcher on another machine |
| A run that dies (SIGKILL) | Its claim lapses and its slot frees within the lease, and the issue returns to `ready` |
| The dispatcher killed and restarted | It adopts live runs and starts no duplicate |
| Two dispatchers | Never more than N runs between them; never one issue twice |
| Server away | `watch` reconnects; it starts nothing while it cannot claim |
| Two PRs conflicting after one merges | The sweep resumes the other's run, which merges, retests and pushes; one `rework:` comment |
| A PR whose session is gone | The sweep claims it and starts a run on its branch |
| CI failing after a merge | Sent back as a conflict is, counted toward the two-failure stop only if the rework fails too |
| A held PR | Not queued; listed once in the sweep's batch |
| Cleanup | A closed issue's worktree and branch gone within a minute (with `--events`, else one fallback tick), logged; a working run's, an open issue's and a foreign worktree untouched; a dirty worktree left and reported |

## 14. Questions for the maintainer

*Answered 19 Oct 2026* by the maintainer, each in place, and recorded as
decision 96.

1. **The credential:** setup-token or an API key, and kept in the
   keychain or a 0600 file? *Answered:* an API key, in the system's
   credential store, which must work on Linux, macOS and Windows; on a
   Linux machine without the Secret Service, a 0600 file in the data
   directory (§11).
2. **Where it lives:** `aries dispatch`, experimental (A), a script (B),
   or `cmd/bearings` now (C)? *Answered:* A, an internal experimental
   loop over permanent, reusable parts, removed when Bearings' B0 takes
   over (§1, §12).
3. **The kill switch:** is `stop` on the machine enough, or the
   server-side pause lock as well? *Answered:* both.
4. **`aries watch --events`,** a client-only flag over the existing
   `WatchArgs.Events`, in the dispatcher's first slice? *Answered:* yes.
5. **Designs waiting on you:** a label (`waiting:maintainer`) that the
   dispatcher skips, or rely on handoffs? *Answered:* the label (§4).
6. **Test load:** brief each run to test one package at a time, or add
   the `pgtest/HOST` lock, or raise `kern.sysv.shmmni`? *Answered:* the
   brief, and the lock in the first slice, since the workflow's
   `gate.sh --quick` runs the whole suite (§5).
7. **Reports:** where should stops, held merges and merged-but-open
   issues go? *Answered:* somewhere the maintainer sees them from any
   machine: a standing issue that mentions them, for now (§12). Reaching
   a person away from every machine, as a dark factory alerts its
   owners, needs a notification mechanism that likely involves a
   component outside Aries: aries-teizxh5h.
8. **Other harnesses:** Claude Code alone at first? *Answered:* yes; the
   maintainer tries Codex the week of 19 October 2026.
9. **Claim before launch** (§4): may the dispatcher start an issue in
   the run's session before the run exists? *Answered:* yes.
10. **Rework of others' PRs** (§8): may it claim and rework a PR whose
    session has gone, including one a person's desktop session opened?
    *Answered:* yes, under the lock, saying so on the issue; a PR its
    own runs did not open only with the label `dispatch:rework`, not
    after a grace period (§8).
11. **Fallback timer and lease:** 20 minutes and 10 minutes?
    *Answered:* yes.
