package logs

import "slices"

// Event is the stable name of what a log line reports, the value of its
// event field. An alert matches the name, not the line's message, which
// may be reworded (design §16.4). A name is never changed once it has
// shipped; a new event is added to the list below, to [Events] and to
// the table in docs/server.md, which tests hold together.
type Event string

// The events of ariesd's log.
const (
	// The daemon. DaemonReload is a SIGHUP, which rereads the login
	// providers' files.
	DaemonServing Event = "daemon.serving"
	DaemonReload  Event = "daemon.reload"
	AdminCheck    Event = "admin.check_failed"
	AdminWarning  Event = "admin.unvouched"
	SystemdNotify Event = "systemd.notify_failed"
	LogSuppressed Event = "log.suppressed"

	// Connections and the handshake.
	ConnAccept      Event = "conn.accept_failed"
	ConnCapRefused  Event = "conn.cap_refused"
	ConnPeerRefused Event = "conn.peer_refused"
	ConnOpened      Event = "conn.opened"
	ConnIdleClosed  Event = "conn.idle_closed"
	ConnReadFailed  Event = "conn.read_failed"
	ConnWriteFailed Event = "conn.write_failed"
	ConnAccessEnded Event = "conn.access_ended"
	ConnDropped     Event = "conn.dropped"
	ConnKeyLookup   Event = "conn.key_lookup_ignored"
	HandshakeFailed Event = "handshake.failed"
	AgentHarness    Event = "agent.harness_ignored"
	AgentRegister   Event = "agent.register_failed"

	// Requests.
	RequestDone    Event = "request.done"
	RequestRefused Event = "request.refused"
	RequestFailed  Event = "request.failed"
	RequestPart    Event = "request.part_failed"
	// RequestUnknown: a write's COMMIT was sent and its answer lost, so
	// it may stand; its connection is closed unanswered.
	RequestUnknown Event = "request.commit_unknown"

	// Projects and their stores.
	ProjectAdded       Event = "project.added"
	ProjectOpened      Event = "project.opened"
	ProjectOpenFailed  Event = "project.open_failed"
	ProjectNotOpened   Event = "project.not_opened"
	ProjectClosed      Event = "project.closed"
	ProjectCloseFailed Event = "project.close_failed"
	StoreSchemaTooNew  Event = "store.schema_too_new"
	StoreUnsafeAccount Event = "store.unsafe_account"
	// StoreLogRewritten: a migration rewrote a schema's event log to
	// handles and its machines as record_machine says, with how many
	// events kept a name that has no principal's row.
	StoreLogRewritten Event = "store.log_rewritten"
	ControlReload     Event = "control.reload_failed"
	ControlIndexStale Event = "control.index_stale"

	// Claims, the reaper and the access sweep.
	ClaimExpired  Event = "claim.expired"
	ClaimReleased Event = "claim.released"
	// LockExpired is a hold or a place in a lock's queue the reaper ended
	// for its lease, and LockReleased one that ended for lost access.
	LockExpired  Event = "lock.expired"
	LockReleased Event = "lock.released"
	// The gate events are a gate's changes: added, passed (by a person or
	// a CI job's report), failed (a CI job's report), waived and
	// rearmed (design §20.9).
	GateAdded         Event = "gate.added"
	GatePassed        Event = "gate.passed"
	GateFailed        Event = "gate.failed"
	GateWaived        Event = "gate.waived"
	GateRearmed       Event = "gate.rearmed"
	ReaperFailed      Event = "reaper.failed"
	ReaperPruneFailed Event = "reaper.prune_failed"
	ReaperPruned      Event = "reaper.pruned"
	SweepFailed       Event = "access.sweep_failed"

	// The keys file.
	KeysFileWritten     Event = "keys_file.written"
	KeysFileWriteFailed Event = "keys_file.write_failed"
	KeysFileHeldBack    Event = "keys_file.key_held_back"
	KeysFileLeftOut     Event = "keys_file.key_left_out"
	// KeysFileRemoved is the keys file ariesd wrote, removed because SSH
	// is off.
	KeysFileRemoved Event = "keys_file.removed"
	// AuthorizedKeysKeyType is a line of the hand-maintained
	// authorized_keys file whose key is of a type the server does not
	// take (keys: accept:): sshd still reads it, the key proof refuses it.
	AuthorizedKeysKeyType Event = "authorized_keys.key_type"
	// KeyExpired is a key of the control store that reached its end: its
	// line is gone from the keys file, and the connections it signed in
	// were closed.
	KeyExpired Event = "key.expired"

	// The HTTPS listener (transport.md §4): listening, stopped by an
	// error, and a connection refused before its hello (the key proof,
	// a browser's origin, the limits), sampled per address. A TLS
	// certificate from files is read again when its files change.
	HTTPSListening      Event = "https.listening"
	HTTPSStopped        Event = "https.listener_stopped"
	HTTPSRefused        Event = "https.refused"
	TLSCertReloaded     Event = "tls.cert_reloaded"
	TLSCertReloadFailed Event = "tls.cert_reload_failed"
	// TLSCertLegacyKey: the certificate of mode files has a P-256 or
	// Ed25519 key, warned at start unless crypto: legacy_signing: allow
	// is set (docs/design/pqc.md §5.4).
	TLSCertLegacyKey Event = "tls.cert_legacy_key"

	// Key exchange (docs/design/pqc.md §5.3): the listener's
	// key_exchange is any, which serves a client that offers no
	// post-quantum hybrid a classical key exchange, warned at start; a
	// TLS client of ariesd's (OIDC, the event sink) that negotiated a
	// classical group with a peer, once per group; and a crypto:
	// profile: SSH cannot meet (cnsa2) with SSH on.
	TLSKeyExchangeAny Event = "tls.key_exchange_any"
	TLSPeerClassical  Event = "tls.peer_classical"
	CryptoProfileSSH  Event = "crypto.profile_ssh"
	// CryptoProfileProxy: crypto: profile: cnsa2 with the listener in
	// mode proxy, whose TLS is the proxy's, warned at start.
	CryptoProfileProxy Event = "crypto.profile_proxy"
	// CryptoLegacySigning: crypto: legacy_signing: allow, which keeps
	// Ed25519 and P-256 signatures until a release by 31 March 2027
	// removes it (docs/design/pqc.md §5.4, P3 R2), warned at start.
	CryptoLegacySigning Event = "crypto.legacy_signing_allowed"

	// Sign-in (transport.md §6): a sign-in granted, a step of one refused
	// (sampled per address before the provider, by code after it), a
	// sign-in ended with the connections it closed, a provider that could
	// not be reached or read, a provider's files read again at a SIGHUP or
	// not, and a project whose inbox could not be told of a sign-in. None
	// holds a token, a code or an address.
	SignInGranted              Event = "signin.granted"
	SignInRefused              Event = "signin.refused"
	SignInEnded                Event = "signin.ended"
	SignInProviderFailed       Event = "signin.provider_failed"
	SignInProviderReloaded     Event = "signin.provider_reloaded"
	SignInProviderReloadFailed Event = "signin.provider_reload_failed"
	SignInAnnounceFailed       Event = "signin.announce_failed"
	// A signature in an algorithm refused from R2 or 31 March 2027
	// (docs/design/pqc.md §5.4): a DPoP proof in ES256, at a sign-in or
	// a connection, or an ID or workload token a provider signed ES256.
	// It names the principal, the provider and the sign-in by id.
	SignInLegacyAlg Event = "signin.legacy_alg"

	// The clock.
	ClockBehind       Event = "clock.behind"
	ClockCaughtUp     Event = "clock.caught_up"
	ClockStepped      Event = "clock.stepped"
	ClockStepSettled  Event = "clock.step_settled"
	ClockSettleFailed Event = "clock.settle_failed"

	// The database.
	DatabaseCheckFailed Event = "database.check_failed"
	// DatabaseTLSUnverified: at start, a DSN that reaches Postgres over
	// the network without sslmode=verify-full (docs/design/pqc.md §5.2).
	DatabaseTLSUnverified Event = "database.tls_unverified"

	// Telemetry.
	TelemetryOn              Event = "telemetry.on"
	TelemetryOff             Event = "telemetry.off"
	TelemetryStopFailed      Event = "telemetry.stop_failed"
	TelemetryExportFailed    Event = "telemetry.export_failed"
	TelemetryExportRecovered Event = "telemetry.export_recovered"
	TelemetrySDKError        Event = "telemetry.sdk_error"
	TelemetryScrapeFailed    Event = "telemetry.scrape_failed"
	TelemetryListening       Event = "telemetry.listening"
	TelemetryListenerError   Event = "telemetry.listener_error"
	TelemetryListenerStopped Event = "telemetry.listener_stopped"
	TelemetryKeyMade         Event = "telemetry.key_made"
	TelemetryKeyFound        Event = "telemetry.key_found"
	TelemetryKeyUnavailable  Event = "telemetry.key_unavailable"

	// The event sink (docs/design/event-export.md §3.7), each at most
	// once a minute: a POST that failed, with its status and result,
	// and the events dropped since the last line.
	EventsPostFailed Event = "events.post_failed"
	EventsDropped    Event = "events.dropped"

	// The audit stream (decision 30): one line for each event of the
	// control store's log that changes who has access to what, named
	// for the event's op. AuditReadFailed is the stream's own failure:
	// the lines are late, and the event log has lost nothing.
	AuditProjectAdd        Event = "audit.project.add"
	AuditProjectArchive    Event = "audit.project.archive"
	AuditProjectActivate   Event = "audit.project.activate"
	AuditPrincipalAdd      Event = "audit.principal.add"
	AuditPrincipalDisable  Event = "audit.principal.disable"
	AuditPrincipalEnable   Event = "audit.principal.enable"
	AuditPrincipalSet      Event = "audit.principal.set"
	AuditKeyAdd            Event = "audit.key.add"
	AuditKeyRemove         Event = "audit.key.remove"
	AuditMemberSet         Event = "audit.member.set"
	AuditMemberRemove      Event = "audit.member.remove"
	AuditIdentityInvite    Event = "audit.identity.invite"
	AuditIdentityRemove    Event = "audit.identity.remove"
	AuditIdentityBind      Event = "audit.identity.bind"
	AuditSignInGrant       Event = "audit.signin.grant"
	AuditSignInEnd         Event = "audit.signin.end"
	AuditTrustAdd          Event = "audit.trust.add"
	AuditTrustSet          Event = "audit.trust.set"
	AuditTrustRemove       Event = "audit.trust.remove"
	AuditCoordinatorGrant  Event = "audit.coordinator.grant"
	AuditCoordinatorRevoke Event = "audit.coordinator.revoke"
	AuditReadFailed        Event = "audit.read_failed"
)

// events is every Event, in the order the guide lists them. A test
// fails when a constant above is missing from it.
var events = []Event{
	DaemonServing, DaemonReload, AdminCheck, AdminWarning, SystemdNotify, LogSuppressed,
	ConnAccept, ConnCapRefused, ConnPeerRefused, ConnOpened, ConnIdleClosed, ConnReadFailed, ConnWriteFailed, ConnAccessEnded,
	ConnDropped, ConnKeyLookup, HandshakeFailed, AgentHarness, AgentRegister,
	RequestDone, RequestRefused, RequestFailed, RequestPart, RequestUnknown,
	ProjectAdded, ProjectOpened, ProjectOpenFailed, ProjectNotOpened, ProjectClosed, ProjectCloseFailed,
	StoreSchemaTooNew, StoreUnsafeAccount, StoreLogRewritten, ControlReload, ControlIndexStale,
	ClaimExpired, ClaimReleased, LockExpired, LockReleased, GateAdded, GatePassed, GateFailed, GateWaived, GateRearmed, ReaperFailed, ReaperPruneFailed, ReaperPruned, SweepFailed,
	KeysFileWritten, KeysFileWriteFailed, KeysFileHeldBack, KeysFileLeftOut, KeysFileRemoved, AuthorizedKeysKeyType, KeyExpired,
	HTTPSListening, HTTPSStopped, HTTPSRefused, TLSCertReloaded, TLSCertReloadFailed, TLSCertLegacyKey,
	TLSKeyExchangeAny, TLSPeerClassical, CryptoProfileSSH, CryptoProfileProxy, CryptoLegacySigning,
	SignInGranted, SignInRefused, SignInEnded, SignInProviderFailed, SignInProviderReloaded, SignInProviderReloadFailed, SignInAnnounceFailed, SignInLegacyAlg,
	ClockBehind, ClockCaughtUp, ClockStepped, ClockStepSettled, ClockSettleFailed,
	DatabaseCheckFailed, DatabaseTLSUnverified,
	TelemetryOn, TelemetryOff, TelemetryStopFailed, TelemetryExportFailed, TelemetryExportRecovered, TelemetrySDKError,
	TelemetryScrapeFailed, TelemetryListening, TelemetryListenerError, TelemetryListenerStopped,
	TelemetryKeyMade, TelemetryKeyFound, TelemetryKeyUnavailable,
	EventsPostFailed, EventsDropped,
	AuditProjectAdd, AuditProjectArchive, AuditProjectActivate, AuditPrincipalAdd, AuditPrincipalDisable, AuditPrincipalEnable,
	AuditPrincipalSet, AuditKeyAdd, AuditKeyRemove, AuditMemberSet, AuditMemberRemove, AuditIdentityInvite, AuditIdentityRemove,
	AuditIdentityBind, AuditSignInGrant, AuditSignInEnd, AuditTrustAdd, AuditTrustSet, AuditTrustRemove,
	AuditCoordinatorGrant, AuditCoordinatorRevoke, AuditReadFailed,
}

// Events returns every event's name, in the order the guide lists them.
func Events() []Event { return slices.Clone(events) }

// IsEvent reports whether name is an event's.
func IsEvent(name string) bool { return slices.Contains(events, Event(name)) }

// auditPrefix opens the name of every event of the audit stream.
const auditPrefix = "audit."

// Audit returns the audit stream's event for op, an op of the control
// store's event log, and false for an op that changes nobody's access.
func Audit(op string) (Event, bool) {
	ev := Event(auditPrefix + op)
	if ev == AuditReadFailed || !slices.Contains(events, ev) {
		return "", false
	}
	return ev, true
}
