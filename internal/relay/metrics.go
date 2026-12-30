package relay

// Metrics is what the relay counts: *telemetry.Relay is one. Every
// value it is given is from a fixed list, or a project of the config.
type Metrics interface {
	// Read counts n events read from project's log.
	Read(project string, n int)
	// Published counts n events the adapter took by route, RouteLog or
	// RouteReceiver.
	Published(route string, n int)
	// Dropped counts n events the receiver did not take, by reason.
	Dropped(reason string, n int)
	// Lag is how far project's cursor is behind its log's head, in seq.
	Lag(project string, n int64)
	// CursorAhead says whether project's reader refuses to move because
	// the log's head is behind its cursor.
	CursorAhead(project string, ahead bool)
	// EpochChanged counts a new epoch of project's log.
	EpochChanged(project string)
	// ReadError counts a failure to read project at op (OpConnect,
	// OpEvents or OpWatch), with the protocol's code or other.
	ReadError(project, op, code string)
	// PublishError counts a failure of the adapter by route.
	PublishError(route string)
}

// The routes an event came by.
const (
	RouteLog      = "log"
	RouteReceiver = "receiver"
)

// The ops a read fails at.
const (
	OpConnect = "connect"
	OpEvents  = "events"
	OpWatch   = "watch"
)

// The reasons the receiver drops events: the batch was refused for its
// credential, its shape or its size (refused, invalid), the rate or the
// buffer was full (rate, full), or the adapter failed (error).
const (
	DropRefused = "refused"
	DropInvalid = "invalid"
	DropRate    = "rate"
	DropFull    = "full"
	DropError   = "error"
)

// nopMetrics counts nothing.
type nopMetrics struct{}

func (nopMetrics) Read(string, int)                 {}
func (nopMetrics) Published(string, int)            {}
func (nopMetrics) Dropped(string, int)              {}
func (nopMetrics) Lag(string, int64)                {}
func (nopMetrics) CursorAhead(string, bool)         {}
func (nopMetrics) EpochChanged(string)              {}
func (nopMetrics) ReadError(string, string, string) {}
func (nopMetrics) PublishError(string)              {}
