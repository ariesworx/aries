// Package server is ariesd: the daemon that owns the store and serves the
// protocol on a unix socket, and the stdio bridge that sshd runs as each
// developer key's forced command.
//
// # Trust
//
// The daemon never authenticates anyone itself. sshd authenticates the
// developer's key, and that key's authorized_keys line forces
//
//	restrict,command="ariesd stdio --principal NAME" ssh-ed25519 AAAA…
//
// so the principal is fixed by which key logged in; whatever command the
// client asks for is ignored. The bridge connects to the daemon's socket
// and sends a bridge frame naming that principal before any client byte.
// The daemon believes the bridge frame only because the socket peer is
// local and runs as the daemon's own Unix user: the socket lives in a 0700
// directory, and on Linux each connection's SO_PEERCRED uid must equal the
// daemon's. The SSH login account (server.user) is therefore the account
// ariesd runs as, and its authorized_keys holds only restricted lines.
// A bridge frame anywhere but first is refused.
//
// # Serving
//
// [New] checks a [Config] and returns a [Server]; [Listen] opens the
// socket, and [Server.Serve] accepts on it until its context ends. Each
// connection gets a goroutine that checks the peer, reads the bridge frame
// and the hello, answers with a welcome, then answers requests in order.
// [Server.Route] decodes each op's arguments strictly and calls the
// store; a refusal is a [proto.Error] whose fix names the next action. A
// connection that sends watch gets a second goroutine, which pushes its
// new inbox items and never outlives the connection. A reaper goroutine
// ends expired claims and prunes old rows ([Server.Reap], [Server.Prune]).
// Serve waits for all of them before it returns.
//
// # Many projects
//
// A server is given one store and the project it holds ([Config.Store]),
// or a control store ([Config.Control]) and holds many, each in a
// database and a store of its own. Then the hello's project is looked up
// in the control store, and the principal must be a server admin or an
// active member of it. A project's store is opened by its first
// connection and shared by the rest; a registry closes it when it has
// had none for a while, and caps how many are open. The reaper works
// through every open store, and a store is reaped as it opens. Limits
// per principal are then per principal in each project.
//
// Keys then come from the control store too. The daemon writes them to a
// file in authorized_keys form ([Server.WriteKeys]), which sshd reads
// beside the authorized_keys file kept by hand; sshd asks the daemon
// nothing. Each line names its key's fingerprint, the bridge passes it
// on, and the daemon refuses a key the store no longer holds, whatever
// the file says, and closes the connections of a key that is removed.
// When access ends (a membership,
// a principal disabled, a project archived) the daemon closes the
// connections it had let in and ends the claims it held, in the stores
// that are open, and in the others as they open ([Server.Sweep]).
//
// [Limits] bound what one principal can make the daemon do: its
// connections, their idle time, its write rate and its refusal log lines,
// besides the store's limits. They are counted in memory, per daemon.
//
// [ResolveSettings] builds the ariesd commands' [Settings] from flags,
// the environment and a config file. [Bridge] is `ariesd stdio`, and
// [Probe] the health check `ariesd upgrade` runs after a restart.
// [Status] is `ariesd status`: the status report, asked for over the
// socket by the daemon's own user under a reserved principal, as Probe
// connects.
//
// The daemon measures itself through Config.Telemetry (observe.go): its
// requests, handshakes, connections, limits, stores, claims and reaper,
// with attributes whose values a client cannot choose. [Server.Ready] is
// what /readyz answers from. With no Telemetry nothing is recorded.
//
// # Who may do what, and where
//
// A rule is checked in the layer that holds what it decides by
// (docs/design/domain-review.md L7, R8). Look here first for the rule
// that stops a principal doing something, then in the file named.
//
// The server checks what needs the connection or the server's own
// config, before a request reaches a store:
//   - who connects: the key and its end (keys.go, expiry.go), the
//     sign-in and its scopes (signin.go, exchange.go), and in a server of
//     many projects the principal's access to the hello's project
//     (Server.admit in server.go: a server admin or an active member,
//     never a disabled principal);
//   - which ops a sign-in may call and which sessions it may take
//     (scopes.go: mayCall and the scopes of each op, and mayTakeSession,
//     which keeps the sessions cli and ci from a sign-in without the
//     scope for them);
//   - writes to an archived project (archivedWrite in server.go), and
//     [Limits] on what one principal makes the daemon do;
//   - `aries away`, a renew of every session's claims (renew in
//     work.go), only for a person ([store.PersonKind]) in the session
//     cli: it is checked here, before the lease is parsed, because its
//     refusal of a principal that is not a person names the kinds:
//     setting (kindsFix in gates.go), which only the server reads;
//   - the server-admin ops (Server.serverOnly in admin.go), before the
//     handler reads anything, so that the refusal does not say whether
//     what the request names exists; and which projects an admin op may
//     name (Server.project in admin.go), and what of the status report
//     and an account's trail a principal is shown (status.go, trail.go),
//     all read from the control store's index (IsServerAdmin, Access).
//
// The stores check who may change what, in the same transaction as the
// change, whichever transport or client sent it:
//   - in a project's store (internal/store): the claim's holder or an
//     admin alone changes an issue someone holds (rule 5, wtx.guard in
//     authz.go); who may pass, waive or report a gate, from which
//     session (gates.go, ci_gates.go); setting the workflow
//     (workflow.go), resolving a conflict (conflicts.go) and a forced
//     start (start_blocked.go), each a person's act in the session cli;
//     and the project's admins ([store.Store.IsAdmin]), which every
//     write takes into account, prices and plans among them;
//   - in the control store: who may change principals, their keys,
//     memberships, roles and identities (control_authz.go), and
//     organization memory (orgauth.go). The control store refuses a
//     server-admin op itself too; the server's serverOnly only refuses
//     it first.
//
// # Areas
//
// The handlers of ops are in files by the context that owns the op
// (docs/design/domain-review.md §2), and route.go holds only the routing:
// [Server.Route], the table of handlers and typed. The stores' interfaces
// (stores.go) are split the same way.
//
// Work tracking: issues.go (create, show, list, ready, blocked, update,
// close, dependencies, labels, comments, history, accept), work.go (start,
// finish, handoff, renew, claims), wire.go (the wire forms they share),
// gates.go, workflow.go, briefs.go, blocked.go (the refusals of a blocked
// start), digest.go and the Store, Issues, Graph, Work, Gates, Workflows
// interfaces.
//
// Coordination: agents.go, inbox.go, locks.go and announce.go, and the
// Locks and Announcements interfaces. Memory: memory.go and org.go.
// Offline and conflicts: conflicts.go. Cost: cost.go, usage.go and
// hours.go. Identity and access: the control store's interfaces
// (Control, Index, ProjectAdmin, PrincipalAdmin, SignIns, TrustRules),
// admin.go, keys.go, expiry.go, conns.go, identities.go, signin.go,
// signinpending.go, exchange.go, trust.go, trail.go (what an account left
// behind), scopes.go, project.go, settings_workload.go (the workload:
// setting) and kinds.go (the kinds: setting).
// Transport: server.go, https.go, bridge.go, tls.go, listen.go, errors.go
// (an op's refusals as the protocol words them), and the peer check of
// the socket: peer_linux.go, peer_other.go and platform.go.
// Operations: status.go, localstatus.go (`ariesd status`), audit.go,
// observe.go, trace.go, journal.go (the log), settings.go, limits.go,
// clock.go (the one store.Clock), registry.go (the open project stores),
// probe.go (the health check), dbfiles.go (the database's secret files)
// and apparmor.go (where the profile lets ariesd read).
//
// The design is docs/design/aries.md: §2 for the transport and the
// trust model, the "As built" notes in §7 for claims, the inbox,
// authorization and the limits, §15 for many projects, and §16 for
// observability.
package server
