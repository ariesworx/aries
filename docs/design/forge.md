# One forge layer: `internal/forge` and the `forge:` setting

**Design, 14 December 2026 (ar-2rkysguc); decided the same day** (§9),
and built with it. Aries read GitHub through three interfaces, each with
a gh wrapper of its own, chosen because `gh` was on `PATH`:
`merges.Forge` (`Open`, `Required`, `Diff`), `dispatch.Forge` (`PR`,
`Open`) and `outcome.Host` (`Changes`, `Closed`, `Detail`).
[prs-check.md §5](prs-check.md#5-the-ci-host-behind-one-interface)
planned one package for them. This note makes it, names the
neutral types that GitLab and Bitbucket will be mapped to, adds the
setting that chooses the forge, and says what the brief, the guard
and the merge floor take from it. It is the ground of the GitLab and
Bitbucket work (ar-eqcpc64n, ar-otuyrp5u), which is not in it.

A *forge* is the host of a repository's changes and its CI: GitHub's
pull requests and Actions, GitLab's merge requests and pipelines,
Bitbucket's pull requests and Pipelines. The glossary's word is
*forge*; *CI host* in older notes means the same.

## 1. The layer

| Package | Holds |
|---|---|
| `internal/forge` | The `Forge` interface and its neutral types (`types.go`); the `forge:` setting, its check and what it resolves to (`settings.go`); `Call`, each command's timeout, retry and `Unavailable` (`call.go`, as before); `ParseDiff`, git's unified diff read into files (`diff.go`, moved from `internal/merges`) |
| `internal/forge/github` | `GitHub`, the one implementation, over `gh`: the reads of `internal/merges/github.go`, `internal/dispatch/exec.go`'s `GH` and `internal/outcome/github.go`, joined. GitHub's words stay in it |
| `internal/cli/forge.go` | `openForge`, the one place a command chooses its forge: from the setting, and with none, as before |

The interface is the union of the three it replaces:

| Method | Reads | Used by |
|---|---|---|
| `Name()` | the kind, as a record names its host | outcome |
| `Open()` | the open changes, oldest first, with their fields, merge state, labels, commit messages and listed paths | merges, dispatch |
| `Change(branch)` | a branch's change with all of its checks on its head | dispatch |
| `Required(n)` | a change's required checks on its head | merges, dispatch |
| `Files(n)` | a change's files against its base, from its diff | merges |
| `Changes(issue, branches)`, `Closed(since)` | an issue's changes; those closed unmerged over a window | outcome |
| `Detail(change)` | a change's commits, CI runs, review counts and force pushes, and its commits fetched | outcome |

Each consumer declares the methods it reads, over the forge's types
(`merges.Forge`, `dispatch.Changes`, `outcome.Host`), so that its tests'
fakes stay small; `*github.GitHub` satisfies all three. The dispatcher's
own `Forge` (`PR`, `Open` in its own summary form) stays, and
`dispatch.ForgeOf` adapts the forge to it: its loop's fakes did not
change.

## 2. The neutral types

| Type | Values | GitHub's, which `forge/github` maps |
|---|---|---|
| `State` | `open`, `merged`, `closed` (closed without a merge) | `OPEN`, `MERGED`, `CLOSED` and `mergedAt` |
| `Merge` | `clean`, `conflicting`, `unknown` (not computed yet) | `mergeable`: `MERGEABLE`, `CONFLICTING`, `UNKNOWN` |
| `Change` | number, URL, title, base, branch, head, state, draft, fork, merge state, labels, commit messages, files, checks, opened, merged and closed times | `gh pr list`, `gh pr view` |
| `Check` | name, required, conclusion, link | `gh pr checks --required` (buckets), `statusCheckRollup` |
| `Conclusion` | `pass`, `fail`, `pending`, `infra`, `cancelled`, `skipped` | below |
| `File` | path, old path, lines added and removed, test skips added | `gh pr diff`, read by `ParseDiff` |
| `Detail`, `Commit`, `CIRun` | as `internal/outcome` had them | `gh run list` and view, `gh api` reads |

A check's conclusion:

- **`infra` is the forge's failure, never the work's**: a check that
  failed to start, went stale, or was cancelled before its job ran a
  step (`gh run view --job`, read only for a cancelled check). The
  dispatcher counts it toward no stop.
- **`cancelled` stays its own** (decision 7): a check cancelled after it
  ran. The dispatcher counts it a failure, as it did; the outcome record
  gives it the cause `infra`, as it did.
- **`skipped` is its own** for a check, so that the merge rule holds on a
  required check that was skipped, as it did on gh's `skipping`; the
  dispatcher counts it a pass, as it did. A CI run skipped is `pass`, as
  the outcome record had it.

Required checks are what the base branch requires: GitHub's
`gh pr checks --required`. A forge whose gate is a whole pipeline
(GitLab without external status checks) maps each job not allowed to
fail to a required check; a forge that cannot say which checks are
required infers them from its branch rules (Bitbucket). The consumers
do not change.

## 3. The setting

In `.aries.yaml`:

```yaml
forge:
  kind: github                  # or gitlab (gitlab.md), or none
  url: https://git.example.com  # GitHub Enterprise Server; default https://github.com
```

- **With no `forge:` key**, a command reads GitHub when `gh` is on
  `PATH` and no forge otherwise, as aries chose before the setting
  (decision 2). `kind: none` turns the forge's features off: `aries prs
  merges` refuses, `aries outcome` records the change, CI and reviews as
  missing, and the dispatcher refuses to start (§6).
- **`url` defaults to the kind's own.** Any other is held to `https://`
  and a host name alone: no userinfo, port, path, query or fragment, no
  address, nothing a shell reads. It is handed to `gh` as `GH_HOST`, for
  GitHub Enterprise Server.
- **A `url` other than the kind's own must be the host of the
  checkout's `origin`** (`git remote get-url origin`). `.aries.yaml` is
  a file an agent can edit in a worktree, and `gh` sends its sign-in for
  a host to that host (`GH_ENTERPRISE_TOKEN` to any host that is not
  github.com): the setting may only name the forge the checkout already
  pushes to. The default host needs no check, since gh then reads the
  checkout's own remote.
- **The enterprise tokens go only to a host gh already knows.** gh
  sends `GH_ENTERPRISE_TOKEN` or `GITHUB_ENTERPRISE_TOKEN` to any host
  that is not github.com, and the origin check is all that binds `url`:
  an agent that can edit `.aries.yaml` may move the origin too. So with
  a `url` set, aries leaves both variables out of gh's environment
  unless gh's `hosts.yml` lists that host, that is, unless the person
  signed gh in to it (decision 9). `hosts.yml` is read from gh's
  configuration directory as gh finds it (`GH_CONFIG_DIR`, a relative
  one from the repository, else `XDG_CONFIG_HOME`'s `gh`, else on
  Windows `APPDATA`'s `GitHub CLI`, else `~/.config/gh`; on Windows a
  variable's name matches without regard to case, for the lookup and
  for the tokens left out); only its top-level keys, the host names, are
  read, never a value, and nothing of it is logged (rule 2). A key must
  equal the host: one with a port or a trailing dot does not. A file
  that is not a regular file, or cannot be read or parsed, lists no
  host, so the tokens stay out. gh's own sign-in for a host it lists is
  unchanged. **`hosts.yml` is a trust root its user can write**, and so
  can an agent that runs as that user: an agent that writes the host
  into it gets the tokens sent there. This check is defense in depth
  against a moved `url`, not a boundary. Two things narrow it
  (ar-qeuzucwc, from #500's review): the dispatcher's runs get none of
  `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN` and
  `GITHUB_ENTERPRISE_TOKEN` (dispatcher.md, As built: the run's
  environment drops gh's tokens), so a run's gh uses its stored sign-in
  alone; and the guard's built-in rules deny `gh auth login`, `gh auth
  token`, `gh config set` and writes to gh's configuration directory
  (guard.md §14, As built: gh's sign-in), so an agent under the guard
  cannot add a host to `hosts.yml` or read gh's token. An agent with no
  guard, or a program the guard does not read, still can.
- **It is read where a command needs the forge, not when the file is.**
  A kind a newer aries knows, or a URL this one refuses, does not stop a
  teammate's older aries reaching the server; the command that needs the
  forge refuses with its fix. An older aries that does not know `forge:`
  at all warns that the key is unknown and reads GitHub through gh, as
  before.

The setting is the repository's, in the committed file, not the
server's: the forge is where the repository's changes are, which every
clone shares, and it chooses which command aries runs on the person's
machine, which the server never does (decision 67).

## 4. The merge floor

The floor's CI and dependency areas hold **every known forge's** paths,
whatever the setting says (decision 4): `forge.CIPaths()` and
`forge.DependencyPaths()`, GitHub's `.github/workflows/**`,
`.github/actions/**`, `.github/CODEOWNERS` and `.github/dependabot.yml`,
GitLab's (`.gitlab-ci.yml`, `.gitlab/**`, `CODEOWNERS`,
`docs/CODEOWNERS`; [gitlab.md §5](gitlab.md#5-the-merge-floor)), and
Bitbucket's (`bitbucket-pipelines.yml` and its kin) when its issue adds
its kind. Renovate's files, no forge's own, are in every forge's
dependency area. A repository may carry another forge's files (a
mirror), and a setting an agent can edit must not lift a path from the
floor. A test holds the floor to every kind's paths.

## 5. The brief

A template line may carry a **forge tag**, `[github]`, kept only when
the forge's kind is GitHub; it combines with a harness tag in either
order, at most one of each (decision 5):

```text
6. Push, and open one PR titled `type: …` from the repository's template, …
[github] 6a. Where `gh pr` fails (…), do not open it through `gh api`, …
[desktop] [github] 7. Right after opening the PR, turn on Auto-fix: …
```

Template version 8 tags the repository's gh lines: the sentences that
name `gh` or Auto-fix moved to lines of their own, and the step around
them stays untagged, so that another forge's brief keeps the step and
adds its own commands. **A brief's forge is the setting's kind alone**
(decided 14 December 2026, finding 2 of #500's review): `aries dispatch
brief` renders with `forge.kind`, and with no `forge:` key with GitHub,
whether `gh` is on the coordinator's `PATH` or not. A brief runs
nothing, so it looks for no command, and a missing `gh` never refuses
a brief or changes its text or hash; the commands that run gh keep
decision 2. A setting written wrong (a kind this aries does not know,
`GitHub` among them, or a `url` with no kind) is refused with its fix,
as the commands refuse it, since that depends on the file alone.

A tag is a bracketed word of lowercase letters: after a known tag, an
unknown one (`[gihtub]`, a newer aries's `[gitlab]`) is refused as a
first one is, so a misspelled or unknown tag never renders into a
brief; a bracketed word of another shape (`[NOTE]`) is the line's text,
as version 7 rendered it.
The dispatcher's headless briefs render with GitHub, the one forge it
starts on. `kind: none` drops the tagged lines. Claude Code's Auto-fix is documented for GitHub alone, so on
another forge the memory `workflow`'s Auto-fix step (step 11 at its
revision 7) reads "none".

## 6. The dispatcher

The dispatcher reads its runs' changes and the sweep's from the forge
through `dispatch.ForgeOf`, and refuses at start, with a fix, when the
forge is not GitHub: kind `none`, or no setting and no `gh` (decision 6).
It was built against GitHub's checks and merge queue; each forge's
issue lifts the refusal for its kind once the sweep's reads are mapped.

## 7. The guard

The guard's built-in denies for a forge's command (`gh pr merge`, `gh
api`, `gh alias`, `gh repo create` and `fork`, and `gh -R` held to the
origin) **always apply, whatever the setting says** (decision 3): a
setting an agent can edit never loosens a deny. GitLab's and
Bitbucket's issues add their commands' denies to the built-in list the
same way, unconditionally. What the setting may choose is what a
project allows (its `.aries/guard.yaml`) and the wording of a fix; with
one forge built there is nothing yet to choose, and the guard reads no
setting.

The guard knows GitHub's remotes (`guard.Origin` reads `github.com`
URLs alone): on a GitHub Enterprise Server checkout a `gh -R` or a
change's URL is refused as not the origin's, failing closed, until the
guard learns the configured host.

## 8. What did not change

No protocol change, no server change and no new dependency. The gh
commands are the same, except that the list of open pull requests now
asks once for what merges and the dispatcher each asked for
(`--json …,mergeable,labels,commits,files,isCrossRepository`), and a
required check gh calls `cancel` is read with `gh run view --job` for
merges too, which only the dispatcher did. Visible changes: `aries prs
merges` names a held check's conclusion in the neutral words (`lint
skipped`, `lint cancelled`, `lint infra`) where it gave gh's bucket
(`skipping`, `cancel`), and its refusal without a forge names the
setting; `aries outcome`'s note without a forge says why.

One fix came with the move. The diff parser `internal/merges` had ended
a hunk at its first added line that held no test skip, so a removed
line or a `t.Skip` after it went uncounted, and an added line whose
text began `++ ` was read as the next file's header and renamed the
file. `forge.ParseDiff` reads each hunk to its end, so `aries prs
merges`' tests condition now holds test files that lose a line after an
added one, which it passed before (merges.md, As built); and a file
the diff gives as binary (`Binary files … differ`, `GIT binary patch`)
is marked so (`File.Binary`), and a test file changed as binary holds
the tests condition, since what it loses cannot be counted. A pull
request state gh leaves empty, or one it adds, is no state rather than
open: the merge rule never takes it for open, and the dispatcher skips
an issue whose handed-off branch has such a PR (`pr-state`: it may
still be open; upgrade aries) rather than start a run beside it.

## 9. Decisions

Asked through the coordinator and decided by the maintainer on 14
December 2026, each as recommended:

1. **The setting** is a mapping, `forge: {kind, url}`, the URL
   defaulting per kind; a URL other than the default goes to gh as
   `GH_HOST`, held to https and a host alone, and to the origin's host.
2. **With no `forge:` key**, GitHub when `gh` is on `PATH`, else none,
   as before; `kind: none` turns the forge's features off.
3. **The guard**: every forge's built-in denies always apply; the
   setting picks only allow rules and fix wording.
4. **The merge floor** holds every known forge's CI and configuration
   paths always.
5. **The brief**: a `[github]` line tag that combines with `[headless]`
   and `[desktop]`; the gh lines tagged and the template's version
   raised.
6. **The dispatcher** refuses a forge other than GitHub at start, with a
   fix.
7. **`cancelled`** stays apart from `fail` and `infra`; the
   dispatcher's rule is unchanged.

Decided on #500's review, the same day:

8. **A brief's forge** is the setting's kind alone, GitHub with no key;
   no gh check (§5).
9. **The enterprise tokens** are left out of gh's environment for a
   `url` host gh's `hosts.yml` does not list (§3).

The research behind the plan, the three forges compared on what Aries
needs (their CLIs, drafts, labels, line counts, required checks, merge
queues, CI triggers, workload identity and rate limits), is the
maintainer's note *Aries forge support: GitLab, Azure DevOps and
Bitbucket* (27 October 2026); its recommendation is GitLab first, then
Bitbucket Cloud.
