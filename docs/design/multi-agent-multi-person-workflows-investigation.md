# Investigation plan: multi-agent, multi-person workflows in Aries

**Plan, 2 December 2026. Proposed.** This is the plan for an
investigation, not its results. It changes no code, protocol or
server, and it decides nothing; §9 lists what the maintainer decides
and when. Every claim about the repository was read at `main`
(commit 93af180) and carries a path; a claim that was not checked says
so.

## 1. Goal, and what was asked

**Goal.** Find out how Aries can support *designated workflows* that
coordinate several agents and several people: approval chains,
documentation of a workflow, an auditable record, and a way to check
status.

What the maintainer asked, in his words and then as the topics they name:

> "the ability to check the status of various workflows using tools
> like Sextant and also possibly, uh, Helm as well to, uh"

The maintainer later clarified that "Helm" meant Bearings, not the
Kubernetes package manager. The sentence stops at "to, uh"; this plan
treats that as an unfinished thought, not a requirement (question 3
below). Spend, coordination and a view across many workflows or
servers are noted in §7; they are not investigated in this
repository.

| Topic | In this plan |
|---|---|
| Approval chains across people and agents | §4.1 |
| Documentation of a workflow | §4.2 |
| Auditing | §4.3 |
| Checking the status of workflows with Sextant | §4.4, §8 |
| Related work outside this repository | §7 |

**Open questions for the maintainer**

1. **Which workflows are "designated"?** Candidates that already
   happen in this repository's own work: a release (fix, soak, smoke,
   merge, tag), a dependency bump, a security report, and an upgrade of
   a server. Naming two or three keeps the investigation concrete.
2. **Who are the people, and what may each do?** A release manager, a
   reviewer, a budget owner, an auditor? Today a person and their agents
   are one principal (aries.md, enterprise review E2), so "a different
   person than the author" cannot be enforced yet.
3. **The cutoff.** If the sentence meant something after "to", say so.
   It matters only if it names a third surface or a third audience.
4. **Who reads the status?** The maintainer alone, team leads, or an
   auditor?

## 2. Scope: what can be investigated now

Aries stays focused on coding agents through v1.0, and on non-coding
agents and teams after it. The investigation itself is research and can
start now; what it recommends is sorted by when it could be built.

| Piece | Coding agents, through v1.0 | After v1.0 |
|---|---|---|
| Multi-stage approval with the gates that exist | Investigate and document | |
| Workflow definitions as reviewed files | Investigate; extends `.aries/workflow.example.yaml` | Org-wide defaults (W5 waits on organization memory) |
| Event log read and export | Investigate | |
| Status through Sextant, on one server | Investigate; Sextant was started before v1.0 (decision 100) | Further flow metrics on that server |
| Quorum, delegation and timeouts | Questions and paper designs | |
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
| Approval | Human and CI gates; named approvers, else admins other than the creator; passed only from the person's own terminal (`cli` session); waive and rearm | `internal/store/gates.go`, `internal/store/ci_gates.go`, `internal/proto/gates.go`, `internal/mcpserver/tools.go` (`gate`) | One gate is one decision. No stages, quorum, delegation or timeout. "Any named approver" passes it |
| Review and approval by profile | `review` (holds close) and `approve` (holds start) gates made at create | `internal/store/review.go`, aries.md §21.6 | Author-is-approver not preventable until agent identities |
| Workflow as data | Per issue type: acceptance items, required checks, review, approve, close-out lines | `.aries/workflow.example.yaml`, `internal/store/acceptance.go`, aries.md §21.3 | One issue's profile, not a multi-issue workflow; no generated documentation |
| Handoff | Structured handoff (state, next step, branch, `--to`) | `internal/store/handoffs.go`, `internal/mcpserver/tools.go` (`handoff`) | No "who must take this by when" |
| Notification | Inbox items written in the same transaction as the change: `gate.pending`, `gate.passed`, `gate.failed`, `issue.handoff`, `issue.assigned`, `claim.lost`, `conflict.parked` | `internal/store/inbox.go`, `internal/store/gates.go` | Nothing leaves Aries (no chat, email or phone) |
| Work loop | Dispatcher with an after-merge sweep that resumes or reworks broken PRs | `internal/dispatch/dispatcher.go`, `internal/dispatch/sweep.go`, `docs/design/dispatcher.md` | Machine-local state; Claude Code only |
| Result of a run | Outcome record as an `outcome:` comment | `internal/outcome/record.go`, `docs/design/outcome-record.md` | Per issue; no rollup by workflow |
| History | Gapless event log with principal, session, machine, op, target, before and after | `internal/store/events.go` (`History`, `Events`) | No export by time and actor |
| Audit stream | Access changes from the control log, as journal lines | `internal/server/audit.go`, `internal/store/control_events.go` | Gate and workflow decisions are in the project log, not the stream (read from `audit.go`; confirm) |
| Status | `ready`, `blocked`, `digest`, `who`, board | `internal/store/digest.go`, `internal/store/agents.go`, `internal/board/` | Per project; pull, not push |
| Metrics | ariesd instruments for gates, locks, queue and cycle times | `internal/telemetry/instruments.go` | No workflow label (label bounds, AGENTS.md rule 18) |
| Cost | Token usage by account, issue, epic, model and outcome | `internal/store/cost.go`, `internal/store/migrations/0001_init.sql` (`token_usage`) | No workflow dimension |
| Sextant | Exporter of cost, tokens and hours to OTLP and Prometheus; three alert rules; reads one ariesd | `cmd/sextant`, `internal/sextant/`, `docs/sextant.md`, `deploy/observability/` | Flow, gates and stalls (X2) not built |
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
  rule, decision 68) and which may be an agent reviewer?
- **Timeouts.** Can a project-level safe fallback exist when a gate
  stays open past a threshold?
- **Separation of duties.** Today a person and their agents are one
  principal. Is that enough for the designated workflows, or must it
  wait on role-based agent identities?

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
- **Export.** Time and actor queries over project and control logs, in
  a form a reader can take. The event log stays in Aries; export of it
  is in scope here.
- **Verification.** Verification tooling may be built separately
  against the public export. It is not in scope in this repository.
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
- Which surface is the source on one server: Sextant's metrics, or
  `aries` itself (§8)?

## 5. Research steps

1. **Read the code and designs** that §3 names, in this order: gates,
   the workflow profile, events, inbox, dispatcher sweep, outcome record
   and Sextant.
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
4. **Note the data** Aries already records (tokens, events, gates,
   paths, outcomes; see §3) that the public interface already exposes.
5. **Interview the maintainer** on questions 1 to 4 and the decision
   points in §9.

## 6. Spikes, each small and time-boxed

Each is throwaway, on a scratch server or a branch that is not
proposed for merge, and produces a short note.

| # | Spike | Time | Learns |
|---|---|---|---|
| S1 | A two-stage approval built from existing gates and blocks edges | 2 days | How far the primitives go with no code |
| S2 | N-of-M gate: a design sketch and a throwaway store test | 3 days | What a quorum costs in `gates.go` and the protocol |
| S3 | Read-only export of the event log by time and actor | 3 days | Size and speed of the export |
| S4 | Sextant poller reading `gates` and `blocked` into gauges, and a stalled-approval alert, on one server | 4 days | Whether X2 can be built on the public ops |
| S5 | One trace id across issue, run, handoff and gate, under the ids-only rule (`internal/telemetry/trace.go`) | 2 days | Whether a workflow can be one trace |

## 7. Related work outside this repository

A view of spend, of coordination problems, or of every running
workflow across teams or servers is not investigated here. Bearings is
a separately developed enterprise option; it talks to Aries only
through Aries' public interface (the same ops, event export and
metrics the `aries` client already uses).

Aries already records, per project and per server, the data such a
consumer would need: token usage and cost, Sextant's metrics, events,
locks, paths, gates, blocked handoffs and outcomes (§3). Extending
Sextant with flow, gate and stall series on one server is in scope
(S4). Cross-server rollup is not.

## 8. How status would be surfaced

| Surface | What it shows | Source | When |
|---|---|---|---|
| Sextant dashboards and alerts, on one server | Spend by account and model; open gates by age; handoffs untaken; stalled approvals | Sextant's polls of public ops (`gates`, `blocked`, `digest`, `cost`) | First, since Sextant needs no change to `ariesd` (sextant.md §2) |
| Traces | One workflow as one trace | `ariesd` spans under the ids-only rule | Only if S5 works |
| CLI and MCP | `aries gate list`, `blocked`, `digest`, `who`; a workflow status tool | `internal/cli/`, `internal/mcpserver/` | Small, for agents and people in a terminal |
| Inbox | A person's or agent's own waits | `internal/store/inbox.go` | Exists |

The split: Sextant *reports* (read-only, metrics on one server) and
`aries` stays the record. Other surfaces may be built separately
against the public interface (§7).

## 9. Deliverables and timeline

**Deliverables**

1. **Findings note** on each question in §4, with evidence and paths.
2. **Gap list** from §3, sorted by through-v1.0 and after.
3. **Recommendation** for the approval chain (existing gates, or new
   fields), with the S1 and S2 results.
4. **A workflow definition sketch** and its generated document.
5. **An export design** for the event log, with S3's numbers.
6. **A status design** for Sextant on one server, and S4 and S5 notes.
7. **A proposed slice list**, each slice small, with its scope fit.

About **five weeks** part-time, in parallel with release work; weeks
are of work, not calendar.

| Weeks | Work | Decision for the maintainer |
|---|---|---|
| 0 to 1 | Questions 1 to 4; read the code (§5.1); pick the workflows | **D1:** designated workflows, the people's roles, who reads the status |
| 1 to 3 | Walk the workflows; prior art | |
| 3 | Review of findings so far | **D2:** which spikes to run |
| 3 to 5 | Spikes S1 to S5 | |
| 5 | Write findings, gap list and slice list | **D3:** which slices, if any, come before v1.0 and which wait |

**Risks.** The approval chain may need a protocol change, which is a
version bump and a security review. Role-based agent identities may be
needed before "not the author" can be enforced. Both are named so they
are not discovered late.

**Not in this plan.** No implementation, pull request, issue or server
change; no non-coding workflow; no facilitator design; no identity
design; no verification tooling; no cross-server or cross-team rollup.
