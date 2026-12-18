# GitLab as a forge

**Design, 14 December 2026 (ar-eqcpc64n); decided the same day** (§9),
and slice 1 built with it (As built, below). The forge
layer ([forge.md](forge.md), #500) named the neutral types GitLab is
mapped to and left GitLab out. This note maps it: a second
implementation of `forge.Forge` over `glab`, the `kind: gitlab`
setting, the merge floor's GitLab paths, the brief's `[gitlab]` tag and
the guard's built-in denies for `glab`. §9 lists what the maintainer
decides; §8 splits it into pull requests.

## 1. The workload kind: already built

The issue asks for a `gitlab-ci` workload kind, an issuer per instance,
pinning `project_id` and `namespace_id`, so that docs/ci.md's GitLab
section needs no key file. #509 (ar-lgyacp7y) built it as `kind:
gitlab` (`internal/oidc/workload.go`):

| Asked | #509 |
|---|---|
| A kind for GitLab CI's ID tokens | `KindGitLab`, `"gitlab"` |
| Issuer per instance | `issuer:` is required and has no default; two instances are two providers |
| Pin `project_id`, `namespace_id` | `required: namespace_id, project_id`, refused if a rule leaves one out |
| Launch claims | `project_path`, `pipeline_id`, `job_id`, `ref`, `user_id` |
| No key file in docs/ci.md | done: its GitLab section signs in with `id_tokens:` and `aries login --workload gitlab` |

Nothing of it is left. The name stays `gitlab`, not `gitlab-ci`: it has
shipped in #509's docs and tests, and the workload kinds are named after
the platform (`github-actions` is the one exception, after GitHub's own
name for its CI). This note changes nothing in `internal/oidc`.

## 2. The setting

```yaml
forge:
  kind: gitlab
  url: https://gitlab.example.com   # self-managed; default https://gitlab.com
```

- `forge.kinds` gains GitLab: URL `https://gitlab.com`, tool `glab`,
  and the paths of §5.
- `Settings.Resolve(ghFound bool)` becomes `Resolve(found func(tool
  string) bool)`: a kind is refused when its own tool is not on `PATH`
  (`glab` for GitLab, with a fix naming its install and `glab auth
  login`). With no `forge:` key the rule stays decision 2's: GitHub
  when `gh` is on `PATH`, else none. GitLab is never chosen without the
  setting, even with `glab` on `PATH` and a gitlab.com origin: the
  setting is the one switch.
- A `url` other than gitlab.com is held, as GitHub's, to https, a host
  alone and the origin's host (`CheckOrigin`), and handed to glab as
  `GITLAB_HOST`.
- **The tokens, as decision 9.** glab sends `GITLAB_TOKEN`,
  `GITLAB_ACCESS_TOKEN` and `OAUTH_TOKEN` to whatever host it talks to.
  With a `url` set, aries leaves all three out of glab's environment
  unless glab's own configuration lists that host (the top-level keys of
  `hosts:` in `config.yml`, in `GLAB_CONFIG_DIR`, else
  `XDG_CONFIG_HOME`'s `glab-cli`, else `~/.config/glab-cli`; keys only,
  never a value, nothing logged). The same caveat as GitHub's: a file
  its user can write, so defense in depth, not a boundary.
- `internal/cli`'s `openForge` returns a `forge.Forge` (today it returns
  `*github.GitHub`), choosing `gitlab.GitLab` for the kind. Each
  consumer already declares the methods it reads.
- **The dispatcher keeps refusing GitLab** (decision 6): its sweep reads
  GitHub's merge queue. Lifting it is its own issue, filed when this
  lands.

## 3. `internal/forge/gitlab`

A package beside `forge/github`, with the same shape: `Dir`, `Host`,
`Remote`, `Environ`, `Run`, `Fetch`, `Policy`; every call through
`forge.Call`. GitLab's words (`opened`, `detailed_merge_status`,
`failure_reason`, `allow_failure`, `train`) stay in it.

**Reads through `glab api`, not glab's porcelain.** `glab mr list -F
json` and its kin print glab's own structures, which have changed
between glab releases; `glab api` prints GitLab's REST v4, which is
versioned and documented, and glab fills `:id` from the checkout's
repository as gh fills `{owner}/{repo}`. Every read below is a GET with
`--paginate` where the endpoint pages. glab's porcelain is for the
agent's own work (the brief, §6), not for aries.

| Method | `glab api` | Mapping |
|---|---|---|
| `Name()` | — | `"gitlab"` |
| `Open()` | `projects/:id/merge_requests?state=opened&order_by=created_at&sort=asc`, then for each, `…/merge_requests/IID/commits` and `…/diffs` (paths only) | `iid` → Number; `web_url`, `title`, `target_branch` → Base, `source_branch` → Branch, `sha` → Head, `draft`, `source_project_id != target_project_id` → Fork, `labels`; capped at `MaxOpen` as GitHub's |
| `Change(branch)` | `projects/:id/merge_requests?source_branch=B&state=all&order_by=created_at&sort=desc&per_page=1`, then `…/merge_requests/IID` for `head_pipeline`, then its jobs and bridges | nil when none; Checks are every job of the head pipeline |
| `Required(n)` | `…/merge_requests/IID` (`head_pipeline`), `projects/:id` (`only_allow_merge_if_pipeline_succeeds`), `pipelines/P/jobs`, `pipelines/P/bridges`, `…/merge_requests/IID/status_checks` | §3.1 |
| `Files(n)` | `…/merge_requests/IID/diffs` | §3.3 |
| `Changes(issue, branches)` | `projects/:id/merge_requests?source_branch=B&state=all` per branch, and the issue's own branch name | as GitHub's |
| `Closed(since)` | `projects/:id/merge_requests?state=closed&updated_after=SINCE` | `closed_at`; merged ones are `state=merged` and not listed |
| `Detail(c)` | `…/merge_requests/IID/commits`, `…/pipelines`, each pipeline's jobs (`include_retried=true` for failed ones), `…/notes`, `…/reviewers`, `…/versions` | §3.4 |

State: `opened` → open, `merged` → merged, `closed` → closed, `locked`
and anything else → `""`, which no reader takes for open.

Merge: `has_conflicts` true → conflicting; `detailed_merge_status` of
`unchecked`, `checking`, `preparing` or `approvals_syncing` → unknown;
otherwise clean. `detailed_merge_status`'s other values
(`not_approved`, `ci_must_pass`, `draft_status`, `need_rebase`, …) are
gates aries reads elsewhere, not conflicts.

### 3.1 Required checks: the pipeline

GitLab has no per-check required list. Its gate is "Pipelines must
succeed" (`only_allow_merge_if_pipeline_succeeds`) on the whole head
pipeline, and on Ultimate, external status checks. The mapping, as
forge.md §2 foresaw:

- With "Pipelines must succeed" on, each job of the MR's head pipeline
  **not allowed to fail** is a required check, named as the job is; a
  bridge (a trigger job, `strategy: depend`) is one too, with its
  downstream pipeline's status. A job with `allow_failure: true`
  (manual jobs by default) is not required.
- With it off, no job is required, as a GitHub branch with no required
  checks.
- Each external status check is required (`status_checks`: `passed` →
  pass, `failed` → fail, `pending` → pending). A 403 or 404 there (not
  Ultimate, or not allowed) is none, not a failure.
- No head pipeline while one is required is one required check,
  `pipeline`, pending: the merge rule holds and the dispatcher waits.

Retried jobs: the jobs endpoint lists the latest try of each by default,
which is the one that counts.

### 3.2 A job's conclusion

GitLab says why a job failed (`failure_reason`), so `infra` needs no
second read, unlike GitHub's `gh run view --job`:

| GitLab | Conclusion |
|---|---|
| `success` | pass |
| `failed`, `failure_reason` `script_failure`, `job_execution_timeout`, or any not below | fail |
| `failed`, `failure_reason` `runner_system_failure`, `stuck_or_timeout_failure`, `scheduler_failure`, `api_failure`, `runner_unsupported`, `unmet_prerequisites`, `data_integrity_failure`, `stale_schedule`, `archived_failure`, `no_matching_runner` | infra |
| `canceled` with `started_at` set | cancelled |
| `canceled` with no `started_at` | infra (never ran, as GitHub's job with no step) |
| `skipped` | skipped |
| `manual` | pending for a required job (it blocks); not read otherwise |
| `created`, `pending`, `running`, `preparing`, `waiting_for_resource`, `scheduled`, `waiting_for_callback`, or a status GitLab adds | pending |

`stuck_or_timeout_failure` is a job no runner picked up in time: the
forge's. `job_execution_timeout` is the job's own timeout: the work's.

### 3.3 Files and line counts

`merge_requests/IID/diffs` gives each file's `old_path`, `new_path`,
`new_file`, `renamed_file`, `deleted_file` and its hunks (`diff`), with
no `diff --git` header. The package writes each entry's header and
hunks into a unified diff and hands it to `forge.ParseDiff`, so the
counts and test skips are read by the one parser. A file GitLab cut
(an empty `diff`, which is how the REST entity shows a diff blanked
past its size limit; `too_large` and `collapsed` where an instance
sends them) is marked `Binary`: its counts cannot be trusted, and the
merge rule holds a test file so marked, as it does a binary one. Fail
closed. (Built: every empty diff, the review of #521; As built.)

### 3.4 Detail

- **Commits**: `merge_requests/IID/commits` (with `parent_ids`,
  `committed_date`), oldest first.
- **Runs**: each pipeline of the MR is a `CIRun`, `Workflow` the
  pipeline's `source` (`merge_request_event`, `push`, …), `Attempt` its
  order among the pipelines on its SHA (a re-run pipeline is the next
  attempt; a retried job adds no attempt). `Queue` is true for a merge
  train's pipeline (its `ref` is `refs/merge-requests/IID/train`).
  `FailedJobs` are a failed pipeline's failed jobs' names. `Workflows`
  filters by `source`.
- **Reviews**: `ChangesRequested` counts reviewers whose `state` is
  `requested_changes` (GitLab 17's request-changes review);
  `Comments` the notes that are not system notes and are on the diff
  (`type` `DiffNote`). Who wrote them is never read (decision 97).
- **Rewritten**: from `merge_requests/IID/versions`: once the commits
  are fetched, a version whose head is not an ancestor of the next
  version's is a force push. Before the fetch, or if it fails, false
  with `FetchErr` set, as GitHub's timeline read fails.
- **Fetch**: `refs/merge-requests/IID/head`, GitLab's ref for a
  change's head, fork or not.

### 3.5 Drafts and merge trains

`draft` is the `Draft:` title prefix (and `[Draft]`, `(Draft)`), which
GitLab reports as the boolean; the merge rule holds a draft as it holds
GitHub's. A merge train (Premium) refuses a draft and runs its own
pipeline on the train's ref, read as `Queue` above. `aries prs merges`
queues nothing on any forge, so the train needs no write.

## 4. glab's version

`glab api` with `--paginate` and `:id` has been in glab since 1.2x; the
package needs nothing newer. It reads `glab version` at no point: a
glab that lacks a flag fails the call, and the error is the fix's.

## 5. The merge floor

GitLab's paths join `forge.CIPaths()` and hold for every kind
(decision 4):

- CI: `.gitlab-ci.yml`, `.gitlab/**` (included CI files by convention,
  MR templates, `.gitlab/CODEOWNERS`), and `CODEOWNERS` and
  `docs/CODEOWNERS`, the other two places GitLab reads code owners from.
- Dependencies: none of GitLab's own. GitLab has no Dependabot; its
  projects use Renovate, whose files are no forge's: `renovate.json`,
  `renovate.json5`, `.renovaterc`, `.renovaterc.json`,
  `.renovaterc.json5`, and `renovate.json` and `renovate.json5` in
  `.github/` and `.gitlab/` join **every** forge's dependency paths
  (§9, question 4). Those in `.gitlab/` are held by the CI area first,
  `.gitlab/**`; held either way.

Two limits, said in setup.md: a project may move its CI file
(`ci_config_path`) or `include: local:` any path, which the floor cannot
know; and GitHub also reads `CODEOWNERS` at the root and in `docs/`,
which the floor did not hold, and now does for both.

## 6. The brief

`forgeTags` takes `[gitlab]`, and the refusal's list names it. That is
the whole code change: a GitLab project's own `.aries/brief.txt` writes
its `[gitlab]` lines. This repository is on GitHub, so its template
gains no `[gitlab]` line and keeps version 8; docs/design/dispatcher.md
§7 gains a GitLab example of the lines 4b, 6a and 12a:

```text
[gitlab] 6a. Open the MR with `glab mr create --draft --title T --description "$(cat FILE)"` from the template, …
[gitlab] 12a. Read the head pipeline with `glab ci status`, and a failed job's log with `glab ci trace JOB`.
```

(The exact commands are checked against glab's docs in the slice.)
Auto-fix stays `[desktop] [github]`: Claude Code documents it for
GitHub alone.

## 7. The guard

Built-in, unconditional (decision 3), in a new `internal/guard/glab.go`
so that it touches `ghrepo.go` and `ghapi.go` not at all:

| Deny | Fix |
|---|---|
| `glab mr merge` | merges are the coordinator's: hand off with the MR's link |
| `glab mr approve` | approval is a person's |
| `glab api` | read with `glab mr view`, `glab ci status`, `glab ci trace`; no allowance for reads, unlike `gh api` (§9, question 5) |
| `glab alias` | write the glab command out |
| `glab repo create`, `glab repo fork` | as `gh repo create` |
| `-R`, `--repo` naming other than the origin's project | name no other repository |
| `GITLAB_HOST`, `GL_HOST` or a token variable set on the command | as `ghEnvRule` |
| an MR's URL of another project as an argument | as gh's |

`builtinOptions` gains `"glab": {"-R", "--repo"}`. The origin is read
from the checkout's `origin` URL by host and full path (GitLab's
projects nest: `group/sub/project`), not by `guard.Origin`, which knows
github.com alone. The coarse copy (`coarse.go`) gains `Bash(glab mr
merge:*)`, `Bash(glab api:*)`, `Bash(glab alias:*)`, `Bash(glab repo
create:*)`, `Bash(glab repo fork:*)`, `Bash(glab mr approve:*)`, which
`aries setup` writes to `permissions.deny`.

Files touched beyond the new one: `policy.go` (the list and options),
`guard.go` (calling the glab checks for program `glab`), `coarse.go`,
their tests, and `docs/design/guard.md`. #514 and #516, open now, touch
the guard; this slice waits for both to merge.

gh's subcommand-shape reads (`ghKnown`, which holds each argument of
`gh pr create` and the rest to a shape) get no glab twin in this slice:
the denies above fail closed. A twin is a follow-up if agents on GitLab
are refused too often.

**As built (17 December 2026; ar-p7uswwem).** Built as above, plus
glab's aliases (`mr accept`, `project`), mr create's `--head` and
`--target-project`, and `GITLAB_REPO`, each read from glab's source;
nine coarse rules. The As built section's Slice 4 note has the details.

## 8. Slices

Each its own pull request, in order; 1 and 2 before a release.

1. **forge: GitLab's setting and merge reads.** `kind: gitlab`,
   `Resolve` by the kind's tool, glab's host and token environment,
   the floor's GitLab paths, `openForge` returning `forge.Forge`, and
   `forge/gitlab` with `Open`, `Change`, `Required`, `Files`; `aries prs
   merges` works on GitLab. `Changes`, `Closed` and `Detail` return a
   refusal with a fix ("not yet built for GitLab"), so `aries outcome`
   records the forge as missing. Docs: setup.md's The forge,
   forge.md, merges.md.
2. **forge: GitLab's outcome reads.** `Changes`, `Closed`, `Detail`;
   outcome-record.md.
3. **brief: the `[gitlab]` tag.** `forgeTags`, its refusal text,
   dispatcher.md §7's example.
4. **guard: glab's built-in denies.** §7, after #514 and #516.

Then a follow-up issue: the dispatcher on GitLab (its sweep's reads of
the merge train).

## 9. Decisions

Asked through the coordinator and decided by the maintainer on 14
December 2026: questions 1 to 3 and 5 to 8 as recommended; question 4
as recommended, and Renovate's files join every forge's dependency
paths (§5), in slice 1 with a test; the four slices of §8, this note in
slice 1's pull request. The questions as asked:

1. **Reads through `glab api`** (GitLab's REST v4), not glab's
   porcelain JSON. *Recommended.*
2. **Required checks**: the head pipeline's jobs not allowed to fail,
   and its bridges, when "Pipelines must succeed" is on; none when it
   is off; plus external status checks. *Recommended.* The other way:
   the pipeline's jobs always, whatever the project setting.
3. **glab's tokens**, as decision 9: with a `url` set, `GITLAB_TOKEN`,
   `GITLAB_ACCESS_TOKEN` and `OAUTH_TOKEN` left out unless glab's
   configuration lists the host. *Recommended.*
4. **The floor's GitLab paths**: `.gitlab-ci.yml`, `.gitlab/**`,
   `CODEOWNERS`, `docs/CODEOWNERS`; no dependency paths for GitLab.
   *Recommended.* And separately: should Renovate's files join every
   forge's dependency paths?
5. **The guard**: deny `glab api` outright (no read allowance as `gh
   api` has), and `glab mr approve` beside `glab mr merge`.
   *Recommended.*
6. **No `[gitlab]` lines in this repository's template**, only the tag
   and a documented example. *Recommended.*
7. **Testing**: no live GitLab in the gate (§10); the maintainer runs
   `aries prs merges` and `aries outcome` once against a scratch
   gitlab.com project before the release that ships it. *Recommended.*
8. **The workload kind**: nothing more (§1); the name stays `gitlab`.
   *Recommended.*

## 10. Testing without GitLab

- `forge/gitlab`'s tests stand in for glab by argv (`Run`), as
  `forge/github`'s do for gh: each `glab api` path answered with JSON in
  `testdata/`, written from GitLab's REST documentation for its fields
  and values. Table tests of every row of §3.2, the merge and state
  mappings, required checks with the setting on and off, a missing head
  pipeline, bridges, status checks 403 and 404, pagination, an
  unreachable glab (`Unavailable`), and diffs cut or binary.
- The diff writer of §3.3 is fuzzed into `ParseDiff`: whatever GitLab
  sends, no panic and no file counted that the entries did not name.
- The settings: `Resolve` by tool, `CheckOrigin` with a gitlab host,
  the token environment by glab's config dir on each system, as
  `forge/github`'s `hostEnv` tests do.
- The floor: the existing test that holds it to every kind's paths.
- The guard: table tests of each deny and allow, through wrappers
  and compounds, as gh's.
- A live GitLab (the CE image needs some 4 GB of memory and minutes to
  start) is not in the gate or in `smoke.sh`.

No protocol change, no server change, no new dependency: glab is a
program on `PATH`, as gh is, and links nothing.

## As built

**Slice 1, 14 December 2026 (ar-eqcpc64n).** `kind: gitlab`, the
floor's GitLab and Renovate paths, `openForge` returning a
`forge.Forge`, and `internal/forge/gitlab` with `Open`, `Change`,
`Required` and `Files`, as §2 to §5 say, except:

- **`Open` reads one list and nothing per merge request.** It leaves a
  change's commit messages and listed paths empty, where §3's table
  read each merge request's commits and diffs: `aries prs merges` reads
  each change's files in full through `Files`, and only the dispatcher,
  which refuses GitLab, reads the messages. Two calls per open merge
  request saved; slice 2 or the dispatcher's issue adds the messages
  when a reader needs them. It reads pages of 100 by `page=`, never
  `--paginate`, and stops at `MaxOpen`, the oldest first.
- **`Settings.Resolve` takes `found func(tool string) bool`**, and a
  kind whose own command is not on `PATH` is refused naming that
  command and its install page.
- **A refusal for GitLab not reached names `glab auth status`**
  (`forge.FixFor`), and `forge.Unavailable` names the command whose
  sign-in was refused; glab's `401 Unauthorized` and its `glab auth
  login` hint read as a refused sign-in, not retried.
- **`Changes`, `Closed` and `Detail` returned `gitlab.ErrNotBuilt`**,
  and `aries outcome` on a GitLab project said it did not read an
  outcome from GitLab yet and recorded the change, CI and reviews as
  missing, until slice 2 (below).
- **Every diff entry GitLab left empty is `Binary`**, a rename, a
  deletion, an added file or a mode change alike: GitLab blanks a diff
  past its size limit and gives the missing side mode `0`, so none of
  them can be told from a cut diff (the review of #521). An empty test
  file added or a test file renamed unchanged is held: fail closed. An
  entry whose text is not hunks, or that `ParseDiff` reads as more
  than one file, is `Binary` too.
- **Files come from the stored diff version of the head, and a cut
  list is refused.** `Files` reads the merge request, then its diff
  versions (`merge_requests/IID/versions`), and the files of the newest
  version whose `head_commit_sha` is the head it read
  (`versions/ID`), not `/diffs`: what it checks and the files it reads
  are one diff, whatever is pushed between the reads (the re-review of
  #521). Past its file and line limits GitLab stores only some of a
  diff's files, so it refuses (the merge rule holds) a version whose
  `state` is other than `collected` or `empty` (none given included),
  or whose `real_size` (else the merge request's `changes_count`) is
  not a plain number, ASCII digits alone, equal to the files it holds
  (`1000+`, `+1` and `-0` are not), and a merge request with no version
  of its head yet.
- **The pipeline is a required check of its own** (`pipeline`), with
  "Pipelines must succeed" on: the head pipeline's status (`success`
  pass, `failed` fail, `canceled` cancelled, `skipped` skipped, else
  pending), beside its jobs. It holds a pipeline that failed with no
  jobs (a broken `.gitlab-ci.yml`), one whose jobs are all allowed to
  fail and still run, and a bridge without `strategy: depend`. And
  `merge status`, pending, is required while GitLab's detailed merge
  status is `ci_must_pass`, `ci_still_running` or
  `status_checks_must_pass`, or is not yet computed since a push (`""`,
  `unchecked`, `checking`, `preparing`, `approvals_syncing`), a
  backstop for what the reads missed.
- **A merged-results or merge train pipeline counts as the head's only
  when it merged the head**: its commit is the merge GitLab made, so a
  head pipeline counts when its commit is the head, or when its ref is
  `refs/merge-requests/IID/merge` or `/train` and that commit has two
  parents (`repository/commits/SHA`), the second the head: the first is
  the target's tip, which a branch reset to it would match. After a
  push `head_pipeline` can still be the last head's merge pipeline,
  green, until GitLab makes a new one or for good where `rules:
  changes:` filter every job (the re-review of #521); that one is
  pending. A pipeline commit that is not a hex id is not read, and one
  GitLab answers 404 for (its merge ref collected) is pending, not an
  error that fails the whole merge request.
- **A project setting GitLab did not give is on**:
  `only_allow_merge_if_pipeline_succeeds` missing reads as "Pipelines
  must succeed".
- **The detailed merge statuses known to merge cleanly** are listed,
  and any other, one GitLab adds among them, is unknown.
- **glab is always handed its host** in `GITLAB_HOST`, a bare host as
  glab's documentation gives it, `gitlab.com` with no `url`; `GL_HOST`
  and `GITLAB_URI` are left out, so that neither the environment nor a
  remote sends it elsewhere (glab errors when no remote matches the
  host); and with no `url` the origin is held to gitlab.com too
  (`CheckOrigin`). `GLAB_ENABLE_CI_AUTOLOGIN` is always left out: with
  it, glab signs in to the CI job's own server whatever `GITLAB_HOST`
  says, so in a GitLab job glab needs a token of its own
  (`GITLAB_TOKEN`). The tokens are kept for gitlab.com, the host they
  are for when no `url` is set; for another host `GITLAB_TOKEN`,
  `GITLAB_ACCESS_TOKEN`, `OAUTH_TOKEN` and `CI_JOB_TOKEN` are left out
  unless glab's `config.yml` lists it.
- **glab's configuration directory** is found in glab's order:
  `GLAB_CONFIG_DIR`; `~/.config/glab-cli` where its `config.yml` is
  (glab's legacy place, read first); `XDG_CONFIG_HOME`'s `glab-cli`;
  then `~/Library/Application Support/glab-cli` on macOS,
  `LOCALAPPDATA`'s `glab-cli` on Windows, `~/.config/glab-cli`
  elsewhere. The system-wide `XDG_CONFIG_DIRS` is not read: where glab
  finds its file elsewhere, the host is not found and the tokens stay
  out. This order is glab's documentation's
  (`docs/source/configuration.md` in gitlab-org/cli), not checked
  against glab's code: if glab follows Go's `os.UserConfigDir` instead
  (macOS ignoring `XDG_CONFIG_HOME`, Windows using `AppData`), a
  self-managed host's tokens stay out where its file is not found,
  which fails closed.
- **`aries prs merges` says when the list reached its cap**: a forge's
  `Open` returns at most `forge.MaxOpen` (200) changes, the first its
  list gives (GitHub's newest, GitLab's oldest); a list that reaches it
  prints that the rest were not read, and `--json` gives
  `"capped": true`.
- **A url's refusal names the fix that applies**: `set forge.url to
  https://` and the origin's host, and "or leave it out" only where a
  url is set; with no origin on a host aries reads, to add one or set
  the kind to none. GitHub's refusal for a url with no origin reads so
  too.
- **Not confirmed against GitLab's API reference** (docs.gitlab.com
  could not be reached from where this was built): that
  `changes_count` and a version's `real_size` are strings that read
  `1000+` past the limits, a version's `state` values (`collected`,
  `overflow`, …), and whether a diff entry carries `too_large` or
  `collapsed`. Each fails closed whichever way GitLab answers: a count
  not a plain number equal to the files held, or a state other than
  `collected` or `empty`, holds, and an empty diff holds whatever the
  flags say.
- **Renovate's files** include `.gitea/` and `.forgejo/` `renovate.json`
  and `renovate.json5`. Renovate's `renovate` key in `package.json` is
  not on the floor, so that a `package.json` change is not held on
  every forge (decided by the maintainer, 14 December 2026).
- **`dispatch run` on GitLab** refuses with its own message, that it
  works with GitHub alone and the kind is `gitlab`, read from the
  setting before glab is looked for.

**Slice 2, 17 December 2026 (ar-5lfr646z).** `Changes`, `Closed` and
`Detail` (`detail.go`), so `aries outcome` reads a GitLab project's
merge requests, pipelines and reviews as it reads GitHub's, with no
note that they are missing; `--workflow` names pipeline sources. As
§3 and §3.4 say, except:

- **`Changes` reads the newest merge requests, not one list per
  branch.** The issue's own branch is matched by name
  (`gitx.BranchFor`), which GitLab cannot filter on, so, as GitHub's
  does, it reads the newest 500 merge requests of every state, newest
  first in pages of 100 by `page=`, once per command, and keeps those
  whose source branch is the issue's or one its handoffs named; a named
  branch the list lacks is read by its own `source_branch=` filter.
  Oldest first. When the list reaches 500, an older merge request of
  the issue's may be past it, so it fails closed unless the exact reads
  cover that: with a branch named, every branch named or matched is
  read by its own filter and the list's entries are not used; with none
  named it refuses (`gitlab.ErrCut`), since the issue's own branch is
  matched by name alone. One case is left: at the cap, when a handoff
  names one branch and the issue's own branch is another, no handoff
  names it, and all its merge requests are past the newest 500, that
  branch's merge requests are not found. A handoff that names the
  issue's branch prevents it. A list of exactly 500 is whole: the page
  after it is read, and is empty.
- **`Closed` refuses a window of more than 500** closed merge requests
  (`state=closed&updated_after=SINCE`, pages of 100), rather than
  return part of it. It pages by `created_at`, which a later update
  does not move, not by `updated_at`, which could carry a merge request
  from one page to the next between reads, and keeps each merge request
  once.
- **A time GitLab did not give is refused**: a merge request with no
  `created_at`, merged with no `merged_at` or closed with no
  `closed_at` fails the read.
- **A merged-results pipeline is on the head it merged**: its commit is
  GitLab's merge of the target and the head, so, as `Required` reads
  it, the merge's second parent (`repository/commits/SHA`) is the run's
  commit, and its attempts line up with the change's commits. One GitLab
  no longer has (404), or not a merge of two, stays on its own commit.
  A merge train's pipeline stays on its own, in the queue, as GitHub's
  merge queue runs.
- **A pipeline's attempt** is its order, by creation, among the
  pipelines on its commit of its `source`, in or out of the queue, as a
  GitHub workflow's reruns are numbered by workflow: a push pipeline and
  a merged-results one on one commit are each its first attempt, so a
  push that failed and a merged-results pipeline that passed are not
  read as a flake. A pipeline skipped is a pass, as a run skipped is;
  `manual` and any status still going or that GitLab adds is pending.
- **A fork's pipelines**: a merge request's pipelines include those
  that ran in its source fork, with the fork's `project_id`; a failed
  one's jobs and bridges are read from `projects/PROJECT_ID/pipelines/…`.
  Slice 1's `Change` and `Required` still read jobs from the target's
  project, which is filed of its own.
- **`FailedJobs` are the latest tries'**, the jobs and bridges of a
  failed pipeline that failed and are not allowed to fail, not
  `include_retried=true`: a retried job adds no attempt, and its latest
  try is what failed the pipeline. A failed pipeline whose failed jobs
  all failed for GitLab's own reasons (§3.2) is `infra`; one with no
  failed job (a `.gitlab-ci.yml` that does not parse) is a failure.
- **Rewritten** is read once the head is fetched: every earlier diff
  version's head must be in the newest version's history
  (`gitx.IsAncestor`, `git merge-base --is-ancestor`). One that is not,
  or that the repository lacks once the newest head and its history are
  fetched (a push dropped it), is a force push; only the newest head
  must be here. A fetch that failed, the newest head missing or any
  other git failure leaves the push not ruled out (`FetchErr` and
  `forge.Detail.RewriteUnread`), and the record marks `default_branch`
  missing (`git`) whatever its catch-up merges, rather than count them
  as all of them (the review of #607). A shallow clone reads an older
  head past its depth as dropped.
- **Reviews**: `reviewers` pages at 20, so it is read in pages of 100
  with `--paginate`; a 404 there (a GitLab older than reviewers'
  states) fails `Detail`, so the record says the host's part is
  missing, rather than count no changes requested.
- **Fails closed on what it does not know**: a commit without
  `parent_ids` or with an id that is not hex, a pipeline without its id
  or commit, a version head that is not hex, or an answer cut short
  (not JSON) fails the read; GitLab not reached is
  `forge.Unavailable`, as slice 1's reads.
- **Confirmed against gitlab.com's API** (a public merge request of a
  public project, read in the review of #607): a merge request's
  commits carry `parent_ids` and `committed_date`; its pipelines carry
  `project_id`, `source`, `ref`, `created_at` and `updated_at`; a merge
  request list carries `created_at`, `merged_at` and `closed_at`; and
  a reviewer carries `state`.

**Slice 3, 17 December 2026 (ar-frwfxfix).** `forgeTags` takes
`[gitlab]`, kept when the setting's kind is `gitlab` and dropped
otherwise, and the refusal of an unknown tag names `[headless]`,
`[desktop]`, `[github]` and `[gitlab]`; `[github] [gitlab]` on one line
is refused as two forge tags. As §6 said, except:

- **The template keeps version 9**, not §6's 8: brief@9 came with #592
  before this slice. This slice adds no `[gitlab]` line to it.
- **The example's commands follow glab's documentation**
  (`docs/source/` in gitlab-org/cli, read on 17 December 2026), which
  docs/design/dispatcher.md §7 now gives: the MR's text from a file on
  standard input with `glab mr create --description-file -`, glab's
  own form, in place of §6's `--description "$(cat FILE)"`, a command
  substitution, which the guard leaves undecided and the harness
  denies; the pipeline
  read with `glab ci status --branch {branch}`; a failed job's log
  with `glab ci trace JOB`, by id or name. `--description-file` is
  recent in glab: an older glab has `--description` alone.
- **`aries dispatch brief` renders `[gitlab]` lines** for a GitLab
  project, by the setting's kind alone, without `glab`; `dispatch run`
  still refuses GitLab, so no headless run gets them yet.

**Slice 4, 17 December 2026 (ar-p7uswwem).** The guard's glab denies,
as §7 says, in `internal/guard/glab.go`, except:

- **glab's aliases are denied too**: `glab mr accept`, mr merge's alias,
  and `glab project create` and `fork`, `project` being repo's alias.
  That makes nine coarse rules, not six, in the form `Bash(glab mr merge
  *)` that `coarse.go` now writes.
- **mr create's `--head` (`-H`) and `--target-project`**, which name a
  project as -R does, are held to the origin with it.
- **`GITLAB_REPO`**, which glab reads in place of -R, is denied on the
  command with `GITLAB_HOST`, `GL_HOST` and the token variables (any
  `GITLAB_`, `GL_`, `GLAB_` or `CI_` variable, and `OAUTH_TOKEN`).
  Where the session's environment sets it, glab must name the origin's
  project with -R.
- **A path given to -R** (`group/sub/project`) is read against glab's
  default host. That is `GITLAB_HOST`, `GITLAB_URI` or `GL_HOST`, else,
  in a checkout, the base remote's host, origin's where it is the only
  remote. The origin's full URL is always allowed.
- **`GITLAB_HEAD_REPO`**, which mr create reads in place of `--head`, is
  treated as `GITLAB_REPO` is for -R.
- **Known gaps** (guard.md, As built: glab):
  - a variable that holds an option, a URL or a project;
  - a -R URL on the origin's host with another port;
  - glab's choice of a base remote other than origin in a checkout with
    several, a twin of gh's `RepoOthers` that is not built, as the
    `ghKnown` twin is not (ar-tku7cfkg).

Each deny beyond §7's table was read from glab's source
(gitlab-org/cli): the `accept` alias in `mr/merge/mr_merge.go`, the
`project` alias in `project/repo.go`, mr create's `head` and
`target-project` options in `mr/create/mr_create.go`, `GITLAB_REPO` in
`cmdutils/repo_override.go`, `GITLAB_HEAD_REPO` in
`mr/create/mr_create.go`, the reading of a path against the default
host in `glrepo/repo.go`, that host set to the base remote's in
`cmdutils/factory.go`, and `GITLAB_URI` in `config/schema.go`. Decided
by the maintainer through the coordinator, 17 December 2026.

docs/design/guard.md (As built: glab) has the details.
