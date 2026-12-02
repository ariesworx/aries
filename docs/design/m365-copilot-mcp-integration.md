# Aries for people in Microsoft 365 Copilot: an MCP endpoint, approvals and audit

**Research and design, 2 December 2026, proposed.** Nothing here is built,
and it decides nothing the maintainer has not decided. It asks how a person
who never opens a terminal, working in Microsoft 365 Copilot, could look at
Aries's workflows and processes, ask for work, and approve or reject what
waits for them; how that approval stays the person's own and not an agent's;
and how every such action is recorded. It adds no code, no protocol version
and no migration. Its open questions are in [§10](#10-open-questions) and its
slices in [§11](#11-phased-spikes).

## 1. Summary

- **The surface.** A remote MCP server over Streamable HTTP, served by
  `ariesd` itself, which [transport.md §9](transport.md#9-the-remote-mcp-endpoint)
  already designs for other connectors, with one addition: a small set of
  tools for people, not the agent tools `aries mcp` serves ([§4](#4-the-tool-surface-for-people)).
- **Who is acting.** The Microsoft Entra ID user. The server maps the
  signed-in user's tenant and object id to an Aries person
  ([§5.1](#51-from-an-entra-user-to-a-person)); Copilot, the agent and the
  Copilot service hold no authority of their own, and no key.
- **Approvals.** Reading, asking and commenting go through Copilot's own
  confirmation. Deciding a gate does not: the tool only starts a decision,
  and a person finishes it on a page `ariesd` serves, signed in again, over
  text the server shows from its own record ([§5.3](#53-the-decision-is-finished-outside-the-model)).
  The server, not the model, decides who may decide.
- **Audit.** Each Copilot-originated action is an event in the project's log
  with the person, the client, the tool, a digest of the arguments, the
  decision and correlation ids ([§6](#6-audit)). Public Aries keeps the raw
  log and its export; verification tooling for the export may be built
  separately and is not designed here.
- **What is true today.** Sign-in with Entra ID is built and off by default
  until its security review; the remote MCP endpoint, Aries's authorization
  server for connectors and the agent identities this design leans on are
  designs, not code ([§2](#2-what-aries-has-today)).

## 2. What aries has today

Read in `main` on 2 December 2026.

| Piece | State | Where |
|---|---|---|
| MCP tools for agents | Built: `prime`, `start`, `finish`, `handoff`, `list`, `show`, `create`, `update`, `comment`, `gate` (add and list only) and others, served by `aries mcp` over stdio, in `internal/mcpserver` | [concepts.md](../concepts.md), [agents.md](../agents.md) |
| Remote MCP endpoint | Designed, not built. Aries would be its own authorization server for connectors, with the project in the URL, a session per grant, and tokens of scope `mcp` | [transport.md §9](transport.md#9-the-remote-mcp-endpoint), [§6](transport.md#6-tokens) |
| Sign-in with an identity provider, Entra ID among them | Built, off by default pending the security review of v1.0.0 (README roadmap, "1.x"). The `entra` provider pins the authority, the tenant and the token version, and refuses `common` and `organizations` | [identity.md](identity.md), [server.md](../server.md) |
| Identities | A person is a principal with an `identities` row (provider, issuer, id), bound by an invitation. Keys and tokens belong to the principal | [identity.md §3](identity.md#3-tables) |
| Scopes | `cli`, `mcp`, `ci`. `mcp` never reaches an admin op, never passes a gate and never takes the session `cli` | [transport.md §6.8](transport.md#68-scopes-and-the-session-cli), [security-model.md](../security-model.md) |
| Gates | A gate is an issue that holds others. It is passed by the principals it names, from the session `cli`; the MCP `gate` tool can add and list, never pass | [concepts.md](../concepts.md#gates) |
| The gap | The gate check trusts the client's session string, so an agent holding a person's key can pass that person's gates: "a speed bump, not a wall ... until agents have identities of their own" | [concepts.md](../concepts.md#gates), [security-model.md](../security-model.md) |
| The workflow | A project's profile per issue type: acceptance items, required checks, and `approve:` with approvers, which puts an issue behind a gate when it is made | [concepts.md](../concepts.md#the-workflow) |
| Events | Append-only, written in the change's transaction: `seq`, `at`, `principal`, `session`, `machine`, `op`, `target`, `before`, `after`, `idem_key`. Sessions carry a harness name. A tool call carries W3C trace context in its request metadata | [aries.md](aries.md), [server.md](../server.md) |
| Audit stream | A copy, as log lines with `audit=true`, of the control store's events that change who has access to what. The event log is the record | [server.md](../server.md#the-audit-stream) |

Two things the design needs that are not there: a way to record who was
acting through which client beyond the session's harness name, and a gate
decision that refuses an agent's channel by what the server knows of the
connection, not by what the client says. An open effort adds agent
principals with a sponsoring human and has the server refuse human-gate
decisions from agent principals. As of this writing no pull request for it
is open in this repository to link to; this design depends only on its
outcome, stated in [§5.2](#52-how-this-sits-beside-agent-identities).

## 3. How Microsoft 365 Copilot reaches an MCP server

Read in Microsoft's documentation on 2 December 2026. The pages are linked;
anything marked **preview** or **not established** is as Microsoft's pages
leave it, and the list of what was not verified is in
[§9](#9-what-was-not-verified).

| Route | What it is | Transport and sign-in | Notes |
|---|---|---|---|
| **Copilot Studio**: an MCP tool on an agent ([connect an existing server](https://learn.microsoft.com/en-us/microsoft-copilot-studio/mcp-add-existing-server-to-agent)) | A maker adds the server's URL in a wizard, or builds a custom connector from an OpenAPI file | Streamable HTTP only; SSE ended after August 2025. No authentication, an API key, or OAuth 2.0 in three forms: dynamic discovery, dynamic, manual. Dynamic and manual give a callback URL to add to the identity provider's registration | Copilot Studio's MCP access rides on Power Platform connectors, so a data policy that governs connectors governs the server and its tools ([data policies](https://learn.microsoft.com/en-us/microsoft-copilot-studio/admin-data-loss-prevention)). The MCP page's OAuth forms are built on dynamic client registration; it says nothing of Client ID Metadata Documents |
| **A declarative agent with an MCP plugin** ([build one](https://learn.microsoft.com/en-us/plugins/build-mcp-plugins), [authentication](https://learn.microsoft.com/en-us/plugins/plugin-authentication)) | An agent in Microsoft 365 Copilot whose `ai-plugin.json` names a remote MCP server; the plugin does not host the server | Entra single sign-on, dynamic client registration, OAuth 2.0 authorization code (static registration) or anonymous. API keys are not supported for MCP plugins in this route. Copilot keeps the registration in the Microsoft Enterprise token store and "obtains an access token on behalf of the signed-in user each time the agent calls the MCP server". The OAuth redirect is a Microsoft address, `https://teams.microsoft.com/api/platform/v1.0/oAuthRedirect` | Tools can be found at run time through `tools/list` or pinned in the manifest |
| **A plugin with `agentConnectors`** in the Microsoft 365 app manifest ([configure](https://learn.microsoft.com/en-us/plugins/configure-plugin-mcp-servers)) | A packaged plugin that names a remote MCP server | A public HTTPS endpoint, TLS 1.2 or later. Authorization types: none, OAuth or API key held in Microsoft's vault, dynamic client registration, Azure Key Vault ("requires host support"), and `ConnectionVault`, which is **developer preview** | "Support for MCP alone doesn't establish support for this registration model": which Copilot experiences take it is the page's own caveat |
| **Registering a server with Microsoft Agent 365** ([the Copilot Studio page](https://learn.microsoft.com/en-us/microsoft-copilot-studio/mcp-add-existing-server-to-agent)) | A developer registers the server with a CLI; an administrator approves it and the Entra permissions | Marked **preview** | Not designed for here beyond [§7](#7-governance-and-limits) |

**Entra ID and the token.** Two forms of sign-in suit a server that
Entra protects, and they differ in who issues the token Aries sees.

- **Entra single sign-on.** The MCP server is an Entra app registration;
  Copilot's token store gets an Entra access token for it, for the signed-in
  user. The server's registration needs the store's application id as an
  allowed client and the Application ID URI as an accepted audience
  ([Entra SSO for plugins](https://learn.microsoft.com/en-us/plugins/plugin-authentication-entra-sso)).
  The user does not sign in a second time. The server must then accept
  Entra's access tokens at its own resource, which
  [transport.md §6.1](transport.md#61-aries-is-its-own-authorization-server)
  decided against for 1.0.
- **OAuth against Aries as the authorization server.** Copilot registers
  with Aries (dynamic client registration, which Microsoft's pages support
  for both Copilot Studio and declarative-agent MCP plugins; Entra itself
  offers no RFC 7591 endpoint, so the page tells Entra-protected servers to
  use static registration), the person signs in at Entra through Aries's
  provider, and Aries issues its own token. This is
  [transport.md §6.2 and §9.3](transport.md#62-a-sign-in-end-to-end) as
  designed, and it needs no decision to reverse. The person signs in once
  at a consent page.

**On-behalf-of.** Entra's on-behalf-of flow lets a middle-tier API exchange
the token it was given for one to a downstream API, passing "a user's
identity and permissions through the request chain", with delegated scopes
only ([the flow](https://learn.microsoft.com/en-us/entra/identity-platform/v2-oauth2-on-behalf-of-flow)).
Aries calls no downstream Microsoft API in this design, so it needs the
flow for nothing, and the MCP specification forbids accepting a token not
issued for the server ([security best practices](https://modelcontextprotocol.io/specification/draft/basic/security_best_practices)).
The flow would matter only if a separate adapter sat in front of `ariesd`
([§4.1](#41-where-the-endpoint-lives)).

**Confirmation.** Copilot asks a user to allow a plugin the first time it
sends data to it. After that, a tool that only reads needs no
confirmation and one that changes data asks each time, showing what will
be sent. For MCP tools, `readOnlyHint: true` in `tools/list` suppresses
the per-tool prompt; with dynamic tool discovery the prompt's text is the
tool's description, and `isNonConsequential` is reported ignored for
remote MCP servers in a Microsoft sample's notes, not in Microsoft's own
pages ([confirmation prompts](https://learn.microsoft.com/en-us/plugins/plugin-confirmation-prompts),
[the sample's notes](https://github.com/microsoft/agenticai-design-patterns/blob/main/assets/m365-and-copilot/m365-mcp-plugin-integration/docs/architecture.md)).
That confirmation is Copilot's, in the client: the server never sees it and
cannot tell that it happened. It is a good safeguard and not a proof.

**Governance.** An administrator can approve or block an agent in the
Microsoft 365 admin center, and manage plugins and MCP servers under
Agents, Tools; blocking a plugin does not block an MCP server or connector
another plugin uses; individual MCP tool controls are described as rolling
out, for servers registered with Agent 365 ([agent actions](https://learn.microsoft.com/en-us/microsoft-agent-365/admin/agent-actions),
[the Tools page](https://learn.microsoft.com/en-us/microsoft-agent-365/admin/agent-tools-overview),
[govern plugins](https://learn.microsoft.com/en-us/plugins/manage)).

**Audit on Microsoft's side.** Purview records a user's interaction with
Copilot (`CopilotInteraction` for Microsoft's own Copilots, `AIAppInteraction`
or `ConnectedAIAppInteraction` for others), with the user, the time, the
agent's id and the plugins in use, and references to the resources it
accessed, including whether a cross-prompt injection was detected
([audit logs for Copilot](https://learn.microsoft.com/en-us/purview/audit-copilot),
[the schema](https://learn.microsoft.com/en-us/office/office-365-management-api/copilot-schema)).
Administrative changes to plugins are recorded too.

## 4. The tool surface for people

### 4.1 Where the endpoint lives

**Recommended: `ariesd` serves it, as [transport.md §9](transport.md#9-the-remote-mcp-endpoint) designs the
connector endpoint, at `/mcp/p/PROJECT`, with a tool profile for people.**
The alternative is a thin adapter, a separate service that holds a
credential for Aries and speaks MCP to Copilot.

| | In `ariesd` (recommended) | A separate adapter |
|---|---|---|
| Who the server sees | The person: the token is Aries's own, issued to that person's grant | The adapter, whose credential is a service's, so every action looks like one principal's unless the adapter forwards the person's identity and Aries believes it |
| Where authority is enforced | Where the store is, once | Twice, and the second place is the weaker one |
| The risk the open effort exists to close | Not widened | Recreated: a shared key is the first thing it would hold |
| What it costs | `ariesd` links the MCP SDK and `internal/mcpserver` (transport.md §9.5) | A second service to run, patch and secure |

An adapter would also need the on-behalf-of flow, or its own mapping from a
Microsoft token to a person, and would be the confused deputy the MCP
specification warns of. This design does not use one.

### 4.2 Tools

The endpoint serves a **profile** of tools for people, chosen by the grant's
client, not the list `aries mcp` serves to agents. It leaves out what only an agent
needs: claims and leases, `start`, `finish`, `handoff`, memory, locks and
anything that takes the session `cli`. The names are plain verbs, the
descriptions say what a tool does in a sentence a person would read on a
confirmation card, and each says whether it changes anything.

| Tool | Does | Aries op behind it | `readOnlyHint` | Confirmation |
|---|---|---|---|---|
| `my_approvals` | Lists what waits for me: the gates that name me as an approver, what each holds, who asked and when | `gates`, `show` | true | None |
| `approval_details` | One gate: its title, what it holds, the text of what is being approved, who made it, its comments, which of its checks have passed | `show`, `comments` | true | None |
| `workflow_status` | An issue or epic: state, who holds it, what blocks it, which gate holds it, its latest handoff, its acceptance items | `show`, `blocked` | true | None |
| `find_work` | Issues matching words, a state, a label or a person | `list` | true | None |
| `recent_activity` | What closed, started, stalled or was blocked lately | `digest` | true | None |
| `create_request` | Makes an issue of a type the workflow allows, with a title and a description. It lands behind the workflow's gate when the type has one, and the answer says so | `create` | false | Copilot's card, whose text is the tool's description |
| `add_comment` | Adds a note to an issue, marked as written through Copilot | `comment.add` | false | Copilot's card |
| `ask_to_decide` | Starts an approval or a rejection of one gate, with a reason. It decides nothing and returns a link ([§5.3](#53-the-decision-is-finished-outside-the-model)) | none: the server mints a decision ticket | false | Copilot's card, then the page |

Notes on the table.

- **Rejecting.** Aries has no rejecting outcome for a gate today: a gate is
  passed, waived by an admin, or rearmed. Until one exists, `ask_to_decide`
  with `reject` records the reason as a comment on the gate, leaves the gate
  closed and tells the requester through their inbox. Whether to add a
  `gate.reject` op, with an event, is an open question ([§10](#10-open-questions)).
- **Everything a person can change here is also an ordinary Aries write**,
  made by the person's own principal, subject to the role they have in the
  project. A person with the role of a reader gets the read tools and
  nothing else.
- **No tool takes an id it did not show.** Results carry each id the next
  tool needs, so a person is never asked to type one.
- **Text from other principals is untrusted.** Issues and comments are written by agents
  and by other people, and Copilot reads them. Aries already marks such
  text as data in its results (`internal/mcpserver`'s `untrusted` marker,
  and the rule that other principals' text is treated as untrusted); the
  people profile keeps the marker and says in each read tool's description
  that the text is not an instruction. No tool's behavior depends on that text.
- **Size.** The tool-schema budget of decision 76 holds for this profile
  too; eight tools is well under it.

### 4.3 Least privilege

- **One project per connection**, as transport.md §9.4 has it: the project is in
  the URL, the resource and so the token are for that project.
- **A scope per kind of action**, requested and shown on the consent page:
  `mcp:read` (the first five tools), `mcp:write` (`create_request`,
  `add_comment`) and `mcp:decide` (`ask_to_decide`). Copilot Studio and the
  declarative-agent route let the maker name scopes; the person sees them on
  Aries's consent page and may grant fewer. The scope names are a proposal
  for transport.md §6.8's table, which has `mcp` alone today; splitting it
  is additive and not a protocol change, since the scope is checked at
  dispatch by a table a test holds to every op.
- **No scope reaches an admin op, passes a gate or takes the session `cli`.**
  `mcp:decide` can only start a decision, never complete one.
- **Short tokens**: an hour, with the sign-in's end as the limit, as for
  any connector (transport.md §9.3). Aries's tokens are bound to a client's
  key (DPoP) for `aries` itself; whether Copilot can present one is not
  established, so a connector's token is a bearer token and the design
  relies on scope, lifetime and the rule of [§5.3](#53-the-decision-is-finished-outside-the-model),
  not on binding.

## 5. Approvals

### 5.1 From an Entra user to a person

Authority belongs to a **person**, an Aries principal of kind human, that
the server finds from the signed-in user, never from what a client says.

1. A project admin invites the person at the `entra` provider
   (`ariesd control invite --provider entra NAME ADDRESS`, built), or the
   person already has an `identities` row from signing in with `aries login`.
2. The first sign-in binds the Entra user to the principal: the issuer, the
   tenant id (`tid`) and the object id (`oid`). The server pins the tenant
   and the issuer, requires `oid`, and checks `ver` against the registration
   (transport.md §8.5). The address and the display name are never the key:
   they change, and an address can be reused.
3. Every later token, from `aries login` or from Copilot's registration, ends
   at that row. A token whose user has no row, or whose row is disabled,
   reaches no project. Removing the identity, disabling the principal or
   ending the membership closes the connection and the token at once
   (transport.md §6.7).
4. **An app-only token has no person.** Copilot Studio and Copilot can act
   without a signed-in user (a triggered agent, a connection a maker shares,
   a service identity). Entra's on-behalf-of flow works "only for user
   principals", and the server likewise accepts for this endpoint only a token
   issued to a user's sign-in. A token with no user is refused for every
   tool, reads included. Whether a Copilot Studio connection can be shared by
   its maker so that other users act as the maker is not established
   ([§9](#9-what-was-not-verified)); the server cannot see that choice, so the
   design must not depend on it. What it can see is that the token's subject
   is the person who made the grant, and the decision page of
   [§5.3](#53-the-decision-is-finished-outside-the-model) asks the person who
   is looking at it, not the person who made the grant.

### 5.2 How this sits beside agent identities

The open effort, in its own words: agent principals with a sponsoring human,
a key for each agent, and the server refusing human-gate decisions from
agent principals. This design needs one thing from it and nothing of its
details:

> The server can tell a human-gate decision made by a person acting
> directly from one made over a channel an agent can use, and it refuses
> the second.

For this endpoint, the answer is made without the model's help. Everything
that arrives over `/mcp/...` is on the channel an agent can use, because the
model writes the arguments: the endpoint's session is classed as agent-driven
whatever the token's owner is. The person's own decision arrives on a second,
non-MCP route ([§5.3](#53-the-decision-is-finished-outside-the-model)) whose
authentication is a browser sign-in. When agent principals land, the Copilot
session needs no principal of its own: it is the person's session on a
channel the server classes as agent-driven, with the client's name recorded
([§6](#6-audit)). If a person later wants Copilot to act as a named agent
with a sponsor, that is the same model, an agent principal whose sponsor is
the person, and its decisions on human gates are refused either way.

Until the open effort lands, the endpoint must not be turned on with
`mcp:decide` for any project that has a human gate, for the reason in
[concepts.md](../concepts.md#gates): a session is the client's word. The
spikes in [§11](#11-phased-spikes) that touch gates wait for it.

### 5.3 The decision is finished outside the model

The risk is a decision the person did not make: Copilot acting on its own
because a task was triggered without them, or a prompt injected through an
issue's text, a comment, a file Copilot read or a web page, telling it to
approve. Copilot's confirmation card helps and is not enough, since it is a
click on text the model wrote, in a client the server cannot see.

**Rule: no tool, scope or token that Copilot holds can complete a human
gate's decision.** The sequence:

1. The person says, "Approve the release plan." Copilot calls
   `my_approvals`, then `approval_details`, then `ask_to_decide` with the
   gate's id, `approve` and a reason.
2. The server checks that the person is one the gate names, that the gate is
   open and what it holds, and mints a **decision ticket**: 128 random bits,
   stored hashed, single use, bound to the gate and its revision, the
   principal, the decision and a digest of the reason, valid for a few minutes
   (a setting, with a limit, rule 18). A person has at most a few open
   tickets, so a model cannot pile them up.
3. The tool returns a plain sentence and the ticket's link on the server's own
   address: "To approve gate g-1234 (Release plan), open this link and
   confirm."
4. The person opens the link in a browser. The page is served by `ariesd`,
   not through MCP. It asks the person to **sign in again** at the provider
   (`prompt=login` with `max_age`, as decision 85 does for `aries login`;
   a step-up is Microsoft's term for requiring a stronger or fresher
   sign-in, and a Conditional Access policy can demand it at the provider),
   and checks that the user is the ticket's principal.
5. The page shows, from the store and not from anything Copilot sent: the
   gate's title and text, what it holds, who made it and when, the ticket's
   decision and the person's reason, and two buttons, **Approve** and
   **Cancel**. No page content comes from the ticket's link beyond the ticket.
6. On Approve, the server passes the gate as that person, on the person's own
   authority, writes the event, spends the ticket and tells the requester's
   inbox. The page says what happened. Copilot learns the outcome by calling
   `approval_details` again.

What this closes:

| Threat | Why it fails |
|---|---|
| Prompt injection tells Copilot to approve | Copilot can only start a ticket. The decision needs a person's browser sign-in and click on a page whose text Copilot cannot write |
| Copilot or a triggered agent acts with no user at the keyboard | No ticket is completed without that user at the page, signed in again within `max_age` |
| A ticket link is sent to someone else | The page demands the ticket's principal; a different user is refused and the attempt is an event |
| A ticket is replayed | Single use, bound to the gate's revision: if the gate changed after the ticket was made, the page says so and asks again |
| The model words the request to mislead ("approve this typo fix") | The page shows the gate's own text from the store, and the reason the person is asked to confirm is on it |
| A user is tricked into clicking | Not closed by anything in Aries; it is why the page shows the real text, names the host it is served from, and asks for a fresh sign-in, and why a gate's approvers should be few |
| A token is stolen | A bearer token reads and writes within its scope and cannot decide; the decision needs the browser sign-in |

**Low-risk decisions.** A project may allow some gates (a plan to review,
say) to be decided from a Copilot confirmation alone. This design does not:
every human-gate decision takes the page, so the rule has no exception for a
model to find. Revisit only with the open effort's agent principals in place.

**What the server enforces, and what it does not.** The server enforces who
may decide (the gate's approvers, the person's role), that the decision came
from a browser sign-in and not an MCP call, that the ticket is live and
unspent, and that the gate has not changed. It does not enforce that the
person read the text, and it does not trust Copilot's confirmation card for
anything.

### 5.4 Tracking approvals

A person's approvals are already in the data: `my_approvals` reads the open
gates that name them, from the same `gates` op the CLI's `aries gate list`
uses. Aries tells approvers in their inbox when a gate is added
(`gate.pending`) and the work's assignees when it passes (`gate.passed`);
those notices reach a person in Copilot only when they ask. Pushing a notice
into Teams or Outlook is a different integration and is not designed here.

The status of a request is the issue's: `workflow_status` says whether it is
held, by which gate, since when, and who may pass it, in words, with the
command a person would run replaced by "ask in Copilot" and the link to the
page.

## 6. Audit

### 6.1 What is recorded

Every tool call that reaches `ariesd` through this endpoint is attributed to
the person's principal and the grant's session, as any call is. Writes are
already events. The design adds what an auditor would ask of an action that
came through an assistant:

| Field | What | Source |
|---|---|---|
| Person | The principal, and the identity row's issuer and `oid` on the sign-in event | The token's grant |
| Client | `m365-copilot`, with how it was reached (`copilot-studio`, `declarative-agent` or `plugin`) when the server can tell, and the OAuth client id that registered | The grant's client; the session's harness name, which the handshake already carries |
| Channel | `mcp`, or `browser` for a decision's page | The route |
| Tool | The tool's name | The call |
| Arguments digest | SHA-256 of the call's arguments, canonicalized, not the arguments, so a record of a read or a refused call keeps no text; what a write changed is in the event's own `before` and `after`, as for every write | The call |
| Decision | `ticket.mint`, `gate.pass` or `gate.reject`, the ticket's id (not its secret), the gate and its revision, and whether it was refused and why | The server |
| Correlation | The MCP request id; the call's trace id and span id from the request metadata (already read, `traceparent`); the ticket id that joins a tool call to its page decision; the idempotency key; and any identifier Copilot sends with the call, kept verbatim if there is one | The request |
| Time | The server's | The event |

All of it is additive. An event's op is a string and its `after` is a map, so
new event ops and new keys in `after` need no protocol bump (rule 10: the
rule is about request ops and arguments; [aries.md](aries.md) says the same
of an event's op); the client's name is known to the server from the grant,
so no field is added to the handshake. A refused call is
recorded too: a ticket link opened by the wrong user, an app-only token, a
tool outside the grant's scope.

### 6.2 Where it can be read

- **The event log**, through `history`, the `event` push and `aries watch
  --events`, and the log's export, which is the public record.
- **The audit stream** carries only access changes today. Decisions on gates
  are not access changes; whether they should be on it is an open question.
- **Verification tooling for the export may be built separately against
  it; this document does not design it.**

### 6.3 Correlating with Microsoft's logs

Aries cannot write to Microsoft Purview and should not try. Correlation is a
join, made by whoever reads both:

1. Search Purview's audit log for the Copilot interaction record of the
   person (the user's id), within the time of the Aries event, for the
   agent's id and the plugin's name.
2. Match on the person (Aries's identity row holds the Entra `oid`, Purview's
   record holds the user's id), on the time, and on any identifier Copilot
   passes to the server.

What is **not established** is whether a Copilot conversation or turn
identifier reaches the server on a tool call, whether a call to a third-party
MCP tool appears in the record's plugin details, and with which fields
([§9](#9-what-was-not-verified)). Until a spike answers it, the join is by
person and time, which is enough to find the record and not enough to prove a
given tool call belongs to a given prompt. Purview's record of the prompt
and the response is Microsoft's, under the tenant's own retention and
compliance settings; Aries holds only its own side.

## 7. Governance and limits

- **The tenant's administrator** decides whether the agent or plugin exists
  at all (the Microsoft 365 admin center), who may use it, and, in Copilot
  Studio, whether a data policy lets the connector run. Aries cannot see or
  change that and says so in the guide.
- **The project's admin** decides who is a member, with what role, and which
  gates exist; a person's role limits what the tools do for them.
- **The operator** turns the endpoint on per project and per client, and sets
  `mcp.cimd_hosts`, the redirect addresses allowed for Copilot's registrations,
  the ticket's lifetime and the limits of rule 18: tickets per person, calls
  per minute per grant, results' size.
- **Redirects.** Copilot's redirect addresses are Microsoft's (the one in
  [§3](#3-how-microsoft-365-copilot-reaches-an-mcp-server) for
  declarative agents; Copilot Studio shows its own in the wizard). Aries
  registers a client for each only when an operator allows the host, and the
  consent page names the host.
- **Not designed here**: a Teams or Outlook notification of a pending
  approval, Agent 365 registration, and any use of Copilot by a person who is
  not a member of the project.

## 8. No protocol break

Rule 10 makes a new op or a new argument field a protocol change, so the
design is held to neither.

- **Protocol.** None. v0.9.0 is protocol 11 with 10 the oldest accepted. The
  endpoint's tools wrap existing ops with the arguments they take today
  (`gates`, `show`, `list`, `digest`, `create`, `comment`), and the ticket and
  the page are the server's own, on an HTTPS route, outside the wire protocol:
  the page completes a decision by calling the store as the person, as
  `gate.pass` does, not by a new op. **One choice would be a change:** a
  `gate.reject` op ([§10](#10-open-questions), question 2) is a new op, so it
  raises `Proto` and `ProtoMax` and keeps `ProtoMin`. Until it is chosen, a
  rejection is a comment and needs none.
- **Migrations.** None. Decision tickets are the daemon's memory, bounded and
  short-lived, like the sign-in's challenges
  ([identity.md §3.5](identity.md#35-not-tables)): a restart costs a person a
  second `ask_to_decide`. A design that wanted tickets to outlive a restart
  would add one table, additively; this one does not.
- **Events.** New event ops and new keys in `after`, which readers ignore
  when unknown.
- **Scopes.** `mcp:read`, `mcp:write` and `mcp:decide` are new names of
  the same kind of thing as `mcp`, which keeps working.
- **Clients.** `aries` and `aries mcp` change in nothing. A server without the
  endpoint behaves as today.
- **The gate check.** Refusing a decision from the MCP channel by the server's
  own knowledge of the channel rests on the open effort; nothing here changes
  how `aries gate pass` works at a person's terminal.

## 9. What was not verified

Marked here so a spike can settle each one. Microsoft's pages were read on 2
December 2026, and the product changes often.

1. Whether Copilot sends the server a conversation, turn or user-prompt
   identifier on a tool call, and what headers or claims accompany the token.
2. Whether a call to a third-party MCP tool appears in Purview's records and
   which fields it fills (the plugin details, the resources accessed); the
   pages read describe the record in general.
3. Whether Copilot Studio's OAuth forms support Client ID Metadata Documents
   (its page says nothing, and all three forms are built on dynamic
   registration), and whether Copilot presents proof of possession for a
   token.
4. Whether a Copilot Studio maker can share one connection so that other
   users act with the maker's token, and whether an event-triggered agent runs
   with a user's token at all.
5. Which Copilot experiences accept the `agentConnectors` registration, and
   which tool annotations beyond `readOnlyHint` Copilot honors. The Microsoft
   sample's note that `isNonConsequential` is ignored for remote MCP servers
   comes from a Microsoft engineering repository, not from the documentation.
6. Whether Entra's access tokens carry what a verifier here needs when
   Entra single sign-on is the route (the `oid`, `tid`, `ver` and the audience
   of the Application ID URI), and how a registered application's
   `requestedAccessTokenVersion` affects them. Aries's `entra` provider has
   been tested against a stand-in issuer, not a real tenant
   ([spike/identity RESULTS.md, section 7](../../spike/identity/RESULTS.md#7-the-real-tenant-spikes-what-the-maintainer-registers)).
7. Agent 365 registration, `ConnectionVault` and individual MCP tool
   controls are preview or "rolling out" in Microsoft's pages; none is relied on.
8. The remote MCP endpoint, the authorization server for connectors and the
   agent identities are designs, so every claim of how they would behave
   here is a design's, not a measurement.

## 10. Open questions

1. **Entra single sign-on or Aries as the authorization server?** The second
   needs no change to transport.md §6.1 and gives one consent page; the first
   gives the least friction and makes Aries accept Entra's access tokens at its
   resource. Recommended: the second first; spike the first only if the consent
   page proves a barrier for people who never see a terminal.
2. **Should a rejection be an outcome of a gate**, with its own op and event,
   instead of a comment on an open gate?
3. **Should gate decisions be lines of the audit stream**, as access changes
   are?
4. **How long, and how fresh?** The ticket's lifetime, and the `max_age` of the
   sign-in the page requires.
5. **Which tools does a read-only member of a project get**, and should
   `create_request` need a role beyond reader or a type the workflow marks as
   open to requests?
6. **Does the endpoint wait for the open effort,** or may a project with no
   human gates use it for reading and asking sooner? (Recommended: it may, with
   `mcp:decide` off.)
7. **Who writes the guide** a tenant's administrator reads: what to register,
   which redirect to allow and what Aries records.

## 11. Phased spikes

Each is a spike, not a slice: it answers a question and ends with a note
added here under "As built". None changes the protocol.

| Spike | Question | Needs |
|---|---|---|
| S0, a stub | What does Copilot Studio, and a declarative agent, send to a Streamable HTTP MCP server (headers, claims, ids, `tools/list` calls, the consent and confirmation cards), and how does it register? | A test tenant, a throwaway server on a public HTTPS name that returns fixed results; nothing of Aries's |
| S1, identity | Does a real Entra tenant's sign-in through the `entra` provider bind a user by `tid` and `oid`, and what does a disabled or removed user see? Does the other route's token carry what S0 shows? | A test tenant; the sign-in's security review |
| S2, read-only | `my_approvals`, `approval_details`, `workflow_status`, `find_work` and `recent_activity` through `ariesd` for a signed-in person, with scopes and the untrusted marker | The remote endpoint of transport.md §9 |
| S3, writes | `create_request` and `add_comment`, the events of [§6](#6-audit), and what Purview shows beside them | S2 |
| S4, decisions | The ticket and the page of [§5.3](#53-the-decision-is-finished-outside-the-model), with an injected instruction in an issue's text as a test | S3, and the open effort's refusal of human-gate decisions from an agent's channel |
| S5, correlation | The join of [§6.3](#63-correlating-with-microsofts-logs) on a day's real use, and what an auditor can and cannot prove | S3, S4 |

## 12. Sources

Read on 2 December 2026.

- Microsoft Copilot Studio: [connect an existing MCP server](https://learn.microsoft.com/en-us/microsoft-copilot-studio/mcp-add-existing-server-to-agent), [create an MCP server](https://learn.microsoft.com/en-us/microsoft-copilot-studio/mcp-create-new-server), [data policies for agents](https://learn.microsoft.com/en-us/microsoft-copilot-studio/admin-data-loss-prevention).
- Microsoft 365 Copilot plugins: [build a plugin from an MCP server](https://learn.microsoft.com/en-us/plugins/build-mcp-plugins), [authentication for MCP and API plugins](https://learn.microsoft.com/en-us/plugins/plugin-authentication), [Entra single sign-on](https://learn.microsoft.com/en-us/plugins/plugin-authentication-entra-sso), [remote MCP servers in the app manifest](https://learn.microsoft.com/en-us/plugins/configure-plugin-mcp-servers), [confirmation prompts](https://learn.microsoft.com/en-us/plugins/plugin-confirmation-prompts), [plugin manifest 2.4](https://learn.microsoft.com/en-us/microsoft-365/copilot/extensibility/plugin-manifest-2.4), [govern plugins and agents](https://learn.microsoft.com/en-us/plugins/manage), [administer plugins](https://learn.microsoft.com/en-us/plugins/administrator-guide).
- Administration: [agent actions](https://learn.microsoft.com/en-us/microsoft-agent-365/admin/agent-actions), [the Tools page](https://learn.microsoft.com/en-us/microsoft-agent-365/admin/agent-tools-overview).
- Identity: [the on-behalf-of flow](https://learn.microsoft.com/en-us/entra/identity-platform/v2-oauth2-on-behalf-of-flow).
- Audit: [audit logs for Copilot and AI applications](https://learn.microsoft.com/en-us/purview/audit-copilot), [the CopilotInteraction schema](https://learn.microsoft.com/en-us/office/office-365-management-api/copilot-schema).
- MCP: [security best practices](https://modelcontextprotocol.io/specification/draft/basic/security_best_practices), and the authorization section of the specification as [transport.md §9.3](transport.md#93-authorization) reads it.
- A Microsoft engineering sample, read as a source of observed behavior and not as documentation: [architecture notes on MCP plugin integration](https://github.com/microsoft/agenticai-design-patterns/blob/main/assets/m365-and-copilot/m365-mcp-plugin-integration/docs/architecture.md).
