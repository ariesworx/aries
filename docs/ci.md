# CI gates: checks and landing from CI

A [ci gate](concepts.md#ci-gates) holds work back until CI reports a
check, such as `build` or `test`, passed on the issue the work depends
on. It is also how Aries tells *closed* from *landed*: an agent closes
an issue when it thinks it is done, and the check `landed` is reported by
the job on the default branch after the merge.

CI reports the way any client does: the job runs `aries` as a principal of
its own. ariesd polls nothing, receives no webhook, and calls no CI
host but to read the platform's published signing keys, which check a
job's token ([design §20.4](design/aries.md#204-how-ci-results-reach-the-server)).
Read [What this costs](#what-this-costs) before you set it up.

## Set it up

1. **A service principal for CI, signed in by a trust rule.** On a
   server with HTTPS whose operator set up the platform under
   `workload: providers` ([Service principals](server.md#service-principals)),
   a GitHub Actions job signs in with the OIDC token GitHub gives it,
   and nothing is stored anywhere. A server admin adds a principal of
   kind `service`, owned by the person who answers for it, and a trust
   rule that names the repository by its immutable ids:

   ```sh
   aries admin principal add ci-example --kind service --owner alice
   aries admin trust add ci-example-ci --principal ci-example --provider github-actions \
       --claim repository_owner_id=111111111 --claim repository_id=123456789
   ```

   `gh api repos/example/app --jq '.owner.id, .id'` prints the two ids.
   A rule matches a token whose claims each equal the rule's, exactly; it
   must pin both ids, which GitHub never reuses, where a repository's
   name can be renamed or taken again. Pinning more narrows it, as
   [What this costs](#what-this-costs) says: `--claim
   event_name=pull_request` for a rule that admits pull requests' jobs
   alone, `--claim ref=refs/heads/main --claim event_name=push` for the
   `landed` job, or `--claim environment=release` for a job of a
   protected environment. A job of a pull request carries
   `ref=refs/pull/N/merge`, so a rule pinned to `refs/heads/main` does
   not admit it. `aries admin trust show NAME` prints what a rule pins,
   and a job no rule admits is refused with the claims of its own token
   a rule would pin.

   A GitLab CI job signs in the same way with its ID token, by a rule at
   a provider of kind `gitlab` that pins the project's
   `namespace_id` and `project_id` ([GitLab CI](#gitlab-ci)); another
   CI that gives a job an OIDC ID token (CircleCI, Bitbucket Pipelines,
   Buildkite, Jenkins with an OIDC plugin) by one at a provider of kind
   `oidc`, whose settings name the claims a rule must pin
   ([Service principals](server.md#service-principals)).

   A CI system with no workload identity, or a server that serves SSH
   alone, uses a key of the principal's own instead, with an end:

   ```sh
   ssh-keygen -t ecdsa -b 384 -N '' -C ci-example -f ci-example
   aries admin principal add ci-example --kind service --owner alice   # a server of many projects
   aries admin key add ci-example ci-example.pub --expires 90d
   ```

   On a server of one project, add a line to `authorized_keys` instead
   ([Principals](server.md#principals)). Store the contents of
   `ci-example` as the secret `ARIES_CI_PRIVATE_KEY`, then delete both
   files. Never name the secret `ARIES_KEY_FILE`, which `aries` reads as
   a path.

2. **A path from CI to the server.** The job connects as `aries` does
   from a laptop, with the repository's committed `.aries.yaml`: over
   HTTPS by `server.url`, or to sshd on a server that serves SSH, at a
   public address or through
   [Google Cloud IAP](cli.md#servers-without-a-public-ip-google-cloud-iap)
   with `gcloud` signed in within the job.

3. **The gates.** Whoever plans the work adds them; the agents' `gate`
   tool adds only human gates:

   ```sh
   # ar-c3d4 waits until CI reports build passed on ar-a1b2's branch
   aries gate add --kind ci --check build --issue ar-a1b2 --approver ci-example --blocks ar-c3d4
   # record whether ar-a1b2 landed; nothing waits on it
   aries gate add --kind ci --check landed --issue ar-a1b2 --approver ci-example
   ```

   An issue has one ci gate for each check. To hold another issue behind
   the same check, `aries dep add ar-e5f6 GATE`.

4. **The workflow.** Add one of the examples below. Each runs on every
   pull request or merge request and on the default branch, and passes
   `--optional`, so a branch that names no issue, or an issue with no gate
   for the check, reports nothing and does not fail the job.

## How a job finds its issue

`aries gate pass --check build --from-branch` reads the branch from the CI
system's variables (`GITHUB_HEAD_REF`, `GITHUB_REF_NAME`,
`CI_MERGE_REQUEST_SOURCE_BRANCH_NAME`, `CI_COMMIT_BRANCH`, in that
order; `GITHUB_REF_NAME` only where `GITHUB_REF_TYPE` is `branch`), since CI checks out a detached HEAD, and else from git. The
server reads the issue from the branch with the project's prefix, as
`aries start --new-branch` names one: `feature/ar-a1b2-parse-the-config` is
`ar-a1b2`, and so is `alice/feature/ar-a1b2`.

After a merge the default branch names no issue, so the `landed` job
passes `--from-commit`: the issue named by HEAD's `Aries: ar-a1b2`
trailer, or else the branch a merge commit merged (`Merge pull request
#12 from example/feature/ar-a1b2-…`, `Merge branch 'feature/ar-a1b2-…'
into 'main'`). A squash merge keeps neither unless the squashed message
holds the trailer: on GitHub, make the default squash message the pull
request's title and description, and put `Aries: ar-a1b2` in the
description.

To keep a pull request from merging without the trailer, this
repository runs `internal/tools/trailer` on every pull request
(`.github/workflows/trailer.yml`, which a project can copy: it needs the
tool, which reads the commits with `git log` and the trailer with
`internal/gitx`, as `aries land` does). It fails unless a commit from the
pull request's base to its head, merge commits left out, ends with an
`Aries: ar-a1b2` trailer, and every such trailer names the same issue.
Its failure says which fix to make: amend a commit with `git commit
--amend --trailer "Aries: ar-a1b2"`, or push an empty one (`git commit
--allow-empty -m "Name the issue" --trailer "Aries: ar-a1b2"`); the
squash keeps either. A pull request with no Aries issue takes the label
`no-issue`, which only someone with write access can add; the check runs
again when a label changes, and the exemption is printed. Dependabot's
pull requests are skipped by the workflow itself. The job is skipped on
the merge queue's run, so that the check can be required in branch
protection, which is a repository setting and not part of the workflow.

`--issue ID` and `--branch NAME` name the issue directly, and `aries gate
pass GATE` reports on a gate by its id.

## Who may report

Only a principal the gate names (`--approver`), and only from a CI job's
session or that principal's own terminal: never from an agent's session.
`aries` runs in the session `ci` where `CI=true`, as GitHub Actions and
GitLab CI set it, or where `ARIES_SESSION=ci`, unless an agent harness
names its own session. A job on a CI system that does not set
`CI=true` (Jenkins; Azure Pipelines, which sets `TF_BUILD`) sets
`ARIES_SESSION=ci` itself, or else it reports from the session `cli`, a
person's terminal ([Other CI systems](#other-ci-systems)). Under an
agent harness, `ARIES_SESSION=ci` is refused without `CI=true`
([Sessions](agents.md#sessions)), so such a job that runs a harness
sets `CI=true` too. From the session `ci` the report is a
service principal's, by its key or a workload sign-in: a principal of
kind `person` is refused there with `forbidden`, whatever the client's
environment says, since an agent holding a person's key could take that
session. The person reports from their own terminal instead. On a
server of one project without `kinds:`, where no principal has a kind,
this does not apply ([Principal kinds](server.md#principal-kinds)).
Nobody else passes or fails a ci gate, an admin included: an admin waives one
(`aries gate waive GATE --reason TEXT`), as any gate. Human gates are
unchanged: only their approvers, from their own terminals; the session
`ci` does not pass one.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/ci-report-dark.svg">
  <img src="../assets/diagrams/ci-report.svg" alt="A CI job runs aries in the session ci as the service ci-example,
  signed in with aries login --workload github-actions, on the branch
  feature/ar-0000abcd-parse. It sends gate pass or gate fail with --check
  build --from-branch to ariesd serve, which finds ar-0000abcd's ci gate
  for build, ar-0000gate. A pass closes the gate, and ar-0000c3d4, which
  it held, becomes ready and its assignee is told; a failure keeps its
  evidence, leaves the gate open or reopens a passed one, and tells the
  holder. A report from an agent's session, from a principal the gate
  does not name, an admin included, or from a person's key in the session
  ci is refused with a fix; one from an older run than the gate's last,
  or a pass of a gate that has passed, changes
  nothing.">
</picture>

A pass closes the gate, and the issues it held become ready. A pass of a
closed gate changes nothing, so a rerun is harmless. A failure keeps its
evidence (`--sha`, `--url`, `--reason`), leaves the gate open, and puts
a `gate.failed` item, with the evidence, in the inbox of the issue's
holder, in the session that holds it, and of its assignee if that is
someone else. A later pass tells them too. A failure on a gate that had
passed reopens it, unless it comes from an older run. A failure on a
gate an admin waived is refused: rearm it first. Evidence is at most the
server's `gate_evidence_bytes` (1,024 bytes) in all, a URL is `http` or
`https` with no user or password, and evidence that looks like a secret
is refused. `gate.fail` and every other gate command fail at once when
the server cannot be reached; nothing is queued.

## Runs that finish out of order

Each report carries its run's number, which `aries` reads from
`GITHUB_RUN_NUMBER` (GitHub Actions) or `CI_PIPELINE_IID` (GitLab CI),
or from `--run N`: it rises with each run of the workflow, and stays
the same when a run is retried, so the workflows below send it with no
change. The server takes no report of a lower run than the gate's last
one, so a slow run of an older commit that fails after a newer one
passed does not hold the work back again, and one that passes after a
newer one failed does not let it through. The one exception fails
closed: a failure of the very commit that last passed (`--sha`, whole
or abbreviated) reopens the gate whatever its run. A report that loses
so exits 0, changes nothing, and says which run it lost to. Reports
without a number are taken in the order they arrive, as before, and
`aries gate rearm` starts the order again for a gate that passed or was
waived, for a workflow whose numbering started over; it refuses an open
gate. GitHub numbers each workflow's runs on their
own, so report a check from one workflow only.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/ci-run-order-dark.svg">
  <img src="../assets/diagrams/ci-run-order.svg" alt="Four reports on one gate, in the order the server takes them. Run 42
  passes build at commit 4d5e6f7 and the gate closes; run 41, of the
  older commit 0a1b2c3, fails after it and changes nothing; run 40 fails
  4d5e6f7, the commit that last passed, and the gate reopens whatever its
  run; aries gate rearm forgets the last run, so the next report starts
  the order again.">
</picture>

## GitHub Actions

`.github/workflows/aries.yml`, beside your build. The `report` job runs
after `build` whether it passed or failed, signs in with the job's OIDC
token, and tells Aries which:

```yaml
name: aries
on:
  pull_request:
  push:
    branches: [main]
permissions:
  contents: read
jobs:
  build:
    runs-on: ubuntu-latest
    timeout-minutes: 30
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - run: make test # your build and tests

  report:
    needs: build
    if: ${{ !cancelled() }}
    runs-on: ubuntu-latest
    timeout-minutes: 10
    permissions:
      contents: read
      id-token: write # the job's OIDC token, which aries exchanges
    steps:
      - name: Keep the sign-in in the runner's temporary directory
        shell: bash
        run: echo "ARIES_DATA_DIR=$RUNNER_TEMP/aries" >> "$GITHUB_ENV" # gone with the job
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - name: Sign in to aries
        run: |
          curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh -s -- --require-signature
          echo "$HOME/.local/bin" >> "$GITHUB_PATH"
          "$HOME/.local/bin/aries" login --workload github-actions
      - name: Report the build
        if: github.event_name == 'pull_request'
        env:
          RESULT: ${{ needs.build.result }}
          SHA: ${{ github.event.pull_request.head.sha }}
          RUN: ${{ github.server_url }}/${{ github.repository }}/actions/runs/${{ github.run_id }}
        run: |
          verb=fail
          if [ "$RESULT" = success ]; then verb=pass; fi
          aries gate "$verb" --check build --from-branch --optional --sha "$SHA" --url "$RUN" --reason "build: $RESULT"
      - name: Report landed
        if: github.event_name == 'push' && needs.build.result == 'success'
        env:
          RUN: ${{ github.server_url }}/${{ github.repository }}/actions/runs/${{ github.run_id }}
        run: aries gate pass --check landed --from-commit --optional --sha "$GITHUB_SHA" --url "$RUN"
      - name: Sign out of aries
        if: always()
        run: aries logout
```

`aries login --workload github-actions` makes a key for the job, asks
GitHub for the job's OIDC token for the server's audience bound to that
key, and exchanges it at the server for a sign-in as the service the
trust rule names, of scope `ci`, which every later `aries` of the job
presents. It lasts the rule's lifetime, an hour by default, and
`aries logout` ends it at the job's end, so that a matrix of jobs does
not fill the rule's `grants_per_trust_rule`. The sign-in and its key
are kept in `ARIES_DATA_DIR`, in the runner's temporary directory,
emptied after each job, which the job's first step writes to
`GITHUB_ENV` for every later step (a job's `env` cannot name it:
GitHub gives it no `runner` context, and refuses a workflow whose job's
`env` uses one, running none of its jobs); `aries login --workload github-actions` refuses
to run on a runner without it, since a self-hosted runner's home
outlives the job. `id-token: write` is the report job's alone, and
nothing is stored in the repository's secrets. GitHub gives a pull
request from a fork no OIDC token, so the report fails there; never
switch to `pull_request_target`, which would run the fork's code with
the base repository's permissions. `actions/checkout` is pinned by
commit, as every action should be; update the pin with the version you
use.

The `Report landed` step reports the one commit the push left at the
head of the default branch. A push that carries several, as a merge
queue's batch or a push of more than one commit does, needs the job
below, which reports each.

**With a stored key** (a server with SSH alone, or no workload provider
for GitHub): give the job the key as the [GitLab section](#gitlab-ci)
says for a server with no `gitlab` provider, written under `umask 077`
by the shell's own `printf` so that it is in no command line and no
log, with only its path in `GITHUB_ENV`,
and removed in a step that always runs:

```yaml
      - name: Connect to aries
        env:
          ARIES_CI_PRIVATE_KEY: ${{ secrets.ARIES_CI_PRIVATE_KEY }}
        run: |
          umask 077
          key="$RUNNER_TEMP/aries-ci-key"
          printf '%s\n' "$ARIES_CI_PRIVATE_KEY" > "$key"
          echo "ARIES_KEY_FILE=$key" >> "$GITHUB_ENV"
```

## Landed from CI on every push

Where CI can reach the server, a job on every push to the default
branch reports `landed` for each commit the push brought, as `aries
land` does on a person's machine ([below](#a-server-ci-cannot-reach)),
with no person's machine in the loop: an issue whose pull request
merged closes, landed, minutes after the merge, whoever is away.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/ci-landed-dark.svg">
  <img src="../assets/diagrams/ci-landed.svg" alt="A merge into main whose commit has the trailer Aries: ar-0000abcd is
  reported by aries land, from a job on every push, as the service
  ci-landed in the session ci, or from a person's terminal, by aries land,
  its hook or the pull job, as one of @admins in the session cli. Each
  sends gate pass --check landed: the first report makes ar-0000abcd's
  landed gate, from the workflow's ci, and a pass ticks the items bound to
  landed. When every required check passed and no acceptance item, review,
  holding gate or open child is left, the closing pass closes the issue
  with reason landed, ends its claim and tells its assignee, and closes a
  parent whose last open child it was; otherwise it stays in_progress,
  awaiting landing. After a revert, aries gate fail --check landed, by one
  the workflow's ci names, reopens the gate, unticks those items and
  reopens the issue, and a parent its close landed, with reason check
  failed.">
</picture>

1. **The service principal, its rule and its membership.** A server
   admin adds a service owned by the person who answers for it, a
   member of the project, and a trust rule that admits this one job:
   the repository by its ids, the default branch, the push event and
   the workflow file. `OWNER/REPO` is the repository's, and `gh api
   repos/OWNER/REPO --jq '.owner.id, .id'` prints its two ids:

   ```sh
   aries admin principal add ci-landed --kind service --owner alice
   aries admin trust add ci-landed-push --principal ci-landed --provider github-actions \
       --claim repository_owner_id=111111111 --claim repository_id=123456789 \
       --claim ref=refs/heads/main --claim event_name=push \
       --claim workflow_ref=OWNER/REPO/.github/workflows/aries-landed.yml@refs/heads/main
   ```

   A server of many projects makes the principal a member of the
   project of the admin's connection (`aries admin member add` for
   another). The same workflow run for a pull request, by hand or on
   another branch, and every other workflow, are admitted by no rule.
2. **The workflow's `ci`.** The project's
   [workflow](concepts.md#the-workflow) names the service among those
   who report its checks, beside the role `@admins` if a person's `aries
   land` should still count, and a project admin applies it:

   ```yaml
   ci: [ci-landed, "@admins"]
   ```

3. **The job.** `.github/workflows/aries-landed.yml`, which the trust
   rule names:

   ```yaml
   name: aries-landed
   on:
     push:
       branches: [main]
   permissions:
     contents: read
   jobs:
     landed:
       runs-on: ubuntu-latest
       timeout-minutes: 10
       permissions:
         contents: read
         id-token: write # the job's OIDC token, which aries exchanges
       steps:
         - name: Keep the sign-in in the runner's temporary directory
           shell: bash
           run: echo "ARIES_DATA_DIR=$RUNNER_TEMP/aries" >> "$GITHUB_ENV" # gone with the job
         - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
           with:
             fetch-depth: 0 # the history back to the push's before
         - name: Write .aries.yaml
           if: vars.ARIES_YAML != ''
           env:
             ARIES_YAML: ${{ vars.ARIES_YAML }}
           run: printf '%s\n' "$ARIES_YAML" > .aries.yaml
         - name: Sign in to aries
           run: |
             curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh -s -- --require-signature
             echo "$HOME/.local/bin" >> "$GITHUB_PATH"
             "$HOME/.local/bin/aries" login --workload github-actions
         - name: Report landed
           env:
             BEFORE: ${{ github.event.before }}
             BRANCH: ${{ github.ref_name }}
           run: aries land --from "$BEFORE" --branch "$BRANCH"
         - name: Sign out of aries
           if: always()
           run: aries logout
   ```

   The job connects with the repository's committed `.aries.yaml`; a
   repository that commits none keeps its text, which holds no secret,
   in the repository variable `ARIES_YAML`, and the job writes it.
   Such a repository can also put `if: vars.ARIES_YAML != ''` on the
   job, so that it is skipped, not failed, where the variable is not
   set: on a fork, or before the server is ready. Aries's own
   repository runs the job so (`.github/workflows/aries-landed.yml`,
   which a test holds to this one, but for that line and its install
   step, which runs the `install.sh` of the commit it checked out,
   `sh ./install.sh --require-signature`, rather than `main`'s). A job
   that should not take whatever `main` holds can fetch `install.sh`
   at a release's tag and pass `--version` instead.

   The workflow has no `concurrency` group: GitHub keeps one run of a
   group running and only one waiting, and cancels the waiting run when
   a third arrives, so pushes in quick succession, as a merge queue
   makes them, would lose the commits of the run it cancelled. Each
   run reads only its own push's commits, and reports in any order
   come to the same end, so the runs need not wait for each other.
4. **The first push.** Once the variable is set and the rule applied,
   the next push to the default branch runs the job: its log shows
   `aries land` reporting each commit's issue, or skipping one that
   names none, and `aries gate list --all` shows the `landed` gates it
   passed, by the service, whose issues close once nothing else waits.

What it does, and what it does not:

- **Every commit of the push.** `aries land --from` the push's `before`
  reads the commits after it along the default branch's first parents,
  at most 500, and reports `landed` for the issue each names, as on a
  person's machine; one that names none is skipped with a note. A push
  of more than 500 commits fails the run, which reports none of them:
  run `aries land --from` a nearer commit by hand. The
  first push of the branch has no commit before it, which GitHub sends
  as forty zeros: `aries land` then reads HEAD alone.
- **From the session `ci`.** Where `CI=true` and no agent harness names
  a session, `aries land` reports from the session `ci`, which a
  sign-in needs scope `ci` or `cli` to take; on a person's machine it reports from
  the session `cli`, as before. The events name `ci-landed`.
- **A second report changes nothing.** A pass of a gate already passed
  is a no-op, so this job, a person's `aries land`, the `post-merge`
  hook and the pull job may all run over the same commits, and a rerun
  of the job reports nothing twice: its log says `already landed` for
  each commit another run reported first.
- **A run that cannot reach the server fails**, at the sign-in or at the
  first report, and lands nothing past the commit it stopped at;
  nothing is queued. Re-run the failed job (GitHub runs it again for
  the same push, so the same commits), or let a person's `aries land`
  or the pull job catch up: the next push reports only its own
  commits. A force push to the default branch, whose `before` is gone
  from the history, fails it the same way.
- **What a pass is worth.** The service's pass is what the default
  branch held when GitHub ran the job for the push, as far as the rule
  admits that job alone: whoever can push to the default branch, or
  change this workflow there, can make it report. A person's pass
  through `@admins` is what their checkout saw, as much as their key.
  Both may stand on one gate, since the first pass decides it and a
  later one, by either, changes nothing; a failure, as a revert's, is
  reported by `aries gate fail` and reopens it whoever passed it.

## GitLab CI

In `.gitlab-ci.yml`, beside your build's jobs. The job signs in with
the ID token GitLab gives it, and nothing is stored anywhere. The
server's operator adds the instance under `workload: providers`, with
its URL as the issuer, which has no default:

```yaml
workload:
  providers:
    - name: gitlab
      kind: gitlab
      issuer: https://gitlab.example.com
```

A server admin adds the trust rule, pinning the project's group and
the project by their ids, which GitLab never reuses (the project's
page shows its id; `glab api projects/example%2Fapp` prints both as
`namespace.id` and `id`):

```sh
aries admin trust add ci-example-gitlab --principal ci-example --provider gitlab \
    --claim namespace_id=72 --claim project_id=1234
```

More claims narrow it: `--claim ref=main --claim ref_protected=true`
for the `landed` job, `--claim pipeline_source=merge_request_event` for
merge requests' jobs alone. The job asks for its token in `id_tokens:`,
with the server's audience (`workload: audience`, by default the
server's URL), in `ARIES_WORKLOAD_TOKEN`, and `aries login --workload
gitlab` exchanges it. The token's audience is fixed by the file, not
chosen at the job's key, so it is bound to no key: the server takes it
once, only within `workload: fresh` (2 minutes) of its issue, and only
if issued since the server last started. GitLab issues it as the job
starts, so sign in first thing: use an image with `aries` in it, or
install it before anything else, as below. The token must name the
server's audience alone: give `aud:` one value, not a list. Keep the
sign-in in the job's own directory with `ARIES_DATA_DIR`, which
`aries login --workload gitlab` refuses to go without in a GitLab
job: a shell or self-hosted runner's home outlives the job, and a
job canceled or timed out runs no `after_script`.

```yaml
stages: [test, report]

test:
  stage: test
  script:
    - make test # your build and tests

.aries:
  stage: report
  variables:
    ARIES_DATA_DIR: $CI_PROJECT_DIR/.aries # cleaned at the next job's checkout
  id_tokens:
    ARIES_WORKLOAD_TOKEN:
      aud: https://aries.example.com # the server's workload: audience
  before_script:
    - curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh -s -- --require-signature
    - export PATH="$HOME/.local/bin:$PATH"
    - aries login --workload gitlab
  after_script:
    - aries logout

build passed:
  extends: .aries
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
      when: on_success
  script:
    - aries gate pass --check build --from-branch --optional --sha "$CI_COMMIT_SHA" --url "$CI_PIPELINE_URL"

build failed:
  extends: .aries
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
      when: on_failure
  script:
    - aries gate fail --check build --from-branch --optional --sha "$CI_COMMIT_SHA" --url "$CI_PIPELINE_URL" --reason "pipeline failed"

landed:
  extends: .aries
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
      when: on_success
  script:
    - aries gate pass --check landed --from-commit --optional --sha "$CI_COMMIT_SHA" --url "$CI_PIPELINE_URL"
```

The image the report jobs run in needs `curl`, `git` and CA
certificates. A rule that does not pin `ref` or `ref_protected` admits
a merge request pipeline of any branch, which is what lets them
report; that is the cost [What this costs](#what-this-costs) names.
A merge request from a fork whose pipeline runs in the parent project
carries the parent's `namespace_id` and `project_id` while running the
fork's code, so a rule for anything beyond reporting a check, such as
`landed`, should pin `ref_protected=true` too.

A server that serves SSH alone, or one with no `gitlab` provider,
takes a key of the principal's instead, best one that ends (`aries
admin key add NAME FILE --expires 90d`): store it as a CI/CD variable
`ARIES_CI_PRIVATE_KEY` of type *File*, which GitLab writes to a file
whose path is the variable's value, and in `.aries` set
`ARIES_KEY_FILE: $ARIES_CI_PRIVATE_KEY` under `variables:` in place of
`id_tokens:`, `aries login` and `aries logout`.

**Another CI with ID tokens.** A platform that gives a job an OIDC ID
token is a provider of kind `oidc`, whose settings name the claims a
rule must pin (`required`) and those that say which run it was
(`launch`); the job puts its token in `ARIES_WORKLOAD_TOKEN` and runs
`aries login --workload oidc` first thing, as above. CircleCI, whose
token's audience is the organization's id:

```yaml
workload:
  providers:
    - name: circleci
      kind: oidc
      issuer: https://oidc.circleci.com/org/00000000-0000-4000-8000-000000000000
      audience: 00000000-0000-4000-8000-000000000000
      required: [oidc.circleci.com/org-id, oidc.circleci.com/project-id]
      launch: [oidc.circleci.com/vcs-ref]
```

and in the job, `ARIES_WORKLOAD_TOKEN="$CIRCLE_OIDC_TOKEN_V2" aries
login --workload oidc`. Bitbucket Pipelines' token is
`BITBUCKET_STEP_OIDC_TOKEN` (`required: [workspaceUuid,
repositoryUuid]`). None of these is bound to the job's key, and none
has been run against the real platform.

## Other CI systems

`aries` reads only `CI=true` to know it runs in a CI job, and only
GitHub Actions' and GitLab CI's variables for a run's number and
branch. On
another system, the job says what `aries` would otherwise read:

- **The session.** Set `ARIES_SESSION=ci` in the job, or `CI=true`,
  and both where the job runs an agent harness ([Who may
  report](#who-may-report)). In Jenkins, `environment { ARIES_SESSION =
  'ci' }` in the pipeline; in Azure Pipelines, `variables: {
  ARIES_SESSION: ci }` in the pipeline's YAML.
- **The run's number.** Pass `--run`: `--run "$BUILD_NUMBER"` in
  Jenkins, `--run $(Build.BuildId)` in Azure Pipelines. Without it the
  reports carry no number and are taken in the order they arrive, so a
  slow run of an older commit can overturn a newer one's ([Runs that
  finish out of order](#runs-that-finish-out-of-order)).
- **The issue.** Name it with `--issue ID` or `--branch NAME`, or use
  `--from-commit`; `--from-branch` reads only git's branch there, and a
  detached checkout has none.

This is a decision, not a gap: `TF_BUILD`, `JENKINS_URL` and the other
systems' variables do not count as `CI=true`. `JENKINS_URL` is often set
in a person's own shell for the Jenkins command line, and `CI=true` is
the one variable that lets an agent harness's command take the session
`ci`; each variable added would be one more an agent could set. The
line in the job is explicit, and the session `ci` is still only a
[service principal's](#who-may-report).

## The deps check

`deps` is a check like `build`: a job that runs the repository's
dependency policy on a pull request's branch and fails it when the
branch breaks the policy. It matters most for work agents do, since an
agent can add a dependency in a line of `go.mod` and nobody reads it. The
policy and the job are the repository's, not the server's: the server
never sees a repository, so Aries only holds the issue behind the gate
you add, and an agent cannot pass it (rule 12: a `ci` gate is passed by
the CI principal, or waived by an admin with a reason).

What the job holds, and where each part is kept:

- **An allowlist.** Every dependency the manifests name directly has a
  line in a file of the repository that says its scope, license, date and
  reason, added in the pull request that adds the dependency, by an
  agent or a person, and a person's review of that pull request admits
  it. Aries's is `deps.allow`.
- **The manifests against the allowlist, both ways.** A dependency the
  manifests name that the file does not list fails, and so does a line
  for something no manifest names. Aries's tests also hold what each
  binary links, every workflow's Actions (pinned by commit, with a
  version comment) and the tools the gate script runs.
- **A cooldown.** A version the branch takes was published at least 14
  days before (30 for a new major version), unless the pull request is
  labeled `security-fix`, which skips the wait and not the review.
- **A timeout on every job**, so a hang ends there.

Aries runs this on its own pull requests: [`deps.yml`](../.github/workflows/deps.yml)
runs `go test ./internal/depcheck/` with `ARIES_DEPS_BASE` set to the
pull request's base, and the job `deps` fails the pull request if any
part is broken. `ci.yml` runs the same tests in the `go-test` job as well,
so the dependency tests cannot be skipped, but `deps` names what failed
and is the check to require in branch protection (a setting of the
repository, the maintainer's). The cooldown is the part that needs the
base and the module proxy, so only `deps` runs it.

To report the result to Aries as a gate, add a job that runs your
policy, and report it the way `build` is reported, with the check
`deps`:

```yaml
  deps:
    runs-on: ubuntu-latest
    timeout-minutes: 10
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - run: make deps # your policy: allowlist, cooldown, pins
```

then in the `report` job, `needs: [build, deps]`, and one more step
beside `Report the build`:

```yaml
      - name: Report the dependency check
        if: github.event_name == 'pull_request'
        env:
          RESULT: ${{ needs.deps.result }}
          SHA: ${{ github.event.pull_request.head.sha }}
          RUN: ${{ github.server_url }}/${{ github.repository }}/actions/runs/${{ github.run_id }}
        run: |
          verb=fail
          if [ "$RESULT" = success ]; then verb=pass; fi
          aries gate "$verb" --check deps --from-branch --optional --sha "$SHA" --url "$RUN" --reason "deps: $RESULT"
```

On GitLab, a `deps` job in the `test` stage and two report jobs like
`build passed` and `build failed` with `--check deps`. The gate that
holds the issue is added like the others:

```sh
aries gate add --kind ci --check deps --issue ar-a1b2 --approver ci-example
```

The gate does not yet appear by itself when a branch changes a manifest:
someone adds it, as for `build`. Having `start` add it is planned for
1.x ([supply-chain design](design/supply-chain.md), slice SC9).

## A server CI cannot reach

A server CI can reach is landed by the job of [Landed from CI on every
push](#landed-from-ci-on-every-push). A server on a laptop, or behind a
VPN or an IAP a hosted runner cannot use, never hears from it, nor from
the `landed` step of the GitHub Actions example. There are four ways out,
in the order [design §21.8](design/aries.md#218-when-ci-cannot-reach-the-server)
recommends them for one maintainer:

1. **`aries land`, on a person's machine.** After a `git pull` of the
   default branch, it reads each commit since the last it reported and
   reports `landed` for the issue each names, with the commit as the
   evidence, from your own terminal:

   ```sh
   git switch main && git pull
   aries land
   ```

   A commit names its issue as `gate pass --check landed --from-commit`
   reads it: an `Aries: ID` trailer, else the branch a merge commit
   merged. One that names none is skipped, with a note; so is one whose
   issue neither requires `landed` under the
   [workflow](concepts.md#the-workflow) nor has a `landed` gate someone
   added. For an issue that requires it, the first report makes the
   gate, and a pass that leaves nothing else open closes the issue,
   landed. The gate is the workflow's: its `ci`
   names the principal who runs `aries land` (`ci: [alice]`), or the
   role `@admins` (`ci: ["@admins"]`), which lets whoever is a project
   admin when the commit lands report it, as a person from their own
   terminal (never a service principal, an agent or a CI job), and keeps
   a person's name out of a committed file, and the report is a person's act, so it is made from the session `cli` whatever session an agent
   harness names, and it is refused under an agent harness (in a CI job, where
   `CI=true`, it is the job's, from the session `ci`: [Landed from CI
   on every push](#landed-from-ci-on-every-push)). What a pass is worth is
   what your checkout of the default branch saw, as much as your key.

   - **Where it starts.** The last commit reported is kept per server
     and project in aries's data directory (`landed`; see [Where it is
     kept](cli.md#where-it-is-kept)). The first run, with none kept,
     reads HEAD alone, so that a long history is not reported by
     accident: `--from COMMIT` reports the commits after COMMIT. It
     reads at most 500 commits, along first parents.
   - **Running it twice changes nothing.** A report of a gate already
     passed is a no-op, so a second run, or a run on two machines, is
     harmless, and says so: a new pass prints `landed`, a repeat
     `already landed` (`already waived` for a gate an admin waived),
     followed by a count when any was a repeat. `--json` marks each
     repeat `"already": true`. `--dry-run` asks the server nothing, so
     it says `would report landed` either way.

     ```text
     $ aries land --from 1f0c2d3e4a5b
     28c3f6c33e8a ar-a1b2 already landed (gate ar-c3d4)
     9e8d7c6b5a49 ar-e5f6 landed (gate ar-g7h8)
     1 already landed, 1 new
     ```
   - **Offline it reports nothing and remembers nothing.** A report is
     never queued ([When the server cannot be reached](cli.md#when-the-server-cannot-be-reached));
     run it again when the server answers, and it reads the same
     commits. A refusal, such as a principal the gate does not name,
     stops it at that commit, which the next run reads again.
   - **Only on the default branch.** On another branch it refuses, as
     what it would report is not merged. `--branch NAME` names the
     default branch when git cannot tell; `--dry-run` says what would be
     reported and keeps nothing.
   - **A `post-merge` hook.** `aries setup post-merge` prints a git hook
     that runs `aries land --hook` after each pull that merges, and
     `--write` makes it. It never writes unasked, never replaces a hook
     of someone else's (add the line to it by hand), and `--remove`
     takes out only its own. As a hook, `aries land` says nothing off the
     default branch and exits 0 whatever happens, so it never fails a
     pull.
   - **A scheduled pull.** The hook runs only on a pull, and nothing
     pulls unless a person does, so merged issues stay open until they
     do. `aries setup pull-job` prints, and with `--write` makes, a job of
     your own that runs `aries pull-job --run` every 15 minutes
     (`--every DURATION`, at least one minute): a launchd agent on macOS
     (`~/Library/LaunchAgents`), a systemd user service and timer on
     Linux (`~/.config/systemd/user`), a Task Scheduler task on Windows.
     Each run does nothing off the default branch; on it, it fetches and
     fast-forwards only, and only when no tracked file has changes (a
     checkout with commits of its own is left alone, never merged or
     reset), and then, on every run, reports landed for the commits not
     yet reported, so a checkout that something else moved (a desktop
     app cutting a worktree, say) is landed too. It reports from the
     session `cli`, with `ARIES_SESSION`, `CLAUDE_CODE_SESSION_ID`,
     `CLAUDE_SESSION_ID` and `CI` cleared, and writes one line per run to
     `pull-job.log` in aries's data directory. It never writes unasked,
     replaces nothing that is not its own, and `--remove` takes out only
     its own job. **Trust:** the job is your key, unattended: what it
     reports is worth what your checkout saw, and nobody reviewed it as
     a person would a pull. **Auth:** it fetches with git, with nothing
     to type: a public repository over HTTPS, a credential helper, or an
     ssh key in an agent the job's session can reach. Aries's key is
     your default identities, or the file `--key-file PATH` names, which
     goes in the job's command line (a path, never the key; never a
     project's file).
2. **A runner inside the network, or a tunnel.** The workflow above on a
   self-hosted runner that reaches the server, or with Tailscale,
   WireGuard or an IAP tunnel (design decision 65). A pass is worth what
   it is above.
3. **A relay that polls the host's API.** A client process holding a host
   token, built outside ariesd if asked ([design §20.4](design/aries.md#204-how-ci-results-reach-the-server)).
   Deferred.
4. **No required checks.** `checks: []` in the [workflow](concepts.md#the-workflow):
   the default items stay, and ending an issue is a person's again.

`build`, which only CI runs, cannot be reported this way: leave it out of
`checks`, and keep "CI green on the PR" an item the agent ticks.

## Locks in CI

A [lock](concepts.md#locks) guards what runs around a job: a deploy, a
shared environment. Its hold is its holder's, a principal, session and
machine, and only that holder renews or releases it: a job on another
runner, or a later job of the same workflow, is refused, even in the
session `ci`. So take, renew and release a lock in one step, with
`aries lock run`, which renews the hold while the command runs and
releases it when the command exits:

```sh
aries lock run deploy/prod --wait -- ./deploy.sh
```

Do not `aries lock acquire` in one job and `aries lock release` in
another. A hold left by a runner that died lapses at its lease (15
minutes unless `--for` says otherwise); a project admin may release it
sooner from their own terminal, `aries lock release NAME EPOCH`. Two
concurrent jobs of one service principal on runners whose machines the
server cannot tell apart (`record_machine: off`, or `hash` with no key)
are one holder: give each a session, `ARIES_SESSION=ci-$RUN_ID`.

## What this costs

Plainly, as [design §20.4 and §20.13](design/aries.md#2013-what-this-does-not-solve)
put it:

- **A pass is worth what the trust rule admits.** Whoever can edit the
  workflow in a job the rule admits can pass the gate: a pull request
  runs the workflow file from its own branch, so anyone who can push a
  branch, and so change the workflow in it, gets a job that a rule
  pinning only the repository admits, which can report `build` passed.
  Narrow the rule to what the job needs: `event_name=pull_request` for
  the build report, `ref=refs/heads/main`, `event_name=push` and the
  workflow file's `workflow_ref` for `landed` ([Landed from CI on every
  push](#landed-from-ci-on-every-push)), `environment=NAME` for a protected environment whose
  reviewers GitHub enforces, or `job_workflow_ref` to a reviewed
  reusable workflow at a branch nobody pushes to unreviewed. Branch
  protection and required checks stay the host's job; a ci gate adds a
  record and a hold, not a guarantee that the build was honest.
- **Nothing is stored, and a sign-in lasts an hour.** With a trust rule,
  no key or secret lives in the CI system; a job's sign-in lasts the
  rule's lifetime, an hour by default and at most `workload:
  max_token_lifetime` (6 hours), and is bound to a key the job made and
  never leaves the runner. A token copied from a job's log is useless
  without that key, and GitHub's own token is exchanged once, within 2
  minutes of being issued, and only with the key its audience names.
  `aries admin trust disable NAME` stops a rule at once, and ends the
  sign-ins it gave, with their connections; every sign-in names its
  rule and the run it was for (`run_id`, `run_attempt`, `workflow_ref`, `actor_id`,
  `event_name`, `ref`) in the audit stream.
- **A stored key lasts until it ends or is revoked.** Where a CI system
  has no workload identity, it holds a private key in its secret store.
  Give it an end with `--expires`, and revoke it with `aries admin key
  remove FINGERPRINT` when it may have leaked; that closes its
  connections too.
- **The CI principal has a member's rights.** It can create, update,
  close and comment on issues like any member, until decision 8 gives
  narrower roles; a sign-in of scope `ci` runs no admin op and decides
  no person's gate. Give it a principal of its own, a `service` with an
  owner, never a person's, so that what it does shows under its name and
  it can be disabled alone.
- **CI needs a network path to the server:** its HTTPS URL, or on a
  server that serves SSH a public port, or IAP with `gcloud` signed in
  inside the job, which is another credential in the job.
- **The session `ci` is not a credential.** Anyone holding the key or
  the sign-in can set `CI=true`. Refusing an agent's session is a speed
  bump against an agent that signs in as CI, not a wall. The wall is
  the principal's kind, which the server reads from the key or the
  sign-in: an agent principal cannot report a ci gate at all, a person's
  reports none from the session `ci`, and neither an agent nor a
  service can decide a human gate, whatever session it sends.
- **Evidence is text others read.** It is shown to every member and to
  agents, as data. Do not put secrets in a reason or a URL; the server
  refuses what looks like one, which is no promise that it finds every
  secret.
- **A revert un-lands an issue only when it is reported.** Nothing
  watches the default branch for reverts. After one, a principal the
  gate names reports the check failed (`aries gate fail --check landed
  --issue ID`): the gate reopens, and where the workflow requires
  `landed`, the items bound to it untick and the issue reopens, with a
  parent its close landed. `aries gate rearm GATE` reopens the gate
  alone. Work already started on what the gate held goes on.

Not yet run on GitHub's or GitLab's hosted runners: the end-to-end tests
(`TestCIGate` and `TestWorkloadEndToEnd` in `internal/e2e`) run the same
`aries` commands, with the same variables, against a real daemon, the
second against a stand-in for GitHub's token endpoint and issuer.
