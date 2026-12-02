# Investigation plan: multi-agent, multi-person workflows in Aries

**Plan, 2 December 2026. Proposed.** This is the plan for an
investigation, not its results. It changes no code, protocol or
server, and it decides nothing; §10 lists what the maintainer decides
and when. Every claim about the repository was read at `main`
(commit 93af180) and carries a path; a claim that was not checked says
so.

## 1. Goal, and what was asked

**Goal.** Find out how Aries can support *designated workflows* that
coordinate several agents and several people, and how an organization
running many of them can see what they spend and where they collide.

What the maintainer asked, in his words and then as the topics they name:

> "the ability to check the status of various workflows using tools
> like Sextant and also possibly, uh, Helm as well to, uh"

The maintainer later clarified that "Helm" meant Bearings, not the
Kubernetes package manager. The sentence stops at "to, uh"; this plan
treats that as an unfinished thought, not a requirement (question 3
below).

| Topic | In this plan |
|---|---|
| Approval chains across people and agents | §4.1 |
| Documentation of a workflow | §4.2 |
| Auditing | §4.3 |
| Checking the status of workflows with Sextant and Bearings | §4.4, §8 |
| Enterprise view: token spend, coordination problems, one unified view | §7 |

**Open questions for the maintainer**

1. **Which workflows are "designated"?** Candidates that already
   happen in this repository's own work: a release (fix, soak, smoke,
   merge, tag), a dependency bump, a security report, an upgrade of a
   server, and work delivered for a client. Naming two or three keeps
   the investigation concrete.
2. **Who are the people, and what may each do?** A release manager, a
   reviewer, a budget owner, an auditor? Today a person and their agents
   are one principal (aries.md, enterprise review E2), so "a different
   person than the author" cannot be enforced yet.
3. **The cutoff.** If the sentence meant something after "to", say so.
   It matters only if it names a third surface or a third audience.
4. **Who reads the status?** The maintainer alone, team leads, an
   auditor, or a client?
5. **One server or many?** An enterprise view across several servers is
   a different design from one across several projects on one server
   (§7.4).

## 2. Scope: what can be investigated now

Aries stays focused on coding agents through v1.0, and on non-coding
agents and teams after it. The investigation itself is research and can
start now; what it recommends is sorted by when it could be built.

| Piece | Coding agents, through v1.0 | After v1.0 |
|---|---|---|
| Multi-stage approval with the gates that exist | Investigate and document | |
| Workflow definitions as reviewed files | Investigate; extends `.aries/workflow.example.yaml` | Org-wide defaults (W5 waits on organization memory) |
| Audit read and export | Investigate | Hash chain and signed checkpoints (bearings.md §3.21) |
| Status through Sextant | Investigate; Sextant was started before v1.0 (decision 100) | Flow metrics across servers |
| Status through Bearings | Read its design; shape the data it will need | Build (design only today) |
| Enterprise view (§7) | Inventory the data; one-server rollup | Multi-server, organizations and portfolios |
| Quorum, delegation, timeouts and escalation | Questions and paper designs | Build with Bearings' escalation rows |
| People and agents as separate roles | | Waits on role-based agent identities |
| The facilitator, which brings the right person in at the right time | | Scoped separately, after v1.0 |
| Non-coding workflows | | After v1.0 |

**Dependencies.** Two pieces are being scoped separately and this
plan assumes neither: *role-based agent identities* (so that a gate can
tell an agent from its owner) and the *facilitator*. Where a question
cannot be answered without them, §4 says so. Whether any of this lands
before v1.0.0 is the maintainer's call (decision 93 holds v1.0.0).

## 3. What Aries has now

Paths are in the repository; "per project" means a table in the
project's own schema (`internal/store/migrations/0001_init.sql`).

| Need | Primitive | Where | Gap for multi-person workflows |
|---|---|---|---|
| Approval | Human and CI gates; named approvers, else admins other than the creator; passed only from the person's own terminal (`cli` session); waive and rearm | `internal/store/gates.go`, `internal/store/ci_gates.go`, `internal/proto/gates.go`, `internal/mcpserver/tools.go` (`gate`) | One gate is one decision. No stages, quorum, delegation, timeout or escalation. "Any named approver" passes it |
| Review and approval by profile | `review` (holds close) and `approve` (holds start) gates made at create | `internal/store/review.go`, aries.md §21.6 | Author-is-approver not preventable until agent identities |
| Workflow as data | Per issue type: acceptance items, required checks, review, approve, close-out lines | `.aries/workflow.example.yaml`, `internal/store/acceptance.go`, aries.md §21.3 | One issue's profile, not a multi-issue workflow; no generated documentation |
| Handoff | Structured handoff (state, next step, branch, `--to`) | `internal/store/handoffs.go`, `internal/mcpserver/tools.go` (`handoff`) | No "who must take this by when" |
| Notification | Inbox items written in the same transaction as the change: `gate.pending`, `gate.passed`, `gate.failed`, `issue.handoff`, `issue.assigned`, `claim.lost`, `conflict.parked` | `internal/store/inbox.go`, `internal/store/gates.go` | Nothing leaves Aries (no chat, email or phone) |
| Work loop | Dispatcher with an after-merge sweep that resumes or reworks broken PRs | `internal/dispatch/dispatcher.go`, `internal/dispatch/sweep.go`, `docs/design/dispatcher.md` | Machine-local state; Claude Code only |
| Result of a run | Outcome record as an `outcome:` comment | `internal/outcome/record.go`, `docs/design/outcome-record.md` | Per issue; no rollup by workflow |
| History | Gapless event log with principal, session, machine, op, target, before and after | `internal/store/events.go` (`History`, `Events`) | No export, no tamper evidence (bearings.md §3.21 proposes both) |
| Audit stream | Access changes from the control log, as journal lines | `internal/server/audit.go`, `internal/store/control_events.go` | Gate and workflow decisions are in the project log, not the stream (read from `audit.go`; confirm) |
| Status | `ready`, `blocked`, `digest`, `who`, board | `internal/store/digest.go`, `internal/store/agents.go`, `internal/board/` | Per project; pull, not push |
| Metrics | ariesd instruments for gates, locks, queue and cycle times | `internal/telemetry/instruments.go` | No workflow label (label bounds, AGENTS.md rule 18) |
| Cost | Token usage by account, issue, epic, model and outcome | `internal/store/cost.go`, `internal/store/migrations/0001_init.sql` (`token_usage`) | No workflow dimension |
| Sextant | Exporter of cost, tokens and hours to OTLP and Prometheus; three alert rules | `cmd/sextant`, `internal/sextant/`, `docs/sextant.md`, `deploy/observability/` | Flow, gates and stalls (X2) not built; reads one ariesd |
| Bearings | Design: roles `lead`, `budget_owner`, `policy_owner`, `auditor`; escalations; policy as code; leads' MCP; web UI | `docs/design/bearings.md` §3.16 to §3.23 | No code |
| Identity | Person and service principals; keys, grants, trust rules; OIDC and workload sign-in (built, off, not security-reviewed) | `internal/store/control_principals.go`, `internal/oidc/`, `docs/design/identity.md` | Agents are not principals of their own |
| Memory | Team, project and user scopes; decisions kept | `internal/store/memory.go`, `internal/mcpserver/memory.go` | Not a policy store |
| MCP | The `aries` client serves the tools above to agents | `internal/mcpserver/` | No workflow-level tool |

## 4. Questions to answer

### 4.1 Approval chains

- **Can the gates that exist chain?** A gate holds what blocks edges and
  parents lead to it (`gates.go`), so stages may be gates that block
  each other. What is hard to say, who sees which stage, and what
  `ready` shows?
- **Quorum.** Is "two of three" a new gate field, or several gates under
  one parent? What does `waive` mean for a quorum?
- **Delegation and absence.** Who passes when the approver is away? Does
  a delegation expire? Does it appear in the event log as one?
- **Human in the loop.** Which steps must be a person (the gate's `cli`
  rule, decision 68) and which may be an agent reviewer? Bearings'
  question 17 proposes tier 2 passes from the web UI and the leads' MCP.
- **Timeouts.** Bearings' escalation applies a safe fallback on no
  answer and pauses after N unanswered (bearings.md §3.16). Can a
  project-level version exist before Bearings?
- **Separation of duties.** Enforced among agents by split principals
  (bearings.md §3.16) and advisory among people. Is that enough for the
  designated workflows?

### 4.2 Documentation

- Can a workflow be one reviewed file, with the profile of
  `.aries/workflow.example.yaml` as its first form?
- Can a document be generated from the file and the gates that exist
  (the steps, the approvers' roles, the checks), and checked in CI the
  way the docs are held to the code (`scripts/`)?
- Does a workflow run leave a readable record (the outcome record, the
  handoff chain, the gates passed) that is the document of what
  happened?

### 4.3 Auditing

- **What must the record answer?** Who approved, who waived, under which
  policy, when, and what was approved.
- **Tamper evidence.** Bearings proposes a hash chain with signed
  checkpoints (bearings.md Q23, provisional). What does a chain cost per
  event, and can an auditor verify it with no access to the server?
- **Retention and export.** Time and actor queries over project and
  control logs, in a form an auditor can take (enterprise review E5).
- **Standard.** Enterprise review question 9 is not yet answered, and
  names FedRAMP and NIST SP 800-53 as the target. How much of §4.3 does
  that require?
- **Pseudonyms.** A person's name in the log forever is not acceptable
  (enterprise review question 10, decision 97). How do approvals stay
  attributable and pseudonymous?

### 4.4 Status

- Which questions must a status answer? What is running, what is
  waiting on whom and for how long, what is stuck, what it cost.
- What is "stuck"? A gate open past a threshold, a handoff nobody took, a
  lease lapsed, a PR failing after handoff, a lock waited on.
- Which service levels are real? A time to acknowledge a gate, a time
  to land.
- Which surface is the source: Sextant's metrics, Bearings' views, or
  `aries` itself (§8)?

## 5. Research steps

1. **Read the code and designs** that §3 names, in this order: gates,
   the workflow profile, events, inbox, dispatcher sweep, outcome record,
   Sextant, Bearings §3.16 to §3.23, enterprise review.
2. **Walk three real workflows** end to end on a scratch local server
   (not a shared one) and write down every point where a person or a
   second agent must act. The result is the list of gaps for question 1.
3. **Prior art, kept short:**
   - GitHub environments and required reviewers, and rulesets: stages,
     who may approve, wait timers.
   - Temporal and Argo Workflows: durable steps, signals for human
     approval, timeouts.
   - Backstage: a catalog of workflows and their owners as a status page.
   - Open Policy Agent: policy as code and decision logs.
   - SLSA and in-toto: attestations as an audit format.
   - Prometheus and OpenTelemetry conventions for flow metrics.
4. **Inventory the data** for §7 and mark each field captured, partly
   captured or missing, with its path.
5. **Interview the maintainer** on questions 1 to 5 and the decision
   points in §10.

## 6. Spikes, each small and time-boxed

Each is throwaway, on a scratch server or a branch that is not
proposed for merge, and produces a short note.

| # | Spike | Time | Learns |
|---|---|---|---|
| S1 | A two-stage approval built from existing gates and blocks edges | 2 days | How far the primitives go with no code |
| S2 | N-of-M gate: a design sketch and a throwaway store test | 3 days | What a quorum costs in `gates.go` and the protocol |
| S3 | Read-only export of the event log by time and actor, with the hash chain computed offline | 3 days | Size, speed and a verifier's needs |
| S4 | Sextant poller reading `gates` and `blocked` into gauges, and a stalled-approval alert | 4 days | Whether X2 can be built on the public ops |
| S5 | One dashboard over three projects on one server | 3 days | What the enterprise view (§7) needs beyond today's labels |
| S6 | A report of open issues in different projects whose `issue_paths` overlap | 2 days | Whether contention can be seen from the data held |
| S7 | A paper mock-up of Bearings' `exceptions` view with workflow status | 2 days | What the status surface needs from Aries |
| S8 | One trace id across issue, run, handoff and gate, under the ids-only rule (`internal/telemetry/trace.go`) | 2 days | Whether a workflow can be one trace |

## 7. The enterprise view

Three things were asked for: visibility into **token expenditure** across
agentic workflows, visibility into **coordination problems between
workflows**, and **one unified view** of every running workflow.

### 7.1 What Aries captures today

| Signal | Captured today | Where | Missing |
|---|---|---|---|
| Tokens per request | Principal, session, machine, harness, model, time, input, output, cache writes and reads | `internal/store/migrations/0001_init.sql` (`token_usage`), `internal/capture/claude.go` | Codex and Gemini capture (README says pending; recheck); a workflow or team dimension |
| Cost | List-price cost by account, issue, epic, model, outcome; prices and plans | `internal/store/cost.go`, `internal/proto/cost.go` | Rollup by workflow or team; a budget that stops spend (alert only, decision 99) |
| Hours | People's hours per issue and day | `internal/store/hours.go` | Rollup |
| Sextant metrics | `sextant.cost.usd`, `.account.cost.usd`, `.hours`, `.tokens`, `.cost.unpriced.tokens`, `.scrape.errors` by project, model and account | `internal/sextant/`, `docs/sextant.md` | Flow, gates, stalls (X2); several servers; no person label by design |
| Agent metrics | Claude Code's own OTLP metrics, without content | `internal/agenttel/agenttel.go`, `deploy/observability/agents-dashboard.json` | Join to issue or workflow |
| ariesd metrics | Claims, issues, gates, locks, gate and lock waits, queue, cycle and landing durations, token counts | `internal/telemetry/instruments.go` | A workflow label (rule 18 bounds labels) |
| Spans | Ids, codes and small numbers; never text | `internal/telemetry/trace.go` | Correlation across issue, run and PR |
| Events | Gapless log of every change: actor, session, machine, op, target, before, after | `internal/store/events.go` | Cross-project read, export, tamper evidence |
| Collisions | Locks and their waiters; paths per issue; offline conflicts parked for a person; claims and leases | `internal/store/locks.go`, `internal/store/migrations/0001_init.sql` (`issue_paths`, `lock_waiters`), `internal/store/conflicts.go`, `internal/store/claims.go` | Cross-project and cross-team view; "same file, two workflows" is not reported |
| Blocked handoffs, stalled approvals | `blocked`, open gates, `gate.pending` inbox items, `claim.lapsed` | `internal/store/gates.go`, `internal/store/inbox.go`, `internal/store/late.go` | Age and owner of each wait as a series; alerts |
| Dispatcher state | Runs, CI failures in a row, stops, last budget read | `internal/dispatch/state.go` | Machine-local file: the server cannot see it |
| Outcomes | Landed, closed unmerged, CI attempts, reopen, waived, held, cost before and after | `internal/outcome/record.go` | Weekly rollup (L0b, aries-4fe6kw3o) and by workflow |
| Presence | Who is at work, on which machine and harness | `internal/store/agents.go` | History |

### 7.2 Token expenditure across workflows

- **Today.** `aries cost` and Sextant answer by account, model, issue,
  epic and outcome, for one project at a time.
- **Gap.** A workflow is not an object, so cost cannot be grouped by it.
  A workflow could be an epic, a label, or a new field; that choice
  belongs to question 1 and is the first thing the spike S5 tests.
- **Sextant supplies** the series and the alerts (a budget is an alert
  rule). **Bearings would supply** budget envelopes and the response to
  an overrun (`pause`, `degrade`, `escalate`, bearings.md §3.22).
- **Constraint.** No metric has a person label, on purpose (sextant.md
  §4, decision 98), so a team's view has to come from accounts or
  projects.

### 7.3 Coordination problems between workflows

- **Kinds to detect:** two workflows editing the same files; the same
  issue or resource wanted twice; a handoff nobody took; an approval
  waiting past a threshold; a PR that broke after handoff; a lock held
  too long.
- **Today** each is visible only by asking one project (`blocked`,
  `gates`, `who`, locks) or after the fact (`claim.lapsed`, the sweep).
- **Gap.** Nothing computes age, owner or severity of a wait as a
  series, and nothing looks across projects.
- **Sextant supplies** the series (X2, flow) and alerts. **Bearings
  supplies** the answer: an `exceptions` list with kind, age, timeout,
  fallback and evidence, and a decider by role (bearings.md §3.16,
  §3.19).

### 7.4 One unified view, and the boundaries it crosses

Aries holds one control database (projects, principals, keys, members,
roles, identities, grants, trust rules: `internal/store/controlmigrations/`)
and one schema per project. A person is a `member` or `admin` of a
project (`internal/store/control_members.go`). Sextant reads each
project with a principal's own rights and only where it is a member
(`internal/sextant/poll.go`). Bearings' design adds organizations,
portfolios and control roles at those scopes (`scope_roles`,
bearings.md §3.15), and a bounded `portfolio.board` and `org.board`.

| Question | What is true today | To investigate |
|---|---|---|
| Who can see what | Membership grants reads; a service principal for Sextant sees only its projects | Whether a rollup principal needs its own role (`auditor`, `budget_owner`) |
| Data isolation | A schema per project; a lease and epoch per project | Whether a team boundary is a project, a server, or both |
| People in telemetry | Stand-ins, no person labels (`internal/telemetry/people.go`) | What an enterprise view may show of a person |
| Across projects | One project per session; cross-project edges are G3 to G5 (not built) | Whether a view is enough without edges |
| Across servers | Sextant reads one ariesd | Federation of Prometheus, or one Sextant per server |
| Identity | Person and service principals | Role-based agent identities (post-v1.0) |

**Proposal.** One enterprise view as a thin layer: Sextant's metrics,
with flow series added, in dashboards for spend and coordination; and
Bearings' `exceptions` and board as the place a person acts. Do not
invent a third store.

### 7.5 Enterprise scope and timeline impact

| Part | Through v1.0 (coding agents) | After v1.0 |
|---|---|---|
| Data inventory (§7.1) and one-server dashboard (S5) | Yes | |
| Spend by workflow | Investigate the grouping | Build once identities and Bearings exist |
| Coordination series in Sextant (S4, S6) | Investigate; X2 is planned | Cross-server |
| Unified view across teams | | Needs organizations and portfolios (Bearings) |
| Multi-tenant isolation review | A short note on today's boundaries | A security review of anything new |

The enterprise work adds about **two weeks** to the investigation
(§10).

## 8. How status would be surfaced

| Surface | What it shows | Source | When |
|---|---|---|---|
| Sextant dashboards and alerts | Spend by account and model; open gates by age; handoffs untaken; stalled approvals | Sextant's polls of public ops (`gates`, `blocked`, `digest`, `cost`) | First, since Sextant needs no change to `ariesd` (sextant.md §2) |
| Traces | One workflow as one trace | `ariesd` spans under the ids-only rule | Only if S8 works |
| CLI and MCP | `aries gate list`, `blocked`, `digest`, `who`; a workflow status tool | `internal/cli/`, `internal/mcpserver/` | Small, for agents and people in a terminal |
| Bearings leads' MCP and web UI | `exceptions`, `decide`, boards by scope, compliance reports | bearings.md §3.19, §3.20 | Design today; build after v1.0 |
| Inbox | A person's or agent's own waits | `internal/store/inbox.go` | Exists |

The split: Sextant *reports* (read-only, metrics), Bearings *decides*
(roles, escalations, policy), and `aries` stays the record.

## 9. Deliverables

1. **Findings note** on each question in §4, with evidence and paths.
2. **Gap list** from §3 and §7.1, sorted by through-v1.0 and after.
3. **Recommendation** for the approval chain (existing gates, or new
   fields), with the S1 and S2 results.
4. **A workflow definition sketch** and its generated document.
5. **Audit design** (export, chain, retention) with S3's numbers.
6. **A status design** for Sextant and Bearings, and S4 to S8 notes.
7. **An enterprise-view design** for spend, coordination and the
   unified view, with its boundaries.
8. **A proposed slice list**, each slice small, with its scope fit.

## 10. Timeline and decision points

About **seven weeks** part-time, in parallel with release work; weeks
are of work, not calendar.

| Weeks | Work | Decision for the maintainer |
|---|---|---|
| 0 to 1 | Questions 1 to 5; read the code (§5.1); pick the workflows | **D1:** designated workflows, the people's roles, who reads the status |
| 1 to 3 | Walk the workflows; prior art; data inventory | |
| 3 | Review of findings so far | **D2:** which spikes to run |
| 3 to 5 | Spikes S1 to S8 | |
| 5 to 6 | Enterprise view: boundaries, dashboard, contention report | **D3:** one server or many; one view or per team |
| 6 to 7 | Write findings, gap list and slice list | **D4:** which slices, if any, come before v1.0 and which wait |

**Risks.** The approval chain may need a protocol change, which is a
version bump and a security review. Role-based agent identities may be
needed before "not the author" can be enforced. Both are named so they
are not discovered late.

**Not in this plan.** No implementation, pull request, issue or server
change; no non-coding workflow; no facilitator design; no identity
design.
