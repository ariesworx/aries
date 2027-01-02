# Aries

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/icon/aries-dark.svg">
    <img src="assets/icon/aries.svg" alt="Aries" width="96" height="96">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/ariesworx/aries/actions/workflows/ci.yml"><img src="https://github.com/ariesworx/aries/actions/workflows/ci.yml/badge.svg" alt="ci"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0--only-blue.svg" alt="License"></a>
</p>

**An issue tracker, shared memory and coordination layer for AI coding
agents.** When several agents work on one codebase, across sessions,
machines and models, they take the same work twice, forget what the
last session learned, and call work done that never merged. Aries gives
them one server that says who holds what, what is ready, what was
learned and what has really landed. Agents reach it through MCP (Model
Context Protocol); people use the same tracker from the command line.

It is for a developer running agents on their own repositories, a team
running one server for its people and agents, and anyone weighing
whether to adopt it: [Where to start](#where-to-start) has a path for
each.

> **Status: v0.13.0 is the current release.** Aries is pre-1.0 and not
> ready for production use yet. A release authenticates people and
> services by keys; sign-in at an identity provider is built but not
> part of what a release promises
> ([decision 91](docs/design/aries.md#14-decisions)). v0.13.0 is
> post-quantum by default and refuses Ed25519 and P-256 keys: read
> [Upgrading to 0.13](docs/upgrade-to-0.13.md) before upgrading. The
> [changelog](CHANGELOG.md) says what each release added, and the
> [roadmap](docs/roadmap.md) what is built.

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/diagrams/readme-architecture-dark.svg">
  <img src="assets/diagrams/readme-architecture.svg" alt="aries, a command line for people and an MCP server for agents,
  connects to ariesd serve over HTTPS, or over SSH through sshd and
  ariesd stdio when the server turns SSH on. ariesd serve keeps a control
  schema and a schema for each project in
  Postgres.">
</picture>

`aries` (Linux, macOS, Windows) is a command line for people and an MCP
server for agents. `ariesd` (Linux) applies every change in order and
records each as an event in Postgres. [How Aries works](docs/concepts.md)
explains the ideas.

**The agents it works with.** `aries setup` writes the MCP config, an
instruction pointer and a session-start hook for Claude Code, Codex
CLI, Gemini CLI, Cursor, VS Code (its hooks a Preview feature) and
Junie (its hook global only); for JetBrains AI Assistant, the rule and
the MCP JSON to paste in the IDE; and for Claude Desktop, an entry in
the app's config
([Set up an agent](docs/agents.md#set-up-an-agent)). Any other agent
that speaks MCP over stdio can run `aries mcp` itself, without the hook.

**Event export.** `ariesd` can POST each request it answers, each
usage write and each event of a project's log as CloudEvents to one
URL, off until `events.url` is set
([Event export](docs/server.md#event-export)). `aries events` reads a
project's event log by sequence number, as a feed does, and
`aries-relay`, a binary of its own, carries both to NATS, core or
JetStream, or to stdout
([Running aries-relay](docs/relay.md)).

**Deployment.** A release publishes the production `ariesd` image
([Production ariesd image](docs/deploy/ariesd-image.md)), and a Helm
chart, a preview in v0.13.0, runs it on Kubernetes
([Kubernetes](docs/deploy/kubernetes.md)).

## What adopting Aries means

**What agents do differently.** A session:

1. starts with `prime`: its work, its inbox, the ready queue and the
   project's pinned memories;
2. takes an issue with `start`, which claims it under a lease;
3. comments as it goes, and keeps what the next session needs with
   `remember`;
4. ends with `handoff` or `finish`.

A claim lapses within 15 minutes of an agent's process ending, and the
issue is ready again. A session that hangs while its process lives
keeps its claim unless its guard has reported it at work and then gone
quiet ([Idle claims](docs/design/idle-claims.md)). An agent that lost
its claim cannot close work someone else has since taken. Results are
capped at about 2,000 tokens, and every refusal names the next step
([Agents](docs/agents.md),
[A session](docs/concepts.md#a-session-start-and-finish)).

**What people do differently.** People file and order the work, decide
the gates that need a person, and review and merge. With a project's
workflow, an issue closes when its change lands, not when an agent says
it is done ([The workflow](docs/concepts.md#the-workflow),
[CI gates](docs/ci.md)). The inbox, the digest and the live board show
what agents did and what waits on you.

**What must run.**

- One server: `ariesd` and Postgres 16 or newer, on Linux. Your own
  Linux machine, WSL2 or a Linux VM will do for one developer
  ([What a server needs](docs/server.md#what-a-server-needs)).
- `aries` on each machine where a person or an agent works.
- A key for each person, and one for each agent that should act as
  itself ([Give an agent its own identity](docs/agents.md#give-an-agent-its-own-identity)).
- In each repository, a `.aries.yaml` and the files `aries setup`
  writes for your agents, committed.

**Trust in brief.** The server takes each connection's principal from
the key or sign-in it proved; there is no field a client can set to be
someone else. One server orders every write, and the event log is the
truth: there are no database merges, and an offline edit that meets
another is parked for a person. An agent with a principal of its own is
refused every gate that needs a person and every admin act; one that
holds a person's key is that person
([Agent principals](docs/server.md#agent-principals)). Text from others
reaches an agent marked as data. In Claude Code, the guard checks each
command and edit against one policy file in the repository. Releases
are signed ([Security model](docs/security-model.md)).

**Costs and limits.**

- $0 on your own Linux machine; about $19 a month for a team's small
  cloud VM ([Deployment examples](docs/deploy/README.md)).
- No high availability. While the server is down, agents keep working
  on code and most writes queue on their machine (not yet run on
  Windows), but nobody can claim an issue
  ([When the server cannot be reached](docs/cli.md#when-the-server-cannot-be-reached)).
- Token usage is captured from Claude Code only so far; the guard is on
  for Claude Code only; the dispatcher is experimental.

**What Aries is not.** Not an orchestrator: Bearings, developed
separately, is that. Not a CI: it holds work until CI reports. Not a
git host. Not a chat: it carries short messages between sessions at
work, never a conversation ([Messages](docs/concepts.md#messages)).
[Names](docs/README.md#names) says what Aries, Bearings and Sextant
each are.

## Where to start

**Joining a team's server**

1. [Install `aries`](#install).
2. Send your public SSH key to the server's admin; `aries` uses the key
   `ssh` would, or the one `ARIES_KEY_FILE` names
   ([Your key is your identity](docs/cli.md#your-key-is-your-identity)).
   Where the server signs people in, run `aries login` instead
   ([Sign in](docs/cli.md#sign-in)).
3. In the repository, which has a committed `.aries.yaml`, check the
   connection with `aries ready`.
4. If nobody has set your agent up there yet, run
   `aries setup claude-code --write` (or your agent's) and commit what
   it writes ([Set up an agent](docs/agents.md#set-up-an-agent)).

**A developer running agents on your own repositories**

1. [Install `aries` and `ariesd`](docs/install.md).
2. Run a server on your own machine ([Local](docs/deploy/local.md)), or
   try one in Docker first ([Docker test server](docs/deploy/docker.md)).
3. Set up your laptop and agent ([A laptop](docs/setup.md#a-laptop)).
4. Read [How Aries works](docs/concepts.md).

**A team or company running a server for people and agents**

1. [Running a server](docs/server.md): step by step, or
   [with the installer](docs/server.md#with-the-installer) on Ubuntu;
   and the [deployment examples](docs/deploy/README.md).
2. People and agents: [principals and their keys](docs/server.md#principals),
   [service principals](docs/server.md#service-principals) for CI, and
   [serving many projects](docs/server.md#serving-many-projects).
3. The flow: [a project's workflow](docs/server.md#a-projects-workflow)
   and [CI gates](docs/ci.md).
4. Cost and operations: [prices](docs/server.md#prices),
   [Sextant](docs/sextant.md), [observability](docs/server.md#observability)
   and [backups](docs/server.md#backups-and-restore).

**Someone deciding whether to adopt it**

1. Try it on your own computer with Docker: the
   [Quickstart](docs/quickstart.md) starts a server and prints what to
   run, with no keys or certificates to make by hand.
2. [What adopting Aries means](#what-adopting-aries-means), above, then
   [the principles](docs/design/aries.md#1-principles) and the
   [security model](docs/security-model.md).
3. [The roadmap](docs/roadmap.md) and what v1.0.0 needs
   ([exit criteria](docs/design/v1-exit-criteria.md)).
4. [The license](#license) and the
   [contributor agreement](CONTRIBUTING.md#license-and-contributor-agreement).

## Install

On Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh
```

On Windows, and for the server, signature checks and building from
source, see [Installing Aries](docs/install.md).

## More

[The documentation map](docs/README.md) lists every guide, and each
thing Aries does with its command, and the
[changelog](CHANGELOG.md) what each release added.
[CONTRIBUTING.md](CONTRIBUTING.md) gets you from a clone to a passing
gate and a pull request, and [AGENTS.md](AGENTS.md) holds the rules
every contributor follows, person or agent. Aries is an independent
project, inspired by and able to import from
[beads](https://github.com/gastownhall/beads) (`bd`); it is not part of,
or endorsed by, the beads or Dolt projects.

## License

AGPL-3.0-only. See [LICENSE](LICENSE). Copyright (C) 2026 Ariesworx LLC.
Contributions are accepted under a
[contributor license agreement](CONTRIBUTING.md#license-and-contributor-agreement).

The project's mark, the ram in [assets/icon](assets/icon), is Ariesworx
LLC's brand mark and is not licensed under AGPL-3.0-only with the code;
a fork uses its own mark.
