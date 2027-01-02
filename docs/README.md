# Aries documentation

The map of the guides, and what you can do with Aries, each with the
command and the guide that covers it. The [README](../README.md) says
what Aries is, what adopting it means and where each reader starts;
the [roadmap](roadmap.md) says what is built. These pages are also
published as a site, built from `main` by the `docs` workflow
([Contributing](../CONTRIBUTING.md#open-a-pull-request)): the same
pages, with a navigation in this map's order.

## Guides

**Getting started**

| Guide | Covers |
|---|---|
| [Quickstart](quickstart.md) | Try Aries in Docker in a few minutes, for evaluation: one compose file from released images, with optional sign-in and dashboards |
| [Installing Aries](install.md) | Install options, manual downloads, building from source, verifying releases, upgrades and uninstalling |
| [Set up an environment](setup.md) | A recipe for each place an agent runs (a laptop, a worktree, a cloud session, a CI job, Claude Desktop), each ending in `aries doctor`, and every `doctor` failure with its fix |
| [Claude Code](claude-code-setup.md) | Setup, the per-vendor worker key, the session variables, the guard and troubleshooting |
| [Cursor and Grok](cursor-grok-setup.md) | The IDE files and the Grok Build environment: key, MCP server, session, guard plan, troubleshooting |
| [Gemini CLI](gemini-cli-setup.md) | Setup, the per-vendor worker key, the session variables, the guard plan and troubleshooting |
| [Codex CLI](codex-cli-setup.md) | Setup, the per-vendor worker key, the session variables, the guard and troubleshooting |
| [Moving from bd](migrate-from-bd.md) | Importing a beads backlog, and exporting it back |

**Using Aries**

| Guide | Covers |
|---|---|
| [How Aries works](concepts.md) | Identity, issues, dependencies, gates, locks, claims and leases, the workflow, handoffs, the inbox, memory, time and cost, and the glossary |
| [Using `aries`](cli.md) | Connecting a repository, signing in, every command, the dispatcher, working offline, exit codes |
| [Agents](agents.md) | Setting agents up, session-start and usage hooks, agent metrics, the guard, MCP tools, sessions, cloud sessions, an agent's own identity |
| [CI gates](ci.md) | Holding work until CI reports a check, landing, `aries land`, the `Aries:` trailer check, and workflows for GitHub Actions and GitLab CI, with what they cost |
| [Running Sextant](sextant.md) | The exporter of agents' cost beside one `ariesd`: building it, its principal, its config and limits, the metrics it exports over OTLP and to Prometheus, and its alert rules and dashboard |
| [Running aries-relay](relay.md) | Carrying each project's event log, durably, and the events `ariesd`'s sink POSTs to a bus: installing it, its principal, its config and limits, its cursors, a restored log, the receiver, the NATS adapter with a JetStream stream, its metrics and alert rules |

**Running a server**

| Guide | Covers |
|---|---|
| [Running a server](server.md) | Setup step by step or with the installer, principals, admins, sign-in, settings, limits, observability, upgrades, backups, troubleshooting |
| [Operating with Claude Code](server.md#operate-a-server-with-claude-code) | The `aries-ops` plugin: deploy and run a server by talking to Claude, with every change shown and approved first |
| [Deployment examples](deploy/README.md) | [Local](deploy/local.md), [team](deploy/team.md) and [enterprise](deploy/enterprise.md) deployments with costs, [Google Cloud](deploy/gcp.md) with the installer's default profile, the [Docker test server](deploy/docker.md) and the [production ariesd image](deploy/ariesd-image.md); [Kubernetes](deploy/kubernetes.md), the chart's first part: its install and probes ([design](design/kubernetes.md)) |
| [Upgrading to 0.13](upgrade-to-0.13.md) | From v0.12.0 to v0.13.0, a draft until the release: the inventory of keys, certificates and TLS peers, the opt-outs and their order, the checks after, and rolling back |
| [Upgrading to 0.5](upgrade-to-0.5.md) | From v0.4.0 to v0.5.0: reinstalling `aries`, what to remove, and setting up a new server |
| [Security model](security-model.md) | Identity, host keys, who may change what, the database role, untrusted text, the outbox and cache, releases, CI checks, dependencies |
| [Security policy](../SECURITY.md) | How to report a vulnerability privately, and which releases get fixes |

**Status and background**

| Guide | Covers |
|---|---|
| [Roadmap](roadmap.md) | The current release, the stages, every release and what is planned |
| [Release notes](releases/v0.12.0.md) | What v0.12.0 adds, breaks and supports; earlier releases' notes are beside them |
| [Changelog](../CHANGELOG.md) | One entry per release, newest first, each linking its full notes |
| [References](references.md) | Background reading on the dark factory, context engineering and multi-agent coordination |

**Building Aries**

| Guide | Covers |
|---|---|
| [Design documents](design/README.md) | Principles, architecture, decisions, each stage's design, and the research and reviews behind them |
| [Contributing](../CONTRIBUTING.md) | From a clone to a passing gate, trying a change against a real server, opening a pull request |
| [Releasing](../RELEASING.md) | How releases are built, signed and published |
| [AGENTS.md](../AGENTS.md) | The rules every contributor follows, person or agent |

## What you can do with it

[Using `aries`](cli.md#commands) lists every command.

**Plan and track work**

| You can | With | Read more |
|---|---|---|
| Track issues with types, priorities, labels, parents, dependencies and dates, and see what is ready or blocked | `create`, `ready`, `blocked`, `dep` | [Issues](concepts.md#issues), [Ready and blocked](concepts.md#dependencies-ready-and-blocked), [Dates](concepts.md#dates) |
| Claim an issue, then close it with a handoff note, filing what you found on the way | `start`, `finish` | [Claims](concepts.md#claims-and-leases), [Start and finish](concepts.md#a-session-start-and-finish) |
| Check work against its acceptance items | `accept`, `finish --tick` | [Acceptance criteria](concepts.md#acceptance-criteria) |
| Set the acceptance items and required checks each issue type gets | `workflow`, `workflow check` | [The workflow](concepts.md#the-workflow) |
| Hold work until a person approves or CI reports a check | `gate` | [Gates](concepts.md#gates), [CI gates](ci.md) |
| Report what merged, from a machine or a scheduled job, for a server CI cannot reach | `land`, `setup pull-job` | [A server CI cannot reach](ci.md#a-server-ci-cannot-reach) |
| Hold a lock or a semaphore around a command | `lock run` | [Locks](concepts.md#locks) |

**Work together**

| You can | With | Read more |
|---|---|---|
| Hand work between people and agents | `handoff --to` | [Handoffs](concepts.md#handoffs) |
| Get mentions, handoffs, assignments and lost claims in an inbox the server pushes | `inbox`, `watch` | [The inbox](concepts.md#the-inbox) |
| See every session at work and what it holds | `who` | [Who is at work](concepts.md#who-is-at-work) |
| Watch ready, held and blocked work change live in a terminal | `tui` | [The live board](cli.md#the-live-board) |
| Summarize a day or a week for a standup | `digest` | [The digest](concepts.md#the-digest) |
| Keep what the next session needs to know, for the project, the team or yourself | `remember`, `recall`, `pin` | [Memory](concepts.md#memory) |
| Keep working while the server cannot be reached: writes queue and are sent once, later | `outbox`, `cache`, `resolve`, `away` | [When the server cannot be reached](cli.md#when-the-server-cannot-be-reached) |

**Measure time and cost**

| You can | With | Read more |
|---|---|---|
| See the time and tokens each issue took, by account (tokens from Claude Code so far) | `show`, `digest`, `usage --hook` | [Accounts, time and tokens](concepts.md#accounts-time-and-tokens) |
| Report token cost at list price, and amortized over subscription plans, by account, issue, epic, person, model or outcome | `cost`, `admin price`, `admin plan` | [Cost](concepts.md#cost), [Prices](server.md#prices), [Plans](server.md#plans) |
| Log the hours people spend on an issue | `hours` | [Human hours](concepts.md#human-hours) |
| Export each project's cost by model and account, tokens, hours and unpriced tokens to Prometheus or an OTLP backend, with alert rules and a dashboard | `sextant` | [Running Sextant](sextant.md) |
| Carry each project's event log, durably by `seq`, and the server's request and usage events to a bus | `aries-relay`, `events` | [Running aries-relay](relay.md) |

**Set up and run**

| You can | With | Read more |
|---|---|---|
| Set up Claude Code, Codex, Gemini CLI, Cursor, VS Code, Junie, JetBrains AI Assistant or Claude Desktop | `setup` | [Agents](agents.md) |
| Check a setup, step by step, with the fix for the first thing that fails | `doctor` | [Set up an environment](setup.md#when-something-fails) |
| Check each command and edit a Claude Code agent makes against one policy file | `guard` | [The guard](agents.md#the-guard-claude-code) |
| Keep agents at work on ready issues without a person starting each session (experimental; macOS and Linux) | `dispatch` | [The dispatcher](cli.md#the-dispatcher-experimental) |
| Serve many projects from one server, and manage projects, people, keys and memberships from any machine | `admin project`, `admin principal`, `admin key`, `admin member` | [Serving many projects](server.md#serving-many-projects) |
| Watch the server: metrics, traces, logs, health and a status report | `admin status`, `ariesd status` | [Observability](server.md#observability) |
| Send Claude Code's own metrics, without content, to the same Collector | settings, `ARIES_AGENT_OTLP_ENDPOINT` | [Agent metrics](agents.md#agent-metrics-claude-code) |
| Reach a server that has no public address, through Google Cloud IAP | `iap:` in `.aries.yaml` | [Servers without a public IP](cli.md#servers-without-a-public-ip-google-cloud-iap) |
| Move a bd (beads) backlog over, keeping its IDs | `ariesd import-bd` | [Moving from bd](migrate-from-bd.md) |
| Upgrade clients and the server from signed releases | `upgrade` | [Upgrade and roll back](install.md#upgrade-and-roll-back) |

## Names

Aries takes its name from the first point of Aries, the point on the
celestial sphere from which celestial navigation measures the sky. With
the almanac's figures for it, a clock and a sextant, a navigator fixes
their position with no signal from anyone else. Aries gives AI coding
agents the same: one shared reference, on any machine and with any
model, to fix where their work stands and chart the next step.
The project's mark, a ram, lives in
[assets/icon](../assets/icon/README.md).

- **Aries** is the coordination server and its client, `ariesd` and
  `aries`.
- **Bearings** is an orchestrator for enterprise use, developed
  separately.
- **Sextant** is observability of the agents' work: metrics,
  monitoring, tracing, and cost and usage reporting, a binary of its own
  in this repository ([decision 98](design/aries.md#14-decisions)).
  Its exporter of each project's cost, tokens and hours beside one
  `ariesd` is built, with alert rules and a dashboard
  ([Running Sextant](sextant.md)); the rest is a design
  ([sextant.md](design/sextant.md)).
