# Set up an environment

An agent uses Aries where several pieces line up: `aries` on `PATH`, the
repository's `.aries.yaml`, a way to reach the server, a credential the
server knows for a principal that is a member of the project, and the
harness's MCP entry and session-start hook. Each environment sets these
up in its own way. This page gives a short recipe for each, every one
ending in `aries doctor`, then what to do when something fails.

What `aries setup` writes for each harness is in
[Set up an agent](agents.md#set-up-an-agent), and every command in
[Using `aries`](cli.md). The examples name the server
`aries.example.com`, the person `alice` and the checkout
`/home/alice/app`; put your own in their place.

`aries doctor` checks, in order, what `aries` needs to work from where
it runs, stopping at the first step that fails, and then the agent's
environment, each step on its own
([Check a setup](cli.md#check-a-setup-aries-doctor)). Its last line is
the result: `aries works from here` when everything `aries` needs
passed, followed by `; not set up for this harness: …` for the harness's
parts that failed. Run it from the directory the agent's sessions start
in, or with `-C` naming the checkout. With no agent's harness found, as
from a terminal, the steps that read a harness's files are notes, and
the result line says how to set one up instead.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/setup-places-dark.svg">
  <img src="../assets/diagrams/setup-places.svg" alt="Four places an agent runs, side by side: a laptop, a linked worktree,
  a Claude Code cloud session and a CI job, each with its config, its
  credential, the harness's files and its check. A laptop has the
  repository's .aries.yaml or one kept untracked, a key or aries login,
  and the files aries setup --write commits; a worktree reads the main
  worktree's .aries.yaml and shares the checkout's credential and
  committed files; a cloud session's setup script writes .aries.yaml and
  sets the harness up at user scope with --global --dir, and the key is
  the variable ARIES_PRIVATE_KEY; a CI job signs in as a service
  principal with aries login --workload and has no MCP or hooks. Each
  checks with aries doctor, and each reaches the server, ariesd at
  aries.example.com, over HTTPS through the proxy HTTPS_PROXY names
  where one is set, with a CONNECT tunnel and TLS end to end inside it,
  or directly with ARIES_PROXY=off or a NO_PROXY match.">
</picture>

## A laptop

Everything is yours: your keys, your `.aries.yaml`, the project's
committed setup files.

1. Install `aries` ([Installing Aries](install.md#install-aries)).
2. Get the repository's `.aries.yaml`. Most projects commit it; for one
   that does not, a project admin gives it to you, and you keep it at
   the top of your checkout, untracked
   ([Connect a repository](cli.md#connect-a-repository)).
3. Sign in. Send a project admin the `.pub` of your key, or, where the
   server signs people in through an identity provider, run
   `aries login` ([Sign in](cli.md#sign-in)). `aries whoami` names your
   principal and the key or sign-in it used.
4. Set the agent up in the checkout: `aries setup claude-code --write`
   (or the agent you use), commit the files it writes, and approve the
   project's MCP server when the harness asks.
5. To give the agent a principal of its own rather than yours, start it
   with `ARIES_KEY_FILE` naming its key
   ([Give an agent its own identity](agents.md#give-an-agent-its-own-identity)).
6. Check, in the checkout:

   ```sh
   cd /home/alice/app
   aries doctor
   ```

From a terminal, with no sign of an agent (no harness's variable, as
`CLAUDECODE` or `CODEX_SANDBOX`, and no harness among the process's
ancestors), `doctor` checks Claude Code's files and reports what they
lack as notes, beginning `no harness found, not needed:`: `mcp`,
`approval`, `hook`, `guard` and `permissions`, where each would fail or
warn. It exits 0 when every step `aries` needs passed, and where `mcp`
or `hook` found nothing set up, the result line ends `; no agent
harness found: to set one up, run aries setup AGENT --write in the
checkout, as aries setup claude-code --write`. `--step` with one of
those steps reports it as an agent's session would, failing or
warning, since it prints no result line. To check a harness's
files as an agent needs them, name it: `ARIES_HARNESS=claude-code aries
doctor`, or `ARIES_HARNESS=codex aries doctor` for another. With a
harness named, `doctor` prints as it would to an agent: those steps
fail or warn as they do in its sessions, and every fix that is not the
agent's begins `stop and tell the user:`, which from a terminal means
you.

## A worktree

A linked worktree (`git worktree add`) reads `.aries.yaml` from the top
of the main worktree, so a worktree of a checkout that has one needs
nothing of its own. The files `aries setup` writes are committed, so
they are there too, and the guard reads its policy from `origin`'s
default branch, whatever the worktree has checked out.

```sh
cd /home/alice/app-wt
aries doctor
```

`config` names the main worktree's file, `(the main worktree's, for
this linked worktree)`. A worktree whose main checkout has no
`.aries.yaml` fails `config` as not found: put the file at the main
checkout's top.

An agent's worktree goes at `wt/ID` under the main checkout's top, ID
the issue's id, on a directory the repository ignores (Aries's own
`.gitignore` has `wt/`):

```sh
git -C /home/alice/app worktree add -b fix/ar-1-export /home/alice/app/wt/ar-1 origin/main
```

There it is inside the session's directory, so Claude Code keeps a
`cd` into it and its Edit and Write tools treat its files as the
project's, and the guard allows each step: making it, writing files,
committing, pushing and removing it. Not under `.claude/worktrees`,
which is Claude Code's own for subagents: from the main checkout the
guard's path rule on `.claude/**` refuses `git worktree add` there and
writes into it (it exempts a real linked worktree only for a call made
inside it), and Claude Code's `Edit(.claude/**)` refuses edits there
from the main checkout. Not beside the checkout either
(`/home/alice/app-wt`), where a `cd` does not last past the call.
Push in either of these forms:

```sh
git -C wt/ar-1 push -u origin fix/ar-1-export
```

or `cd wt/ar-1` in a call of its own, then `git push -u origin HEAD`.
The guard refuses `cd wt/ar-1 && git push` in one command
([The guard](agents.md#the-guard-claude-code)).

Run the gate in the worktree, never in the main checkout: `gofmt -l .`
there walks into `wt/` and judges the worktrees' files as the
checkout's, though `go vet ./...`, `go test ./...` and the linter
skip them as modules of their own, and the tests that walk the
checkout leave `wt/` out.

## A Claude Code cloud session

A Claude Code cloud session runs in a container started fresh for each
session, as root, from the cloud environment's settings and its setup
script. The setup script runs before the session and cannot read the
environment's variables, so it cannot write a key; `aries` reads the key
from a variable instead. This recipe is for an environment of your own
that is there for one checkout: the user-scope entries it writes run in
every session on the environment.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/setup-cloud-session-dark.svg">
  <img src="../assets/diagrams/setup-cloud-session.svg" alt="One cloud environment. Its setup script runs first, as root, and
  cannot read the environment's variables: it installs aries on PATH,
  writes .aries.yaml unless it is committed, sets Claude Code up at user
  scope with --global --dir, and runs aries doctor --setup last, leaving
  credential and access for the session. The session then reads the key
  from the variable ARIES_PRIVATE_KEY, runs aries -C /home/alice/app
  doctor, loads the aries MCP tools and hooks at user scope, and reaches
  the server at aries.example.com through the session's proxy,
  HTTPS_PROXY, with a CONNECT tunnel and TLS end to end inside it, or
  directly with ARIES_PROXY=off or a NO_PROXY match. Coordinators and
  workers run on two environments with the same setup script,
  alice-cloud and alice-cloud-worker, each with its own principal and
  key.">
</picture>

### 1. A principal and a key

Every session on one environment signs in with the key that environment
holds, so it is one principal to the server. Have an admin make a
principal of kind `agent`, owned by you, with no admin role, a member of
only the projects the work needs, and a key that has an end:

```sh
ssh-keygen -t ecdsa -b 384 -N '' -f ~/.ssh/alice_cloud
aries admin principal add alice-cloud --kind agent --owner alice
aries admin key add alice-cloud ~/.ssh/alice_cloud.pub --expires 90d
```

The admin adds a new key before the old one ends and then removes the
old one ([Agent principals](server.md#agent-principals)).

A coordinator and its workers on one environment would be one
principal: the same rights, told apart only by the session id each
sends, which the server does not check, so a worker could take over its
coordinator's claims. Give workers a principal of their own, for
example `alice-cloud-worker`, with its own key, on a second environment
with the same setup script, and start workers on that environment
alone. Neither principal reports `landed`: an agent passes no ci gate,
so the workflow's `ci` names a CI service or a person
([A server CI cannot reach](ci.md#a-server-ci-cannot-reach)).

### 2. Variables

Set these on the environment:

| Variable | Holds |
|---|---|
| `ARIES_PRIVATE_KEY` | The private key: its text, or for a settings page that drops newlines the base64 of the whole text on one line (`base64 -w0 ~/.ssh/alice_cloud` on Linux, `base64 -i ~/.ssh/alice_cloud` on macOS) ([A key in the environment](cli.md#a-key-in-the-environment)) |
| `GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL` | The person who answers for the work, for example `alice` and `alice@example.com`, so that a contributor agreement check sees someone who signed |
| `ARIES_PROXY` | Only where the session's proxy must be bypassed: `off` has `aries` reach the server directly rather than through `HTTPS_PROXY` ([Network](#3-network)); the session's own `HTTPS_PROXY` needs nothing set |

`ARIES_PRIVATE_KEY` is the one variable `aries` reads the key from.
Aries's own repository sets `AWX_ARIES_KEY_B64` and
`AWX_ARIES_KEY_FINGERPRINT` instead: those are the input of its
wrapper, `scripts/cloud-aries.sh`, which checks the key and exports it
as `ARIES_PRIVATE_KEY`
([Claude Code](claude-code-setup.md)). Without that wrapper, set
`ARIES_PRIVATE_KEY` and not the `AWX_` pair.

Set the author alone. Never set `GIT_COMMITTER_NAME`,
`GIT_COMMITTER_EMAIL`, `user.name` or `user.email` (in the environment,
a git config or `git -c`), nor a signing key: the harness commits and
signs as the committer with its own key, so your key never reaches an
agent, and overriding the committer leaves a signature that matches no
one, which GitHub shows as Unverified. With the author yours and the
signature the harness's, a branch's commits show Partially verified
when you have vigilant mode on, which is expected; a squash merge's
commit, which GitHub signs, shows Verified. Keep the agent in a
`Co-Authored-By:` trailer, and do not add the agent's account to a
contributor agreement check's allow list, which would exempt every
contributor's agent commits, not only yours.

A variable reaches only the sessions started after it is set. Every
process in the container holds `ARIES_PRIVATE_KEY`, and the
environment's settings keep it in plain text, so it belongs on an
environment of your own alone
([Credentials in cloud environments](security-model.md#credentials-in-cloud-environments));
for one shared with others, see
[below](#an-environment-shared-with-an-organization).

### 3. Network

Allow the server's host, `aries.example.com`, in the environment's
network settings. Over HTTPS, `aries` reaches the server through the
HTTP proxy `HTTPS_PROXY` (or `https_proxy`) names, as most cloud
sessions and CI runners set it, or directly where none is set:

- Through the proxy, `aries` asks it for a tunnel with `CONNECT
  aries.example.com:443`, so the proxy resolves the server's name, and
  runs TLS with the server inside the tunnel. The key proof is bound to
  that TLS session, which stays `aries`'s own end to end
  ([The HTTPS listener](security-model.md#the-https-listener)).
- Only an `http://` proxy is used. Credentials in its URL
  (`http://user:password@proxy.example.com:3128`, with special
  characters percent-encoded) go in `Proxy-Authorization`, and `aries`
  prints the proxy as `http://proxy.example.com:3128` alone.
- `NO_PROXY` (or `no_proxy`) names hosts reached directly, as Go reads
  it: a host and every name below it, `.example.com` for the names
  below it alone, an address or a CIDR range, `*` for all. A server on
  loopback is never reached through a proxy.
- `ARIES_PROXY=off` has `aries` reach the server directly whatever the
  other variables say; it takes no other value. `.aries.yaml`, being
  committed, names no proxy.
- A proxy that inspects TLS, terminating it with a certificate of its
  own, breaks the key proof: `aries` then says that the proxy appears
  to terminate TLS, and never falls back to a proof bound to nothing.
  Exempt the server's host from inspection, or reach it directly
  (`NO_PROXY`, `ARIES_PROXY=off`).

`doctor`'s `reach` step names the route, directly or through the
proxy, and behind one checks the `CONNECT` and TLS through it. A
setup script that bridged to the server with a `CONNECT` relay of its
own (`socat`) and an `/etc/hosts` entry, as before v0.12.0, keeps
working: `aries` now asks the proxy for the server's name itself, so
the bridge goes unused and may be dropped. Where neither route reaches the
server, run the work where one does, such as
[a local coordinator](#a-local-coordinator-that-starts-cloud-workers).

### 4. The setup script

The setup script holds no secret. It installs `aries` on `PATH`, writes
the checkout's `.aries.yaml` (which holds no secret either; leave that
step out where the repository commits the file), sets Claude Code up at
user scope for the checkout, and last runs `doctor --setup`, whose
output the setup log keeps:

```sh
#!/bin/sh
set -e
curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/vX.Y.Z/install.sh -o /tmp/aries-install.sh
sh /tmp/aries-install.sh --version vX.Y.Z --dir /usr/local/bin --require-signature
cat > /home/alice/app/.aries.yaml <<'EOF'
project: 6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f
server:
  url: https://aries.example.com
EOF
aries setup claude-code --global --dir /home/alice/app --write
aries -C /home/alice/app doctor --setup || true
```

`vX.Y.Z` stands for the release your server runs, in both places.
The script is fetched at that release's tag, not from `main`, because
the release key `install.sh` checks the signature with is written in
the script: pinning the script pins the key, and `--version` pins the
binaries it checks. `--require-signature` fails the setup, rather than
warning, where OpenSSL cannot check the signature. On a network with
an allowlist, the install needs `raw.githubusercontent.com` (the
script), `github.com` (the release) and the host GitHub redirects a
release's downloads to, `release-assets.githubusercontent.com` today.
This repository's own cloud agents install this way
([`scripts/cloud-agent-install.sh`](../scripts/cloud-agent-install.sh)).
`/home/alice/app` stands for the path the environment clones the
repository to. `aries` goes to `/usr/local/bin` because `setup --write`
runs the `aries` it writes into the hooks to check it, and refuses when
none is on `PATH`.
`--global --dir` writes the MCP entry, the hooks and the guard at user
scope, each running `aries -C /home/alice/app`
([One checkout for every session](agents.md#one-checkout-for-every-session---global---dir)).
`doctor --setup` skips `credential` and `access`, which need the
variables, and so `clock`, and its result line reads `aries reaches its server from
here; credential and access are checked in the session`. `|| true`
keeps a failure there from failing the setup; the session's own
`doctor` finds it.

### 5. Where the session starts

Start each session on the one repository it works in, where you can: it
then starts in the checkout and loads the checkout's own `.mcp.json` and
hooks as well as the user-scope ones. Claude Code loads one `aries`
entry and warns of "Conflicting scopes", which is harmless, since both
reach the same project. A session on several repositories starts in
their parent directory and reads no project's files, and the user-scope
entries still load the tools and the hooks.

A worker's worktree goes at `wt/ID` under the checkout the session
started in, as [A worktree](#a-worktree) says, and is pushed from
there with `git -C` or after a `cd` of its own.

### 6. Check from the session

In the session, run `doctor` for the checkout:

```sh
aries -C /home/alice/app doctor
```

It should show `harness` as `Claude Code, cloud session`, `credential`
as `from ARIES_PRIVATE_KEY (SHA256:…)`, `access` naming `alice-cloud`
and the project, `mcp` as defined at user scope (with a note of
"Conflicting scopes" in the checkout), `git` with the author set in the
environment, and the result `aries works from here`. In a cloud session
`gh auth status` may fail, which `gh` notes: the session reaches GitHub
through its own connection, and `doctor` notes it rather than failing.
`hook` finds the hook `--global --dir` writes when its `-C` names the
checkout the session is in, and warns, naming the directory, when it
names another. The first two lines of `prime` say the same principal
and key.

[Claude Code](claude-code-setup.md) has the harness's own page: its
setup, sign-in, session variables, guard and troubleshooting.

## An environment shared with an organization

On a cloud environment shared with an organization, every member can
read its variables in plain text, and every member's sessions on it sign
in as the one principal its key belongs to. So a shared environment
never carries your key, nor the key of a principal that is any one
person's agent. In the order to prefer them:

1. **A sign-in per session**, the direction: each session signs in as
   its own person's or agent's principal, by a workload sign-in once
   the platform gives a session a token and the server has a workload
   provider for it, with no secret in the environment at all; or by
   `aries login`, which needs a person at each session's start and so
   suits a coordinator's session, not a worker's. The workload sign-in
   for a cloud agent environment is not built.
2. **A principal of its own**, until then: a principal of kind `agent`
   named for the environment, not for a person, for example
   `team-cloud-agents`, owned by the admin who answers for the
   environment, a member of the projects the environment works on and
   of no others, with no admin role, and a key with a short end, which
   that admin rotates. Its key is the environment's `ARIES_PRIVATE_KEY`.
   Every member's work there is that principal's, told apart only by
   session ids, so it suits agent work whose claims, handoffs and
   comments need not name a person.

`aries doctor` cannot tell a shared environment from a personal one: no
harness says which it is. So it gives no warning; use a personal
environment for a key that is yours or your agent's. The rest of the
recipe is [the cloud session's](#a-claude-code-cloud-session), ending in
`aries -C /home/alice/app doctor`.

## A CI job

A CI job has no person, no `~/.ssh`, no MCP and no hooks. It signs in as
a principal of kind `service` with the token its platform gives it,
`aries login --workload github-actions` (or `google`, `azure`), and
holds no secret; where the server has no workload provider, it holds a
key in its secret store ([CI gates](ci.md),
[GitHub Actions](ci.md#github-actions),
[Service principals](server.md#service-principals)).

On GitHub Actions, the job keeps the sign-in in the runner's temporary
directory, which `aries login --workload github-actions` requires, by
`ARIES_DATA_DIR`, where `RUNNER_TEMP` is set, since a self-hosted runner's home outlives the
job, and ends it at the job's end. Its first step sets `ARIES_DATA_DIR`
for every later step, since a job's `env` has no `runner` context:

```yaml
steps:
  - shell: bash
    run: echo "ARIES_DATA_DIR=$RUNNER_TEMP/aries" >> "$GITHUB_ENV" # gone with the job
  - run: aries login --workload github-actions
  - run: aries whoami
  # … the job's work …
  - if: always()
    run: aries logout
```

When it does not work, run `aries doctor` in the job and read its
result line: the chain's steps are the job's. A job runs no agent's
harness, so `mcp`, `hook` and the other steps that read a harness's
files are notes there, and `doctor` exits 0 when `aries` works. A job
that starts an agent names its harness (`ARIES_HARNESS`), and then a
failing `mcp` makes `doctor` exit 1 even when `aries` works.

## Codex, Gemini CLI and Cursor

Each has its own MCP file, approval and hook format, which
`aries setup AGENT --write` writes and whose last step, approving or
trusting the project, is yours
([the table in Set up an agent](agents.md#set-up-an-agent)). An IDE
started from the desktop may not see your shell's variables, so a key
named by `ARIES_KEY_FILE` may not reach it
([Where each harness gets the variable](agents.md#where-each-harness-gets-the-variable)).

```sh
cd /home/alice/app
aries setup codex --write
ARIES_HARNESS=codex aries doctor
```

Run in the harness's session, `doctor` finds the harness itself; from a
terminal, `ARIES_HARNESS` makes it print a person's fixes as an agent
is told them, `stop and tell the user: …`. The
`guard` and `permissions` steps check Claude Code's files alone; for
another harness they print a note and check nothing.

Each harness has a page of its own, with its setup, sign-in, session
variables, guard and troubleshooting: [Codex CLI](codex-cli-setup.md),
[Gemini CLI](gemini-cli-setup.md), and
[Cursor and Grok](cursor-grok-setup.md), which also sets up a Grok
Build cloud agent's environment, its key an environment secret.

## Claude Desktop

Claude Desktop has no project files and no hooks: one entry for each
checkout in the app's own config, named `aries-<directory name>` and
running `aries -C DIR mcp` ([Claude Desktop](agents.md#claude-desktop)).
The app passes no environment on, so a key of the agent's own is named
in the entry:

```sh
cd /home/alice/app
aries setup claude-desktop --write --key-file ~/.ssh/alice_agent
ARIES_HARNESS=claude-desktop aries doctor
```

Then quit and reopen Claude Desktop. The tools are named
`mcp__aries-app__*`.

## A local coordinator that starts cloud workers

A coordinator agent on your own machine that starts cloud sessions as
workers is set up as [a laptop](#a-laptop), with these differences:

- **A principal of its own**, distinct from yours and from the workers'
  (`alice-cloud-worker` above), started with `ARIES_KEY_FILE` naming its
  key ([Give an agent its own identity](agents.md#give-an-agent-its-own-identity)).
- **The transport from there**: whatever reaches the server from your
  machine, HTTPS by `server.url`, or SSH where the server serves it, as
  through Google Cloud IAP with `gcloud` signed in
  ([Servers without a public IP](cli.md#servers-without-a-public-ip-google-cloud-iap)).
  The workers reach the server from their own environment, over HTTPS
  ([Network](#3-network)).
- **The cloud tools that start the sessions**, signed in as you. The
  coordinator records each worker's brief before it starts the worker
  ([Agents in Claude Code cloud sessions](agents.md#agents-in-claude-code-cloud-sessions)).

```sh
cd /home/alice/app
ARIES_KEY_FILE=~/.ssh/alice_coordinator aries doctor
```

## The forge

`aries prs merges`, `aries outcome` and `aries dispatch` read the
repository's pull requests and CI from its forge: GitHub through the
`gh` on `PATH`, or GitLab through the `glab` on `PATH`, signed in as
whoever that command is ([docs/design/forge.md](design/forge.md),
[docs/design/gitlab.md](design/gitlab.md)). `.aries.yaml` names it:

```yaml
forge:
  kind: github                  # or gitlab, or none
  url: https://git.example.com  # GitHub Enterprise Server or self-managed GitLab; leave it out for github.com or gitlab.com
```

- With no `forge:`, those commands read GitHub when `gh` is on `PATH`,
  and no forge otherwise; GitLab is read only when the setting names
  it. `kind: none` turns them off: `prs merges` refuses, `outcome`
  records the change, CI and reviews as missing, and `dispatch run`
  refuses to start, since it reads its runs' pull requests from GitHub
  alone.
- **GitLab.** `aries prs merges` reads the open merge requests through
  `glab api`. With the project's "Pipelines must succeed" on, a merge
  request's required checks are its head pipeline as a whole
  (`pipeline`) and that pipeline's jobs and trigger jobs not allowed to
  fail; with it off, none of them is. Its external status checks are
  required too, and so is `merge status` while GitLab itself says the
  change waits on its CI or its status checks. A token that may not
  read status checks reads none (GitLab answers 403), and GitLab's own
  merge gate still stops what they fail; and with "Pipelines must
  succeed" off, a merge request whose one external status check passed
  is queued whatever its pipeline says, so turn the setting on where the
  pipeline must pass. A diff GitLab cut past its limits holds the merge
  request, since a path the floor holds may be missing from it.
  `aries outcome` reads a merge request's pipelines as its CI runs
  (`--workflow` names their sources: `push`, `merge_request_event`);
  `dispatch run` refuses GitLab. The merge floor
  holds GitLab's CI paths on every forge, but not a CI file the project
  moved (its CI configuration path) or one `include: local:` names
  elsewhere: hold those with the rule's file.
- `url` is `https://` and the host alone, with no path, port or user.
  When it is not github.com, it must be the host of the checkout's
  `origin`, and `gh` is handed it as `GH_HOST`; sign `gh` in to that
  host (`gh auth login --hostname git.example.com`), yourself: the
  guard denies an agent `gh auth login`. Until gh lists that host in its `hosts.yml`, aries leaves `GH_ENTERPRISE_TOKEN` and
  `GITHUB_ENTERPRISE_TOKEN` out of gh's environment, since gh would send
  them to whatever host the setting names. For GitLab, `glab` is always
  handed its host as `GITLAB_HOST` (`gitlab.com` with no `url`), so the
  checkout's `origin` must be on that host, gitlab.com included; sign
  glab in with `glab auth login --hostname gitlab.example.com`. For a
  host other than gitlab.com, until glab's `config.yml` lists it under
  `hosts:`, aries leaves `GITLAB_TOKEN`, `GITLAB_ACCESS_TOKEN`,
  `OAUTH_TOKEN` and `CI_JOB_TOKEN` out of glab's environment. It always
  leaves `GLAB_ENABLE_CI_AUTOLOGIN` out, which would send glab to the CI
  job's own server: in a GitLab job, give glab a `GITLAB_TOKEN`.
- The setting is read when one of those commands runs, so a kind this
  `aries` does not know stops that command with a fix, not every
  command; an older `aries` warns that `forge` is a key it does not know.
- A brief's lines tagged `[github]` are kept only when the forge is
  GitHub, and those tagged `[gitlab]` only when it is GitLab
  ([dispatcher.md §7](design/dispatcher.md#7-briefs)). A brief
  takes the setting's kind alone, GitHub with no `forge:`, and needs
  neither `gh` nor `glab`; with `kind: none` it drops both. An `aries`
  released before the tag (v0.12.0 and earlier) refuses a `[gitlab]`
  tag, as any tag it does not know.

## When something fails

What an agent or a person meets first, the step of `aries doctor` that
names it, who carries the fix out, and what comes after: `retry` in
this session, `restart` in a new one, or `stop` for what the step
serves until a person acts. Run in an agent's harness, `doctor` prints a
person's or an admin's fix as `stop and tell the user: …`.

| What you see first | `doctor` step | Who | Then | Fix |
|---|---|---|---|---|
| No `mcp__aries__*` tools in the session | `mcp` | person | restart | `aries setup AGENT --write` in the checkout, and start sessions there; for Claude Code, `aries setup claude-code --global --dir CHECKOUT --write` |
| No `prime` in the session's context: the hook printed nothing | `hook` | person | restart | as for `mcp`; the hook says nothing outside an Aries repository unless `aries` was wanted there ([Session-start hooks](agents.md#session-start-hooks)) |
| The tools refuse: `no .aries.yaml from this directory`; `.aries.yaml not found here or above` | `config` | agent, person | retry, restart | the agent passes `-C` the checkout that `doctor` names one directory down; the person starts sessions in the checkout, or runs `--global --dir`; a project admin prints the file for a checkout that has none |
| `-C DIR: no such directory` | `config` | agent | retry | pass `-C` the checkout's directory as it is on this machine |
| `the session's directory DIR does not exist` | `config` | person | restart | start the session in the checkout that holds `.aries.yaml` |
| `.aries.yaml` refused: a bad value, or writable by other users | `config-file` | person | retry | the refusal's own fix, such as `chmod go-w .aries.yaml` |
| A transport the file does not name, as `ARIES_TRANSPORT=ssh` with only `server.url` | `transport` | person | retry | the refusal's fix: name the server for that transport, or unset the variable |
| `cannot resolve HOST`; `cannot connect to HOST:PORT` | `reach` | person | stop | check the host in `.aries.yaml`, and that this network resolves it; let this machine reach it (a firewall, the network's allow list), or give it a direct route or a bridge to the server; where the network has a proxy, set `HTTPS_PROXY` to it |
| `cannot resolve the proxy at http://PROXY` | `reach` | person | stop | check the proxy `HTTPS_PROXY` names, or bypass it with `NO_PROXY` or `ARIES_PROXY=off` where there is a direct route |
| `cannot connect to the proxy at http://PROXY`; the proxy `wants credentials` (407) or `refused CONNECT` | `reach` | person | stop | check `HTTPS_PROXY`, with the proxy's credentials in its URL; have the proxy allow `CONNECT` to the server; or bypass it with `NO_PROXY` or `ARIES_PROXY=off` where there is a direct route |
| `through the proxy at http://PROXY, which appears to terminate TLS` | `reach`, `access` | person | stop | exempt the server's host from the proxy's inspection, or bypass the proxy (`NO_PROXY`, `ARIES_PROXY=off`); `aries` never sends a key proof bound to nothing |
| `ARIES_PROXY takes only off …; it is "…"`; `HTTPS_PROXY names a proxy of scheme …`; `… is not an HTTP proxy` | `reach` | person | retry, stop | set `ARIES_PROXY` to `off` or unset it; have `HTTPS_PROXY` name an `http://` proxy, by its URL and port |
| `TLS with HOST:PORT failed` | `reach` | person | stop | set `server.ca` to the CA of the server's certificate, or have the operator mend the certificate |
| `server.iap needs gcloud` | `reach` | person | stop | install the Google Cloud CLI and sign it in |
| A sign-in kept here from a provider the server no longer offers | `sign-in-methods` | person | retry | `aries login` |
| `no credential here`, with the keys tried | `credential` | person | stop | set `ARIES_KEY_FILE` to a key `doctor` names in `~/.ssh`, set `ARIES_PRIVATE_KEY`, or `aries login` where the server signs people in |
| `a ssh-ed25519 key, which a server refuses unless it sets crypto: legacy_signing: allow` (warn), or `ecdsa-sha2-nistp256`: every key offered is Ed25519 or P-256 | `credential` | person | stop | make a P-384 key, `ssh-keygen -t ecdsa -b 384`, and have an admin add its `.pub` file ([Moving off Ed25519 and P-256](server.md#moving-off-ed25519-and-p-256)) |
| `its DPoP key is P-256 (ES256), which aries refuses` (warn): a sign-in kept from before | `credential` | person | stop | `aries login` |
| `ARIES_KEY_FILE names a file that does not exist yet`, as when a wrapper writes it only on its first run | `credential` | person | stop | create it before `aries` runs, or set `ARIES_PRIVATE_KEY` |
| `ARIES_PRIVATE_KEY` refused: not a key, a passphrase-protected key, or set with `ARIES_KEY_FILE` | `credential` | person | stop | the refusal's fix: an unencrypted key, or unset one of the two |
| The server refuses the key: `aries could not sign in` | `access` | person | stop | relay the server's fix, quoted; an admin adds the key. On a laptop, unsetting `ARIES_KEY_FILE` would offer your own keys instead: do it only if you mean that |
| Not a member of the project | `access` | admin | stop | a project admin runs `aries admin member add NAME` |
| `version` refused, exit code 3 | `access` | person | restart | `aries upgrade`, or have the server upgraded |
| The clock off by more than a minute (warn) or five (fail) | `clock` | person | retry | correct the machine's clock, and have it keep time by NTP |
| Another `aries` first on `PATH`, or none on it | `version` | person | restart | keep one `aries`, or `aries upgrade` |
| The project's MCP server turned off | `approval` | person | restart | approve it when Claude Code asks, or enable it with `/mcp` |
| The guard has no copy of the policy, or `origin` is not fetched | `guard` | agent, person | retry, restart | the agent runs `git fetch origin`; the person starts a new session |
| `this checkout has no remote named origin` | `guard` | person | restart | add the origin remote, or clone from it, and start a new session |
| `.aries/guard.yaml in origin/BRANCH does not load` | `guard` | person | stop | mend `.aries/guard.yaml` by pull request |
| The git configuration, the checkout's or the user's, could send a push to origin elsewhere (a `pushurl`, a URL rewrite, an include, a `config.worktree`, `core.sshCommand`, submodules pushed with it), so the guard refuses every push | `guard` | person | restart | remove it from the git configuration and start a new session |
| The guard refuses `gh api` and suggests `gh pr checks`, which the session refuses; the classifier refuses with no fix | `guard`, `permissions` | person | stop | for that need alone: allow a way in `.aries/guard.yaml` by pull request, or narrow the `permissions.deny` rule, or have the coordinator do it |
| No git author; Unverified commits where the committer is overridden | `git` | person | restart | set `GIT_AUTHOR_NAME` and `GIT_AUTHOR_EMAIL`; unset `GIT_COMMITTER_NAME` and `GIT_COMMITTER_EMAIL` |
| `gh` missing or signed out | `gh` | person | restart | install `gh`, or `gh auth login`; in a cloud session, connect GitHub to the environment (there `gh auth status` failing is only a note) |

After a fix, `aries doctor --step NAME` reruns that step, after the
steps it needs, and prints it alone, or after the earlier step that
failed, with its fixes; a step it could not reach prints
`skip` with what it needs. Run plain `aries doctor` again to see the
result line.

### Every step of `aries doctor`

The first ten steps are what `aries` needs, each needing the one
before: the first that fails stops them, and the rest print `skip`.
The last eight are the agent's environment, each checked on its own.
The names are kept from one release to the next.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/setup-doctor-steps-dark.svg">
  <img src="../assets/diagrams/setup-doctor-steps.svg" alt="The ten steps aries needs, in order, each needing the one before:
  version, harness, config, config-file, transport, reach,
  sign-in-methods, credential, access and clock; the first that fails
  stops them and the rest print skip, and --setup skips credential and
  access, and so clock. Then the eight steps of the agent's environment,
  each checked on its own: mcp, approval, hook, loaded, guard,
  permissions, git and gh. The result line says aries works from here
  when the ten passed, or aries does not work from here naming the first
  that failed, and after either, not set up for this harness naming the
  agent's steps that
  failed.">
</picture>

| Step | Checks |
|---|---|
| `version` | This `aries`'s version, and that it is the one first on `PATH` |
| `harness` | The agent's harness, from its variables, and the directory it started in; never fails. With none found, Claude Code's files are read, and with no other sign of an agent (a harness's variable, a harness among the ancestors) `mcp`, `approval`, `hook`, `guard` and `permissions` are notes where they would fail or warn, but under `--step` |
| `config` | Where `.aries.yaml` was found from `-C` or the start directory, or where the search stopped, and a `.aries.yaml` one directory down; a note while it sets `crypto.legacy_signing: allow` |
| `config-file` | The file is valid and, on Linux and macOS, writable by no one else |
| `transport` | HTTPS or SSH, from `server.url`, `server.host` and `ARIES_TRANSPORT` |
| `reach` | DNS, TCP and, over HTTPS, TLS with `server.ca`, each on its own; over HTTPS, the route, directly or through the proxy `HTTPS_PROXY` names, and behind one its `CONNECT` and TLS through the tunnel; over IAP, `gcloud` on `PATH`. Over HTTPS it names TLS's key exchange, and warns when it is no post-quantum hybrid (`X25519MLKEM768` is ariesd's default, so a proxy that ends TLS before it is the likely cause); under `server.key_exchange: hybrid`, the default, `sign-in-methods` then stops at the refusal, whose fix names the server's `key_exchange` and the opt-out, `server.key_exchange: any` |
| `sign-in-methods` | Over HTTPS, the transports, sign-in methods and providers `/.well-known/aries` offers, against a sign-in kept here |
| `credential` | What `aries` would present, in its order: a sign-in kept here, then `ARIES_PRIVATE_KEY`, `ARIES_KEY_FILE`, `key:`, the default identities and ssh-agent, by fingerprint or sign-in id alone |
| `access` | The handshake: the principal, the project and membership, and the protocol; a refusal is the server's, quoted. Over SSH it names the key exchange, and warns when it is no post-quantum hybrid (`mlkem768x25519-sha256`, OpenSSH 9.9 and later): classical SSH is warned until 31 March 2027 and refused after |
| `clock` | The server's time against this machine's |
| `mcp` | An `aries` entry the harness reads from the start directory, with `-C` where that is not in a checkout |
| `approval` | The harness's record that the project's MCP server is approved, where it keeps one |
| `hook` | The SessionStart hook, in a file the harness reads from the start directory |
| `loaded` | Always a note: whether this session's tools loaded, which the agent tells by tools named `mcp__aries__*` |
| `guard` | `.aries/guard.yaml` on `origin`'s default branch, this session's copy of it, and an allowed way for each need of an agent's workflow: push a branch, read a pull request, its checks and a job's log, take a lock |
| `permissions` | Claude Code's `permissions.deny` rules against those needs; the auto-mode classifier is noted, never checked |
| `git` | A git author is set, never printed; in a cloud session, no committer override |
| `gh` | `gh` on `PATH`, and whether `gh auth status` succeeds |

## Refusals from outside `aries`

Some refusals come from outside `aries`, and nothing `aries` writes
lifts them:

- Claude Code's auto-mode classifier has refused `aries lock acquire`,
  reads of CI logs through `gh api`, a read-only `gh pr checks`, and a
  cloud worker's message to its coordinator's session. It gives no fix.
  A call that `permissions.allow` names is not sent to it: the
  repository's maintainer adds a narrow rule by hand, as
  [agents.md](agents.md#agents-in-claude-code-cloud-sessions) gives for
  the CI reads and a worker's run slot.
- A project whose guard policy denies `gh api` outright refuses the
  read-only reads of a pull request's checks and logs, and its fix
  suggests `gh pr` and `gh run` commands, which a cloud session
  refuses; [the guard](agents.md#the-guard-claude-code) lets the
  `gh api repos/{owner}/{repo}/…` form through.
- A cloud session reaches GitHub through REST alone: `gh pr` and GraphQL
  are refused.

`doctor`'s `guard` and `permissions` steps warn when a need of an
agent's workflow has no allowed way in the session.

**What an agent does with a refusal.** A refusal by the guard, the
permission classifier or a permissions rule is final for that command
in that session. The agent does not rephrase, wrap, split or re-route
the command (another program, `env`, `curl`) to get past it. It follows
the refusal's fix if the fix applies, since the guard's fixes are ways
its rules allow; otherwise it tells the user what was blocked and
carries on with the rest of its work.
