package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"sync"

	"github.com/ariesworx/aries/internal/logs"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
)

// aries-relay's metrics (docs/design/event-export.md §4.4). The relay is
// a binary of its own that reads ariesd's logs through its public API
// and takes its sink's POSTs; its instruments are here, apart from
// ariesd's, so that this package stays the only one that imports the
// SDK (decision 28). A Relay has a meter provider of its own, as a
// Sextant does, which holds none of ariesd's instruments.

// relayScope names the meter the relay's instruments belong to.
const relayScope = "github.com/ariesworx/aries/relay"

// relayService is the resource's service.name unless OTEL_SERVICE_NAME
// gives another.
const relayService = "aries-relay"

// The names of the relay's instruments.
const (
	RelayReadName          = "relay.events.read"
	RelayPublishedName     = "relay.events.published"
	RelayDroppedName       = "relay.events.dropped"
	RelayLagName           = "relay.log.lag"
	RelayCursorAheadName   = "relay.cursor.ahead"
	RelayEpochChangesName  = "relay.epoch.changes"
	RelayReadErrorsName    = "relay.read.errors"
	RelayPublishErrorsName = "relay.publish.errors"
)

// KeyRoute is the attribute of the route an event came by.
const KeyRoute = "route"

// The values of the relay's fixed attributes; any other is recorded as
// unknown.
var (
	relayRoutes  = []string{"log", "receiver"}
	relayReasons = []string{"refused", "invalid", "rate", "full", "error"}
	relayOps     = []string{"connect", "events", "watch"}
)

// DefaultRelayProjects caps the project attribute, as Sextant's.
const DefaultRelayProjects = 50

// RelayConfig configures a Relay. The zero value exports nothing.
type RelayConfig struct {
	// Version is the build's version, the resource's service.version.
	Version string
	// Getenv looks up the OTEL_* variables of metrics; nil reads none.
	Getenv func(string) string
	// Logger receives one line at the start saying what is exported, and
	// export failures, sampled. Nil discards.
	Logger *slog.Logger
	// Pull offers the instruments in Prometheus's text format.
	Pull bool
	// Projects caps how many distinct projects the project attribute
	// takes; one more is recorded as other. Zero takes the default.
	Projects int
}

// Relay records what aries-relay reads and delivers, and exports it. A
// nil *Relay is usable and does nothing, as is one [NewRelay] made with
// nothing to export to. It is safe for concurrent use.
type Relay struct {
	t  *Telemetry
	mp *sdkmetric.MeterProvider

	read, published, dropped, epochs, readErrs, pubErrs metric.Int64Counter

	projects projectSet

	mu    sync.Mutex
	lag   map[string]int64
	ahead map[string]bool
}

// NewRelay makes a Relay from cfg and the OTEL_* variables cfg.Getenv
// answers for, as [NewSextant] does. The caller calls Shutdown.
func NewRelay(ctx context.Context, cfg RelayConfig) (*Relay, error) {
	env, err := readEnv(cfg.Getenv)
	if err != nil {
		return nil, err
	}
	if !env.named {
		env.service = relayService
	}
	t := newTelemetry(Config{Logger: cfg.Logger}, env)
	r := &Relay{t: t, lag: map[string]int64{}, ahead: map[string]bool{}}
	r.projects.max = positiveOr(cfg.Projects, DefaultRelayProjects)
	if env.disabled {
		if env.endpoint != "" || cfg.Pull {
			t.log.Info("telemetry is off: OTEL_SDK_DISABLED is true", "event", logs.TelemetryOff)
		}
		return r, nil
	}
	mp, err := ownMeterProvider(ctx, t, env, cfg.Version, cfg.Pull, "aries-relay")
	if err != nil {
		return nil, err
	}
	if mp == nil {
		return r, nil
	}
	meter := mp.Meter(relayScope)
	var errs []error
	counter := func(name, desc string) metric.Int64Counter {
		c, err := meter.Int64Counter(name, metric.WithDescription(desc))
		errs = append(errs, err)
		return c
	}
	r.read = counter(RelayReadName, "Events the relay read from a project's log, by project.")
	r.published = counter(RelayPublishedName, "Events the relay's adapter took, by route: log or receiver.")
	r.dropped = counter(RelayDroppedName, "Events the relay's receiver did not take, by reason; a POST refused unread counts one.")
	r.epochs = counter(RelayEpochChangesName, "New epochs of a project's log, after a restore, by project.")
	r.readErrs = counter(RelayReadErrorsName, "The relay's failures to read a project's log, by project, op and code.")
	r.pubErrs = counter(RelayPublishErrorsName, "The relay's adapter's failures, by route.")
	_, err = meter.Int64ObservableGauge(RelayLagName, metric.WithDescription("How far a project's cursor is behind its log's head, in seq, as of the last read."),
		metric.WithInt64Callback(r.observeLag))
	errs = append(errs, err)
	_, err = meter.Int64ObservableGauge(RelayCursorAheadName,
		metric.WithDescription("1 while a project's reader refuses to move because the log's head is behind its cursor under the same epoch."),
		metric.WithInt64Callback(r.observeAhead))
	errs = append(errs, err)
	if err := errors.Join(errs...); err != nil {
		return nil, errors.Join(fmt.Errorf("telemetry: make the relay's instruments: %w", err), mp.Shutdown(context.WithoutCancel(ctx)))
	}
	r.mp = mp
	t.builtInstruments()
	setSDKLogging(t.errs)
	t.log.Info("telemetry on", "event", logs.TelemetryOn, "push", shown(env.endpoint), "push_interval", env.interval.String(),
		"push_headers", len(env.headers), "pull", cfg.Pull, "service", env.service)
	return r, nil
}

// ownMeterProvider is the meter provider of a binary of its own beside
// ariesd (Sextant, the relay): OTLP/HTTP push when env names an
// endpoint, and Prometheus's pull when pull is set. With neither it is
// nil. bin names the binary in a refusal's fix.
func ownMeterProvider(ctx context.Context, t *Telemetry, env envConfig, version string, pull bool, bin string) (*sdkmetric.MeterProvider, error) {
	var readers []sdkmetric.Reader
	if env.endpoint != "" {
		opts := []otlpmetrichttp.Option{
			otlpmetrichttp.WithEndpointURL(env.endpoint),
			otlpmetrichttp.WithTimeout(env.requestTimeout),
			// As ariesd's: the next export carries what a failed one did.
			otlpmetrichttp.WithRetry(otlpmetrichttp.RetryConfig{Enabled: false}),
		}
		if len(env.headers) > 0 {
			opts = append(opts, otlpmetrichttp.WithHeaders(env.headers))
		}
		exp, err := otlpmetrichttp.New(ctx, opts...)
		if err != nil {
			return nil, fmt.Errorf("telemetry: %s; fix: correct the OTEL_EXPORTER_OTLP_* variables in %s's environment, or unset %s to push nothing",
				t.errs.redact(err.Error()), bin, envEndpoint)
		}
		readers = append(readers, sdkmetric.NewPeriodicReader(&guarded{Exporter: exp, t: t},
			sdkmetric.WithInterval(env.interval), sdkmetric.WithTimeout(env.exportTimeout)))
	}
	if pull {
		p, reader, err := newPull(t.errs)
		if err != nil {
			return nil, err
		}
		t.pull = p
		readers = append(readers, reader)
	}
	if len(readers) == 0 {
		return nil, nil
	}
	opts := []sdkmetric.Option{sdkmetric.WithResource(resource.NewSchemaless(env.resource(version)...))}
	for _, rd := range readers {
		opts = append(opts, sdkmetric.WithReader(rd))
	}
	return sdkmetric.NewMeterProvider(opts...), nil
}

// Enabled reports whether r exports anything.
func (r *Relay) Enabled() bool { return r != nil && r.mp != nil }

// project is the value project takes as a label.
func (r *Relay) project(p string) string {
	if r.projects.admit(p) {
		return p
	}
	return Other
}

// fixed is v if it is in list, else unknown.
func fixed(v string, list []string) string {
	if slices.Contains(list, v) {
		return v
	}
	return Unknown
}

// Read counts n events read from project's log.
func (r *Relay) Read(project string, n int) {
	if !r.Enabled() || n <= 0 {
		return
	}
	r.read.Add(context.Background(), int64(n), metric.WithAttributes(attribute.String(KeyProject, r.project(project))))
}

// Published counts n events the adapter took by route.
func (r *Relay) Published(route string, n int) {
	if !r.Enabled() || n <= 0 {
		return
	}
	r.published.Add(context.Background(), int64(n), metric.WithAttributes(attribute.String(KeyRoute, fixed(route, relayRoutes))))
}

// Dropped counts n events the receiver did not take, by reason.
func (r *Relay) Dropped(reason string, n int) {
	if !r.Enabled() || n <= 0 {
		return
	}
	r.dropped.Add(context.Background(), int64(n), metric.WithAttributes(attribute.String(KeyReason, fixed(reason, relayReasons))))
}

// Lag records how far project's cursor is behind its head.
func (r *Relay) Lag(project string, n int64) {
	if !r.Enabled() {
		return
	}
	r.mu.Lock()
	r.lag[project] = n
	r.mu.Unlock()
}

// CursorAhead records whether project's reader refuses to move.
func (r *Relay) CursorAhead(project string, ahead bool) {
	if !r.Enabled() {
		return
	}
	r.mu.Lock()
	r.ahead[project] = ahead
	r.mu.Unlock()
}

// EpochChanged counts a new epoch of project's log.
func (r *Relay) EpochChanged(project string) {
	if !r.Enabled() {
		return
	}
	r.epochs.Add(context.Background(), 1, metric.WithAttributes(attribute.String(KeyProject, r.project(project))))
}

// ReadError counts a failure to read project at op, with code a
// protocol error code or other.
func (r *Relay) ReadError(project, op, code string) {
	if !r.Enabled() {
		return
	}
	if !slices.Contains(sextantCodes, code) {
		code = Other
	}
	r.readErrs.Add(context.Background(), 1, metric.WithAttributes(attribute.String(KeyProject, r.project(project)),
		attribute.String(KeyOp, fixed(op, relayOps)), attribute.String("code", code)))
}

// PublishError counts a failure of the adapter by route.
func (r *Relay) PublishError(route string) {
	if !r.Enabled() {
		return
	}
	r.pubErrs.Add(context.Background(), 1, metric.WithAttributes(attribute.String(KeyRoute, fixed(route, relayRoutes))))
}

// observeLag reports each project's last lag, summed by label.
func (r *Relay) observeLag(_ context.Context, o metric.Int64Observer) error {
	r.mu.Lock()
	sums := map[string]int64{}
	for p, n := range r.lag {
		sums[r.project(p)] += n
	}
	r.mu.Unlock()
	for p, n := range sums {
		o.Observe(n, metric.WithAttributes(attribute.String(KeyProject, p)))
	}
	return nil
}

// observeAhead reports 1 for a project that refuses to move, else 0.
func (r *Relay) observeAhead(_ context.Context, o metric.Int64Observer) error {
	r.mu.Lock()
	byLabel := map[string]int64{}
	for p, a := range r.ahead {
		l := r.project(p)
		if a {
			byLabel[l] = 1
		} else if _, ok := byLabel[l]; !ok {
			byLabel[l] = 0
		}
	}
	r.mu.Unlock()
	for p, n := range byLabel {
		o.Observe(n, metric.WithAttributes(attribute.String(KeyProject, p)))
	}
	return nil
}

// Serve answers on l as [Telemetry.Serve] does: /metrics, when r offers
// them, /healthz and /readyz.
func (r *Relay) Serve(ctx context.Context, l net.Listener, o ServeOptions) error {
	var t *Telemetry
	if r != nil {
		t = r.t
	}
	return t.Serve(ctx, l, o)
}

// Shutdown makes the last export and stops the exporters, giving up when
// ctx ends. Give it a deadline.
func (r *Relay) Shutdown(ctx context.Context) error {
	if !r.Enabled() {
		return nil
	}
	if err := r.mp.Shutdown(ctx); err != nil {
		return fmt.Errorf("telemetry: stop the exporters: %s", r.t.errs.redact(err.Error()))
	}
	return nil
}
