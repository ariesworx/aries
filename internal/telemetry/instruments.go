package telemetry

import (
	"slices"

	"github.com/ariesworx/aries/internal/eventbus/cesink"
	"github.com/ariesworx/aries/internal/proto"
)

// Instrument names one of ariesd's instruments (design §16.4).
// docs/server.md, Observability, lists them, and a test holds its table
// to [Instruments].
type Instrument int

// The instruments. Each takes the attribute values its doc comment
// lists, in that order, as the trailing arguments of [Telemetry.Record].
const (
	// RequestDuration is how long a request took, from its frame being
	// read to its answer being ready: op, result.
	RequestDuration Instrument = iota
	// ProjectRequests counts requests: project, result class.
	ProjectRequests
	// Connections is how many connections are past the handshake:
	// project.
	Connections
	// Handshakes counts handshakes: result.
	Handshakes
	// ConnectionsDropped counts connections the server closed: reason.
	ConnectionsDropped
	// LimitRefusals counts refusals at a limit: limit.
	LimitRefusals
	// StoreWriteDuration is how long a write that changed a row took,
	// from reaching the store to its commit: project.
	StoreWriteDuration
	// StoreWriteRetries counts attempts of a write lost to a concurrent
	// transaction and tried again: project.
	StoreWriteRetries
	// StoreCommitsUnresolved counts writes whose COMMIT got no answer and
	// whose outcome the store could not find in time: project. Every
	// instrument the store feeds may be short of the event log by what
	// such a write changed.
	StoreCommitsUnresolved
	// StoresOpen is how many project stores are open; it is watched
	// ([Telemetry.Watch]), not recorded.
	StoresOpen
	// StoreOpenDuration is how long opening a project's store took:
	// migrated.
	StoreOpenDuration
	// Claims counts changes of a claim: event, reason.
	Claims
	// Locks counts changes of a lock's holds and queue: event (design
	// §20.9). A lock's name is a person's text, and no attribute.
	Locks
	// LockWaitDuration is how long a place in a lock's queue waited
	// before its grant, on the store's clock.
	LockWaitDuration
	// Gates counts changes of a gate: kind, event (design §20.9). A
	// gate's title and its check's name are text, and no attribute.
	Gates
	// UsageTokens counts the tokens of usage records the store took:
	// project, kind (input, output, cache_write, cache_write_1h, cache_read) and model.
	// Only tokens: what they cost is computed on read, from prices that
	// change (`aries cost`). The model is the name of a model with a
	// price in the server's price table, so a client cannot mint
	// values: any other is [ModelOther] (design §16.4, rule 2). A
	// record counts once, when it is stored.
	UsageTokens
	// ControlWrites counts writes to the control store: op, result.
	ControlWrites
	// KeysFileWrites counts writes of the keys file: result.
	KeysFileWrites
	// KeysFileLastWrite is when the keys file last took its content, in
	// Unix seconds.
	KeysFileLastWrite
	// ReaperDuration is how long one tick of the reaper took.
	ReaperDuration
	// ReaperLastRun is when the reaper's last tick ended, in Unix
	// seconds.
	ReaperLastRun
	// ClockBehind is how far the server's clock is behind the history
	// its time is held against, in seconds; zero when it is not behind.
	ClockBehind
	// ClockSteps counts the steps of the server's clock the daemon
	// detected: direction.
	ClockSteps
	// Dropped counts telemetry that could not be exported: signal. For
	// SignalMetrics it counts exports that failed, whose totals the next
	// export carries; for SignalTraces it counts spans, which are lost;
	// for SignalLogs it counts log records, which the journal still has.
	Dropped
	// DBPoolConns is how many connections to Postgres the daemon's pool
	// holds, and DBPoolInUse how many of them a request is using; both
	// are watched ([Telemetry.Watch]).
	DBPoolConns
	DBPoolInUse
	// DBPoolWaits counts the times a request waited for a connection of
	// the pool because every one was in use; it is watched.
	DBPoolWaits
	// HTTPSConnections is how many TCP connections the HTTPS listener
	// holds: in their TLS handshake, plain requests and WebSockets.
	HTTPSConnections
	// HTTPSConnectionsRefused counts connections the HTTPS listener
	// closed unanswered: reason.
	HTTPSConnectionsRefused
	// HTTPSUpgrades counts requests to upgrade to a WebSocket: result,
	// reason.
	HTTPSUpgrades
	// HTTPSKeyProofs counts key proofs on a WebSocket: result.
	HTTPSKeyProofs
	// HTTPSTokens counts sign-ins' tokens presented to connect, with
	// their DPoP proofs: result.
	HTTPSTokens
	// HTTPSTLSFailures counts connections to the HTTPS listener closed
	// before their TLS handshake completed.
	HTTPSTLSFailures
	// HTTPSCertReloads counts reads of the TLS certificate's files after
	// they changed: result.
	HTTPSCertReloads
	// HTTPSTLSHandshakes counts TLS handshakes the HTTPS listener
	// completed: group, the key exchange negotiated.
	HTTPSTLSHandshakes
	// IssueCycleDuration is how long an issue took from its first start,
	// since it was last opened, to its close, on the store's clock,
	// recorded once at the close: project, type. A close of an issue never
	// started is not recorded. Its buckets are [CycleBuckets].
	IssueCycleDuration
	// Issues is how many issues each project has in each status: project,
	// status. It is watched ([Telemetry.WatchSeries]), one count of the
	// issues' statuses for each open project at each collection.
	Issues
	// IssuesClosed counts the closes that committed: project, type, reason
	// (CloseLanded, CloseForced or Other).
	IssuesClosed
	// IssuesReopened counts the reopens that committed: project, type,
	// reason (ReopenCheckFailed or Other).
	IssuesReopened
	// IssueQueueDuration is how long an issue waited for its first
	// start, from its creation, or its defer_until if later, on the
	// store's clock, recorded at that start: project, type. Its buckets
	// are [CycleBuckets].
	IssueQueueDuration
	// IssueLandingDuration is how long an issue waited from its last
	// handoff with state done to the close by its closing pass, on the
	// store's clock: project, type. Its buckets are [CycleBuckets].
	IssueLandingDuration
	// GateWaitDuration is how long a gate was open when it was passed or
	// waived, from its add or its last rearm, on the store's clock:
	// project, kind. Its buckets are [CycleBuckets].
	GateWaitDuration
	// ClaimsHeld is how many live claims (held and not expired) each
	// project has: project. It is watched ([Telemetry.WatchSeries]), one
	// indexed count for each open project at each collection. An issue
	// awaiting landing, in progress with no claim, is not counted.
	ClaimsHeld
	// IssuesReady is how many issues Ready would list in each project:
	// project. It is watched ([Telemetry.WatchSeries]), from a count the
	// server keeps for each open project for a bounded time.
	IssuesReady
	// EventsSent counts the events the sink delivered with a 2xx
	// (docs/design/event-export.md §3.7): kind.
	EventsSent
	// EventsDropped counts the events the sink dropped: kind, reason.
	EventsDropped
	// EventsPosts counts the sink's POSTs: result.
	EventsPosts
	// EventsPostDuration is how long one of the sink's POSTs took:
	// result.
	EventsPostDuration
	// EventsQueued is how many events wait in the sink's queue; it is
	// watched ([Telemetry.Watch]).
	EventsQueued

	numInstruments
)

// Kind is what an instrument measures.
type Kind string

// The kinds of instrument.
const (
	Counter       Kind = "counter"
	UpDownCounter Kind = "up-down counter"
	Histogram     Kind = "histogram"
	Gauge         Kind = "gauge"
)

// Attribute keys. No instrument has both Project and Op (design §16.4).
const (
	KeyOp          = "op"
	KeyResult      = "result"
	KeyResultClass = "result_class"
	KeyProject     = "project"
	KeyReason      = "reason"
	KeyLimit       = "limit"
	KeyMigrated    = "migrated"
	KeyEvent       = "event"
	KeySignal      = "signal"
	KeyDirection   = "direction"
	KeyKind        = "kind"
	KeyModel       = "model"
	KeyType        = "type"
	KeyStatus      = "status"
	KeyGroup       = "group"
)

// The key exchanges a TLS handshake negotiates (KeyGroup): the hybrids
// of ML-KEM with an elliptic curve, ML-KEM-1024 alone (which crypto:
// profile: cnsa2 allows, docs/design/pqc.md §5.0), then the classical
// curves, each named as in TLS's registry. Group maps crypto/tls's
// name to one.
const (
	GroupX25519MLKEM768     = "x25519mlkem768"
	GroupSecP256r1MLKEM768  = "secp256r1mlkem768"
	GroupSecP384r1MLKEM1024 = "secp384r1mlkem1024"
	GroupMLKEM1024          = "mlkem1024"
	GroupX25519             = "x25519"
	GroupSecP256r1          = "secp256r1"
	GroupSecP384r1          = "secp384r1"
	GroupSecP521r1          = "secp521r1"
)

// groups are KeyGroup's values, the post-quantum ones first.
var groups = []string{GroupX25519MLKEM768, GroupSecP256r1MLKEM768, GroupSecP384r1MLKEM1024, GroupMLKEM1024,
	GroupX25519, GroupSecP256r1, GroupSecP384r1, GroupSecP521r1}

// Group is the value of KeyGroup for a group as crypto/tls's CurveID
// names it (X25519MLKEM768, CurveP256), or Other for any other.
func Group(name string) string {
	switch name {
	case "X25519MLKEM768":
		return GroupX25519MLKEM768
	case "SecP256r1MLKEM768":
		return GroupSecP256r1MLKEM768
	case "SecP384r1MLKEM1024":
		return GroupSecP384r1MLKEM1024
	case "MLKEM1024":
		return GroupMLKEM1024
	case "X25519":
		return GroupX25519
	case "CurveP256":
		return GroupSecP256r1
	case "CurveP384":
		return GroupSecP384r1
	case "CurveP521":
		return GroupSecP521r1
	}
	return Other
}

// HybridGroup reports whether g, a value of KeyGroup, is post-quantum:
// a hybrid, or ML-KEM-1024 alone.
func HybridGroup(g string) bool {
	return g == GroupX25519MLKEM768 || g == GroupSecP256r1MLKEM768 || g == GroupSecP384r1MLKEM1024 || g == GroupMLKEM1024
}

// The issue types and statuses of the work instruments' attributes: the
// store's own, a closed list.
var (
	issueTypes    = []string{"bug", "feature", "task", "epic", "chore", "gate"}
	issueStatuses = []string{"open", "in_progress", "blocked", "deferred", "closed"}
)

// Attribute values that are not a protocol code or an op.
const (
	// Unknown stands for an op the server does not know.
	Unknown = "unknown"
	// Other stands for any other value that is not on its key's list,
	// and for a project past the cap on projects.
	Other = "other"

	// ResultOK is a request, handshake or write that succeeded.
	// ResultFailed is a handshake that ended without a protocol error to
	// name (a frame that could not be read, a welcome that could not be
	// written), and a write of the keys file that failed.
	ResultOK     = "ok"
	ResultFailed = "failed"

	// The result classes of ProjectRequests.
	ClassOK      = "ok"
	ClassRefused = "refused"
	ClassError   = "error"

	// Why the server closed a connection.
	DropMembership = "membership"
	DropDisabled   = "disabled"
	DropArchived   = "archived"
	DropKey        = "key"
	// DropExpired is a connection whose key reached its end.
	DropExpired = "expired"
	DropIdle    = "idle"
	DropLimit   = "limit"
	// DropAccess is a connection whose access ended while its handshake
	// ran.
	DropAccess = "access"
	// DropSignIn is a connection whose sign-in ended: at its end, by a
	// logout, or by an admin (transport.md §6.7).
	DropSignIn = "signin"

	// What happened to a claim.
	ClaimTake    = "take"
	ClaimRenew   = "renew"
	ClaimRelease = "release"
	ClaimExpire  = "expire"

	// What happened to a lock's holds and queue: the lock events, and a
	// renewal.
	LockAcquire = "acquire"
	LockWait    = "wait"
	LockGrant   = "grant"
	LockRenew   = "renew"
	LockRelease = "release"
	LockExpire  = "expire"
	LockLeave   = "leave"

	// The kinds of gate, and what happened to one: the gate events.
	GateHuman   = "human"
	GateCI      = "ci"
	GateAdded   = "added"
	GatePassed  = "passed"
	GateFailed  = "failed"
	GateWaived  = "waived"
	GateRearmed = "rearmed"

	// Why a claim was released, when the store's event gives a reason.
	// ReasonNone is every other change of a claim.
	ReasonNone       = "none"
	ReasonMembership = "membership"
	ReasonDisabled   = "disabled"
	ReasonArchived   = "archived"

	// Why an issue closed or reopened, as IssuesClosed and IssuesReopened
	// have it: a close by W1's closing pass, a close that overrode open
	// acceptance items or checks, and a reopen by a failed check. A free-text
	// reason is never an attribute: any other close or reopen is Other.
	CloseLanded       = "landed"
	CloseForced       = "forced"
	ReopenCheckFailed = "check_failed"

	// The kinds of token UsageTokens counts, and the model of any token
	// whose model has no price. ModelOther starts with a parenthesis, as
	// no model a harness reports can.
	TokenInput        = "input"
	TokenOutput       = "output"
	TokenCacheWrite   = "cache_write" // five minutes
	TokenCacheRead    = "cache_read"
	TokenCacheWrite1h = "cache_write_1h" //nolint:gosec // a kind of token, not a credential
	ModelOther        = "(other)"

	// Which way the clock stepped.
	StepForward  = "forward"
	StepBackward = "backward"

	// The signals exported.
	SignalMetrics = "metrics"
	SignalTraces  = "traces"
	SignalLogs    = "logs"

	// Why the HTTPS listener closed a connection unanswered: from an
	// address it does not trust behind a proxy, or past one of its
	// limits, which LimitRefusals names, or from a new address while the
	// buckets of new connections hold as many addresses as they may.
	ListenerUntrusted = "untrusted"
	ListenerLimit     = "limit"
	ListenerAddrsFull = "addrs_full"

	// How an upgrade to a WebSocket ended: ResultOK with ReasonNone, or
	// UpgradeRefused with why: a browser's Origin, an address past its
	// refused key proofs, or a request that is no WebSocket upgrade.
	UpgradeRefused      = "refused"
	UpgradeOrigin       = "origin"
	UpgradeAuthFailures = "auth_failures"
	UpgradeBadRequest   = "bad_request"
	// UpgradeToken is an upgrade refused for its sign-in's token, which
	// HTTPSTokens counts by why.
	UpgradeToken = "token"

	// How a key proof was refused: no key proof at all, one for another
	// server's URL, no key the server knows, a key of the server's past
	// its end, a signature that does not verify, and a key proved whose
	// principal is disabled. A proof the client left, or did not finish
	// within upgrade_timeout, is ResultFailed.
	ProofInvalid    = "invalid"
	ProofURL        = "url"
	ProofUnknownKey = "unknown_key"
	ProofKeyEnded   = "key_ended"
	ProofBadProof   = "bad_proof"
	ProofDisabled   = "disabled"
	// ProofKeyType is a key of the server's, proved, of a type it does
	// not take (keys: accept:, or a security key past its end).
	ProofKeyType = "key_type"

	// How a sign-in's token presented to connect was refused: by
	// another scheme than DPoP, missing, unknown to the server, its
	// sign-in ended, bound to no key, or by a server with no login:;
	// and its DPoP proof missing, malformed, not signed by its key, for
	// another request or token, out of time, replayed, past the proofs
	// remembered, or signed by another key than the token's.
	TokenScheme   = "token_scheme"
	TokenMissing  = "token_missing"
	TokenUnknown  = "token_unknown"
	TokenEnded    = "token_ended"
	TokenBearer   = "token_bearer"
	TokenNoLogin  = "token_no_login"
	DPoPMissing   = "dpop_missing"
	DPoPMalformed = "dpop_malformed"
	DPoPSignature = "dpop_signature"
	DPoPRequest   = "dpop_request"
	DPoPToken     = "dpop_token"
	DPoPTime      = "dpop_time"
	DPoPReplayed  = "dpop_replayed"
	DPoPBusy      = "dpop_busy"
	DPoPKey       = "dpop_key"
	// DPoPAlg is a proof signed ES256, refused unless crypto:
	// legacy_signing: allow is set (docs/design/pqc.md §5.4, P3 R2).
	DPoPAlg = "dpop_alg"
)

// The limits a refusal is counted under, by the name of the setting in
// ariesd's config (under limits:, but for LimitTelemetryRequests), apart
// from LimitSockets, which is twice conns_per_server.
const (
	LimitConns             = "conns_per_server"
	LimitConnsPerPrincipal = "conns_per_principal"
	// LimitHandshakes is the cap on one principal's connections that
	// have not yet said hello.
	LimitHandshakes = "handshakes_per_principal"
	// LimitSockets is the cap on sockets still in their handshake.
	LimitSockets               = "handshake_sockets"
	LimitWriteRate             = "writes_per_second"
	LimitControlWriteRate      = "control_writes_per_second"
	LimitOpenStores            = "open_stores_per_server"
	LimitTelemetryRequests     = "telemetry.max_requests"
	LimitProjects              = "projects_per_server"
	LimitPrincipals            = "principals_per_server"
	LimitKeys                  = "keys_per_principal"
	LimitMembers               = "members_per_project"
	LimitIdentities            = "identities_per_principal"
	LimitInvites               = "invites_per_server"
	LimitPrices                = "prices_per_project"
	LimitPlans                 = "plans_per_project"
	LimitHoursPerDay           = "hours_per_day"
	LimitUsagePerDay           = "usage_per_day"
	LimitLocks                 = "locks_per_project"
	LimitLockWaiters           = "waiters_per_lock"
	LimitLockWaits             = "lock_waits_per_principal"
	LimitHTTPSConns            = "https_conns_per_server"
	LimitHTTPSConnsPerAddr     = "https_conns_per_addr"
	LimitAuthFailures          = "auth_failures_per_minute"
	LimitHTTPSNewConns         = "https_new_conns_per_minute"
	LimitGrants                = "grants_per_principal"
	LimitSignInsPending        = "signins_pending_per_server"
	LimitSignInsPendingPerAddr = "signins_pending_per_addr"
	LimitDPoPProofs            = "dpop_proofs_per_server"
	// The service principals' (slice N5).
	LimitTrustRules             = "trust_rules_per_server"
	LimitTrustRulesPerPrincipal = "trust_rules_per_principal"
	LimitGrantsPerTrustRule     = "grants_per_trust_rule"
	LimitWorkloadTokens         = "workload_tokens_per_server"
)

// Buckets are the upper bounds, in seconds, of every histogram's
// buckets: 5 ms to 10 s.
var Buckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// CycleBuckets are the upper bounds, in seconds, of IssueCycleDuration's
// buckets, which run to days: 1 minute, 5 minutes, 15 minutes, 30
// minutes, then 1, 2, 4, 8 and 12 hours, then 1, 2, 4, 7 and 14 days.
var CycleBuckets = []float64{60, 300, 900, 1800, 3600, 7200, 14400, 28800, 43200, 86400, 172800, 345600, 604800, 1209600}

// results are the values of KeyResult: ok, failed, and each protocol
// error code.
var results = []string{ResultOK, ResultFailed,
	string(proto.CodeNotFound), string(proto.CodeConflict), string(proto.CodeExists), string(proto.CodeCycle),
	string(proto.CodeInvalid), string(proto.CodeAcceptance), string(proto.CodeForbidden), string(proto.CodeUnavailable),
	string(proto.CodeVersion), string(proto.CodeAuth), string(proto.CodeBusy), string(proto.CodeStale)}

// limits are the values of KeyLimit.
var limits = []string{LimitConns, LimitConnsPerPrincipal, LimitHandshakes, LimitSockets, LimitWriteRate, LimitControlWriteRate,
	LimitOpenStores, LimitTelemetryRequests, LimitProjects, LimitPrincipals, LimitKeys, LimitMembers, LimitIdentities, LimitInvites,
	LimitPrices, LimitPlans, LimitHoursPerDay, LimitUsagePerDay, LimitLocks, LimitLockWaiters, LimitLockWaits,
	LimitHTTPSConns, LimitHTTPSConnsPerAddr, LimitAuthFailures, LimitHTTPSNewConns,
	LimitGrants, LimitSignInsPending, LimitSignInsPendingPerAddr, LimitDPoPProofs,
	LimitTrustRules, LimitTrustRulesPerPrincipal, LimitGrantsPerTrustRule, LimitWorkloadTokens}

// attr is one attribute of an instrument: its key and the values it may
// take. A value not among them is recorded as fallback. The values of
// ops come from Config.Ops, and a project's from the bounded set the
// Telemetry keeps (projects); both have a nil list here.
type attr struct {
	key      string
	values   []string
	fallback string
}

var (
	attrOp       = attr{key: KeyOp, fallback: Unknown}
	attrProject  = attr{key: KeyProject, fallback: Other}
	attrResult   = attr{key: KeyResult, values: results, fallback: Other}
	attrClass    = attr{key: KeyResultClass, values: []string{ClassOK, ClassRefused, ClassError}, fallback: Other}
	attrDrop     = attr{key: KeyReason, values: []string{DropMembership, DropDisabled, DropArchived, DropKey, DropExpired, DropIdle, DropLimit, DropAccess, DropSignIn}, fallback: Other}
	attrLimit    = attr{key: KeyLimit, values: limits, fallback: Other}
	attrMigrated = attr{key: KeyMigrated, values: []string{"true", "false"}, fallback: Other}
	attrEvent    = attr{key: KeyEvent, values: []string{ClaimTake, ClaimRenew, ClaimRelease, ClaimExpire}, fallback: Other}
	attrLockEvt  = attr{key: KeyEvent, values: []string{LockAcquire, LockWait, LockGrant, LockRenew, LockRelease, LockExpire, LockLeave}, fallback: Other}
	attrGateKind = attr{key: KeyKind, values: []string{GateHuman, GateCI}, fallback: Other}
	attrGateEvt  = attr{key: KeyEvent, values: []string{GateAdded, GatePassed, GateFailed, GateWaived, GateRearmed}, fallback: Other}
	attrTokenKnd = attr{key: KeyKind, values: []string{TokenInput, TokenOutput, TokenCacheWrite, TokenCacheRead, TokenCacheWrite1h}, fallback: Other}
	attrModel    = attr{key: KeyModel, fallback: ModelOther}
	attrClosed   = attr{key: KeyReason, values: []string{CloseLanded, CloseForced}, fallback: Other}
	attrReopened = attr{key: KeyReason, values: []string{ReopenCheckFailed}, fallback: Other}
	attrType     = attr{key: KeyType, values: issueTypes, fallback: Other}
	attrStatus   = attr{key: KeyStatus, values: issueStatuses, fallback: Other}
	attrWhy      = attr{key: KeyReason, values: []string{ReasonNone, ReasonMembership, ReasonDisabled, ReasonArchived}, fallback: Other}
	attrWrote    = attr{key: KeyResult, values: []string{ResultOK, ResultFailed}, fallback: Other}
	attrSignal   = attr{key: KeySignal, values: []string{SignalMetrics, SignalTraces, SignalLogs}, fallback: Other}
	attrStep     = attr{key: KeyDirection, values: []string{StepForward, StepBackward}, fallback: Other}
	attrListener = attr{key: KeyReason, values: []string{ListenerUntrusted, ListenerLimit, ListenerAddrsFull}, fallback: Other}
	attrGroup    = attr{key: KeyGroup, values: groups, fallback: Other}
	attrUpgraded = attr{key: KeyResult, values: []string{ResultOK, UpgradeRefused}, fallback: Other}
	attrUpgrade  = attr{key: KeyReason, values: []string{ReasonNone, UpgradeOrigin, UpgradeAuthFailures, UpgradeBadRequest, UpgradeToken}, fallback: Other}
	attrProof    = attr{key: KeyResult, values: []string{ResultOK, ResultFailed, ProofInvalid, ProofURL, ProofUnknownKey, ProofKeyEnded, ProofBadProof, ProofDisabled, ProofKeyType}, fallback: Other}
	attrToken    = attr{key: KeyResult, values: []string{ResultOK, TokenScheme, TokenMissing, TokenUnknown, TokenEnded, TokenBearer, TokenNoLogin,
		DPoPMissing, DPoPMalformed, DPoPSignature, DPoPRequest, DPoPToken, DPoPTime, DPoPReplayed, DPoPBusy, DPoPKey, DPoPAlg}, fallback: Other}
	// The event sink's: the class of an event, why it was dropped, and
	// how a POST ended, each the sink's own fixed list.
	attrEvKind = attr{key: KeyKind, values: cesink.Classes(), fallback: Other}
	attrEvDrop = attr{key: KeyReason, values: cesink.Reasons(), fallback: Other}
	attrEvPost = attr{key: KeyResult, values: cesink.PostResults(), fallback: Other}
)

// spec declares one instrument.
type spec struct {
	name, unit, desc string
	kind             Kind
	attrs            []attr
	// watched marks a gauge read by a callback (Telemetry.Watch) rather
	// than recorded.
	watched bool
}

// specs declares every instrument. The names, kinds and attributes are
// design §16.4's, as built: docs/server.md lists where they differ.
var specs = [numInstruments]spec{
	RequestDuration:        {name: "aries.request.duration", unit: "s", kind: Histogram, attrs: []attr{attrOp, attrResult}, desc: "Time to answer a request."},
	ProjectRequests:        {name: "aries.project.requests", kind: Counter, attrs: []attr{attrProject, attrClass}, desc: "Requests answered, by project."},
	Connections:            {name: "aries.connections", kind: UpDownCounter, attrs: []attr{attrProject}, desc: "Connections past the handshake."},
	Handshakes:             {name: "aries.handshakes", kind: Counter, attrs: []attr{attrResult}, desc: "Handshakes, by how they ended."},
	ConnectionsDropped:     {name: "aries.connections.dropped", kind: Counter, attrs: []attr{attrDrop}, desc: "Connections the server closed."},
	LimitRefusals:          {name: "aries.limit.refusals", kind: Counter, attrs: []attr{attrLimit}, desc: "Refusals at a limit."},
	StoreWriteDuration:     {name: "aries.store.write.duration", unit: "s", kind: Histogram, attrs: []attr{attrProject}, desc: "Time for a write to commit, with the wait for the writer and any retry."},
	StoreWriteRetries:      {name: "aries.store.write.retries", kind: Counter, attrs: []attr{attrProject}, desc: "Write attempts lost to a concurrent transaction and retried."},
	StoreCommitsUnresolved: {name: "aries.store.commits.unresolved", kind: Counter, attrs: []attr{attrProject}, desc: "Writes whose commit got no answer and whose outcome was not found in time."},
	StoresOpen:             {name: "aries.stores.open", kind: Gauge, watched: true, desc: "Project stores open."},
	StoreOpenDuration:      {name: "aries.store.open.duration", unit: "s", kind: Histogram, attrs: []attr{attrMigrated}, desc: "Time to open a project's store."},
	Claims:                 {name: "aries.claims", kind: Counter, attrs: []attr{attrEvent, attrWhy}, desc: "Changes of a claim."},
	Locks:                  {name: "aries.locks", kind: Counter, attrs: []attr{attrLockEvt}, desc: "Changes of a lock's holds and queue."},
	LockWaitDuration:       {name: "aries.lock.wait.duration", unit: "s", kind: Histogram, desc: "Time a place in a lock's queue waited for its grant."},
	Gates:                  {name: "aries.gates", kind: Counter, attrs: []attr{attrGateKind, attrGateEvt}, desc: "Changes of a gate: added, passed, failed, waived and rearmed."},
	UsageTokens:            {name: "aries.usage.tokens", kind: Counter, attrs: []attr{attrProject, attrTokenKnd, attrModel}, desc: "Tokens of the usage records stored, by kind and model; a model without a price is (other)."},
	ControlWrites:          {name: "aries.control.writes", kind: Counter, attrs: []attr{attrOp, attrResult}, desc: "Writes to the control store."},
	KeysFileWrites:         {name: "aries.keys_file.writes", kind: Counter, attrs: []attr{attrWrote}, desc: "Writes of the keys file."},
	KeysFileLastWrite:      {name: "aries.keys_file.last_write.time", unit: "s", kind: Gauge, desc: "When the keys file last took its content, in Unix seconds."},
	ReaperDuration:         {name: "aries.reaper.duration", unit: "s", kind: Histogram, desc: "Time for one tick of the reaper."},
	ReaperLastRun:          {name: "aries.reaper.last_run.time", unit: "s", kind: Gauge, desc: "When the reaper's last tick ended, in Unix seconds."},
	ClockBehind:            {name: "aries.clock.behind", unit: "s", kind: Gauge, desc: "How far the server's clock is behind its own history; zero when it is not."},
	ClockSteps:             {name: "aries.clock.steps", kind: Counter, attrs: []attr{attrStep}, desc: "Steps of the server's clock detected."},
	Dropped:                {name: "aries.telemetry.dropped", kind: Counter, attrs: []attr{attrSignal}, desc: "Telemetry that could not be exported: failed exports of metrics, and spans and log records lost."},
	DBPoolConns:            {name: "aries.db.pool.conns", kind: Gauge, watched: true, desc: "Connections to Postgres the daemon's pool holds."},
	DBPoolInUse:            {name: "aries.db.pool.in_use", kind: Gauge, watched: true, desc: "Connections of the pool a request is using."},
	DBPoolWaits:            {name: "aries.db.pool.waits", kind: Counter, watched: true, desc: "Times a request waited for a connection of the pool, every one being in use."},

	HTTPSConnections:        {name: "aries.https.connections", kind: UpDownCounter, desc: "TCP connections the HTTPS listener holds."},
	HTTPSConnectionsRefused: {name: "aries.https.connections.refused", kind: Counter, attrs: []attr{attrListener}, desc: "Connections the HTTPS listener closed unanswered."},
	HTTPSUpgrades:           {name: "aries.https.upgrades", kind: Counter, attrs: []attr{attrUpgraded, attrUpgrade}, desc: "Requests to upgrade to a WebSocket, by how they ended."},
	HTTPSKeyProofs:          {name: "aries.https.key_proofs", kind: Counter, attrs: []attr{attrProof}, desc: "Key proofs on a WebSocket, by how they ended."},
	HTTPSTokens:             {name: "aries.https.tokens", kind: Counter, attrs: []attr{attrToken}, desc: "Sign-ins' tokens presented to connect, by how their check ended."},
	HTTPSTLSFailures:        {name: "aries.https.tls_handshakes.failed", kind: Counter, desc: "Connections to the HTTPS listener closed before their TLS handshake completed."},
	HTTPSCertReloads:        {name: "aries.https.cert.reloads", kind: Counter, attrs: []attr{attrWrote}, desc: "Reads of the TLS certificate's files after they changed."},
	HTTPSTLSHandshakes:      {name: "aries.https.tls_handshakes.completed", kind: Counter, attrs: []attr{attrGroup}, desc: "TLS handshakes of the HTTPS listener that reached verification, by the key exchange negotiated."},

	IssueCycleDuration: {name: "aries.issue.cycle.duration", unit: "s", kind: Histogram, attrs: []attr{attrProject, attrType}, desc: "Time from an issue's first start since it was last opened to its close; an issue closed unstarted has none."},
	Issues:             {name: "aries.issues", kind: Gauge, watched: true, attrs: []attr{attrProject, attrStatus}, desc: "Issues by project and status, counted at each collection from the open projects."},
	IssuesClosed:       {name: "aries.issues.closed", kind: Counter, attrs: []attr{attrProject, attrType, attrClosed}, desc: "Issues closed, by type and reason: landed, forced or other."},
	IssuesReopened:     {name: "aries.issues.reopened", kind: Counter, attrs: []attr{attrProject, attrType, attrReopened}, desc: "Issues reopened, by type and reason: check_failed or other."},

	IssueQueueDuration:   {name: "aries.issue.queue.duration", unit: "s", kind: Histogram, attrs: []attr{attrProject, attrType}, desc: "Time from an issue's creation, or its defer_until if later, to its first start."},
	IssueLandingDuration: {name: "aries.issue.landing.duration", unit: "s", kind: Histogram, attrs: []attr{attrProject, attrType}, desc: "Time from an issue's last handoff with state done to its close by the closing pass."},
	GateWaitDuration:     {name: "aries.gate.wait.duration", unit: "s", kind: Histogram, attrs: []attr{attrProject, attrGateKind}, desc: "Time a gate was open, from its add or last rearm to its pass or waiver."},
	ClaimsHeld:           {name: "aries.claims.held", kind: Gauge, watched: true, attrs: []attr{attrProject}, desc: "Live claims (held, not expired) by project, counted at each collection from the open projects."},
	IssuesReady:          {name: "aries.issues.ready", kind: Gauge, watched: true, attrs: []attr{attrProject}, desc: "Ready issues by project, from a count of each open project kept for at most a minute."},

	EventsSent:         {name: "aries.events.sent", kind: Counter, attrs: []attr{attrEvKind}, desc: "Events the event sink delivered with a 2xx."},
	EventsDropped:      {name: "aries.events.dropped", kind: Counter, attrs: []attr{attrEvKind, attrEvDrop}, desc: "Events the event sink dropped: queue full, past the rate, refused, failed, or left at the drain's end."},
	EventsPosts:        {name: "aries.events.posts", kind: Counter, attrs: []attr{attrEvPost}, desc: "POSTs of the event sink, by how they ended."},
	EventsPostDuration: {name: "aries.events.post.duration", unit: "s", kind: Histogram, attrs: []attr{attrEvPost}, desc: "Time for one POST of the event sink."},
	EventsQueued:       {name: "aries.events.queued", kind: Gauge, watched: true, desc: "Events waiting in the event sink's queue."},
}

// Description is one instrument as the documentation and the tests list
// it.
type Description struct {
	// Name is the instrument's OpenTelemetry name, and Prometheus the
	// name its series have on the /metrics endpoint: a histogram's with
	// _bucket, _sum and _count after it.
	Name, Prometheus string
	Kind             Kind
	// Unit is "s" for seconds, or empty for a count.
	Unit string
	// Keys are the instrument's attribute keys, with per_project on.
	Keys []string
}

// Instruments describes every instrument, in the order of the constants.
func Instruments() []Description {
	out := make([]Description, 0, numInstruments)
	for _, sp := range specs {
		d := Description{Name: sp.name, Prometheus: prometheusName(sp), Kind: sp.kind, Unit: sp.unit}
		for _, a := range sp.attrs {
			d.Keys = append(d.Keys, a.key)
		}
		out = append(out, d)
	}
	return out
}

// prometheusName is the name the SDK's Prometheus exporter gives sp:
// dots become underscores, a unit of seconds adds _seconds, and a
// counter adds _total. TestPrometheusNames holds it to what the exporter
// writes.
func prometheusName(sp spec) string {
	b := []byte(sp.name)
	for i, c := range b {
		if c == '.' {
			b[i] = '_'
		}
	}
	name := string(b)
	if sp.unit == "s" {
		name += "_seconds"
	}
	if sp.kind == Counter {
		name += "_total"
	}
	return name
}

// allowed reports whether v is one of a's listed values.
func (a attr) allowed(v string) bool { return slices.Contains(a.values, v) }
