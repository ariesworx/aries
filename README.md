# Aries

<p align="center">
  <img src="assets/icon/aries-128.png" alt="Aries" width="96" height="96">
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

> **Status: v0.11.0 is the current release.** Aries is pre-1.0 and not
> ready for production use yet. Until v1.0.0, which is held as long as
> possible, releases are minor versions, a release that changes the
> protocol keeps accepting the one before it, and a security fix is a
> patch of the newest release. The [roadmap](docs/roadmap.md) says what
> is built and what each release changed.

## How it works

```text
 agent ──MCP──┐                                      the server
              ├─▶ aries ══ HTTPS (WebSocket) ═══════▶ ariesd serve ─▶ Postgres
 person ─CLI──┘     ╚═══ SSH, when turned on ══▶ sshd ─▶ ariesd stdio ─┘
                                                        (unix socket, 0700)
```

`aries` is the client: a command line for people and an MCP server for
agents, on Linux, macOS and Windows. `ariesd` is the server, on Linux:
it applies every change in order and records each as an event in
Postgres. The key, or sign-in, that connects decides who you are, never
the client. [How Aries works](docs/concepts.md) explains the ideas, and
[the design](docs/design/aries.md#1-principles) the principles.

## What adopting Aries means

**What agents do differently.** A session starts with `prime` (its work,
its inbox, the ready queue and the project's pinned memories), takes an
issue with `start`, which claims it under a lease, comments as it goes,
and ends with `handoff` or `finish`. A claim lapses within 15 minutes of
an agent dying, and the issue is ready again; an agent that lost its
claim cannot close work someone else has since taken. What the next
session needs is kept with `remember` and found with `recall`. Results
are capped at about 2,000 tokens, and every refusal names the next step
([Agents](docs/agents.md), [A session](docs/concepts.md#a-session-start-and-finish)).

**What people do differently.** People file and order the work, decide
the gates that need a person, and review and merge. With a project's
workflow, an issue closes when its change lands, not when an agent says
it is done ([The workflow](docs/concepts.md#the-workflow),
[CI gates](docs/ci.md)). The inbox, the digest and the live board show
what agents did and what waits on you.

**What must run.**

- One server: `ariesd` on Linux with Postgres 16 or newer. Your own
  machine will do for one developer
  ([What a server needs](docs/server.md#what-a-server-needs)).
- `aries` on each machine where a person or an agent works.
- A key, or a sign-in, for each person, and one for each agent that
  should act as itself
  ([Give an agent its own identity](docs/agents.md#give-an-agent-its-own-identity)).
- In each repository, a `.aries.yaml` and the files `aries setup`
  writes for your agents, committed.

**Trust in brief.** The server takes each connection's principal from
the key or sign-in it proved; there is no field a client can set to be
someone else. One server orders every write, and the event log is the
truth: there are no database merges, and an offline edit that meets
another is parked for a person. An agent is refused every gate that
needs a person and every admin act, and text from others reaches it
marked as data. In Claude Code, the guard checks each command and edit
against one policy file in the repository. Releases are signed
([Security model](docs/security-model.md)).

**Costs and limits.**

- A small machine runs it: from $0 on your own to a small cloud VM for
  a team ([Deployment examples](docs/deploy/README.md) has the costs,
  [What a server needs](docs/server.md#what-a-server-needs) the memory
  measured).
- No high availability. While the server is down, agents keep working
  on code and most writes queue on their machine, but nobody can claim
  an issue ([When the server cannot be reached](docs/cli.md#when-the-server-cannot-be-reached)).
- Token usage is captured from Claude Code only so far; the guard is
  installed for Claude Code only; the dispatcher is experimental.
- Sign-in at an identity provider and CI sign-in by workload token are
  built, off unless configured, and not yet security-reviewed.

**What Aries is not.** Not an orchestrator: Bearings, developed
separately, is that. Not a CI: it holds work until CI reports. Not a
git host, and not a chat between agents. [Names](docs/README.md#names)
says what Aries, Bearings and Sextant each are.

## Where to start

**A developer running agents on your own repositories**

1. [Install `aries` and `ariesd`](docs/install.md).
2. Run a server on your own machine
   ([Local](docs/deploy/local.md)), or try one in Docker first
   ([Docker test server](docs/deploy/docker.md)).
3. Set up your laptop and agent ([A laptop](docs/setup.md#a-laptop)),
   then your harness's page:
   [Claude Code](docs/claude-code-setup.md),
   [Codex CLI](docs/codex-cli-setup.md),
   [Gemini CLI](docs/gemini-cli-setup.md) or
   [Cursor](docs/cursor-grok-setup.md).
4. Read [How Aries works](docs/concepts.md) for claims, handoffs,
   memory and gates.

**A team or company running a server for people and agents**

1. [Running a server](docs/server.md): setup step by step, or
   [with the installer](docs/server.md#with-the-installer) on Ubuntu,
   and the [deployment examples](docs/deploy/README.md).
2. People and agents: [principals](docs/server.md#principals),
   [sign-in](docs/server.md#sign-in),
   [service principals](docs/server.md#service-principals) for CI, and
   [serving many projects](docs/server.md#serving-many-projects).
3. The flow: [a project's workflow](docs/server.md#a-projects-workflow)
   and [CI gates](docs/ci.md).
4. Cost and usage: [prices](docs/server.md#prices),
   [plans](docs/server.md#plans) and [Sextant](docs/sextant.md).
5. Operations: [observability](docs/server.md#observability),
   [upgrades](docs/server.md#upgrades) and
   [backups](docs/server.md#backups-and-restore).

**Someone deciding whether to adopt it**

1. [What adopting Aries means](#what-adopting-aries-means), above.
2. [The principles](docs/design/aries.md#1-principles) and the
   [security model](docs/security-model.md).
3. [The roadmap](docs/roadmap.md) and what v1.0.0 needs
   ([exit criteria](docs/design/v1-exit-criteria.md)).
4. [The license](#license) and the contributor agreement.

## Install

On Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh
```

The script checks the release's checksum, and its signature when
OpenSSL 3 is installed, then installs `aries` into `~/.local/bin`. It
never uses sudo. On Windows, download the zip from the
[releases page](https://github.com/ariesworx/aries/releases).
[Installing Aries](docs/install.md) covers the options, the server
binary, building from source and verifying a download by hand.

## Documentation

[The documentation map](docs/README.md) lists every guide and what you
can do with Aries, each with its command and guide.

## Contributing

[CONTRIBUTING.md](CONTRIBUTING.md) gets you from a clone to a passing
gate (`scripts/gate.sh` runs what CI runs) and to a pull request.
[AGENTS.md](AGENTS.md) holds the rules every contributor follows,
person or agent.

## Relationship to beads

Aries is an independent project, inspired by and able to import from
[beads](https://github.com/gastownhall/beads) (`bd`). It is not part of,
or endorsed by, the beads or Dolt projects.

## License

AGPL-3.0-only. See [LICENSE](LICENSE). Copyright (C) 2026 Ariesworx LLC.

Contributions are accepted under a contributor license agreement, as
[CONTRIBUTING.md](CONTRIBUTING.md#license-and-contributor-agreement)
says.
