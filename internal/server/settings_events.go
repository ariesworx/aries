package server

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/eventbus/cesink"
	"github.com/ariesworx/aries/internal/proto"
)

// EventsSettings are the events: settings of ariesd's config: the event
// sink (docs/design/event-export.md §3.3). An empty URL, the default,
// leaves it off. The credential is a file's path, never inline.
type EventsSettings struct {
	// URL is where the sink POSTs: https://, or http:// to a literal
	// loopback IP.
	URL string `yaml:"url"`
	// Source is the CloudEvents source. Default cesink.DefaultSource.
	Source string `yaml:"source"`
	// Mode is cesink.ModeBatched, the default, or cesink.ModeStructured.
	Mode string `yaml:"mode"`
	// Header names the header that carries the credential, and
	// HeaderFile the 0600 file, by absolute path, that holds its value.
	// They go together or not at all.
	Header     string `yaml:"header"`
	HeaderFile string `yaml:"header_file"`
	// CAFile is a CA bundle added to the system's roots, by absolute
	// path.
	CAFile string `yaml:"ca_file"`
	// Kinds are the classes sent; nil, the default, is all of them.
	Kinds []string `yaml:"kinds"`
	// The caps (rule 18): the queue in events, a POST's events and
	// bytes, and the events a second the sink takes.
	Buffer      int `yaml:"buffer"`
	BatchEvents int `yaml:"batch_events"`
	BatchBytes  int `yaml:"batch_bytes"`
	Rate        int `yaml:"rate"`
	// FlushInterval is how long a part batch waits; Timeout one batch's
	// delivery, every retry included; DrainTimeout how long Close sends
	// what is queued. Each is more than zero and has a ceiling; nil, left
	// out, takes the default, and resolveEvents leaves none nil.
	FlushInterval *Duration `yaml:"flush_interval"`
	Timeout       *Duration `yaml:"timeout"`
	DrainTimeout  *Duration `yaml:"drain_timeout"`
	// Retries of one POST. Nil is cesink.DefaultRetries; 0 is none.
	Retries *int `yaml:"retries"`
	// KeyExchange is pqtls.Hybrid, the default, or pqtls.Any, the
	// opt-out until a release by pqtls.Removal removes it, for the
	// sink's TLS (docs/design/pqc.md §5.3), under crypto:
	// profile:, which Profile is copied from.
	KeyExchange string `yaml:"key_exchange"`
	Profile     string `yaml:"-"`
}

// Flush is FlushInterval, or its default when unset. PostTimeout and
// Drain are the same of Timeout and DrainTimeout.
func (e EventsSettings) Flush() time.Duration {
	return orDuration(e.FlushInterval, cesink.DefaultFlushInterval)
}

// PostTimeout is Timeout, or its default; see Flush.
func (e EventsSettings) PostTimeout() time.Duration {
	return orDuration(e.Timeout, cesink.DefaultTimeout)
}

// Drain is DrainTimeout, or its default; see Flush.
func (e EventsSettings) Drain() time.Duration {
	return orDuration(e.DrainTimeout, cesink.DefaultDrainTimeout)
}

func orDuration(d *Duration, def time.Duration) time.Duration {
	if d == nil {
		return def
	}
	return time.Duration(*d)
}

// RetriesOrDefault is Retries, or cesink.DefaultRetries when unset.
func (e EventsSettings) RetriesOrDefault() int {
	if e.Retries == nil {
		return cesink.DefaultRetries
	}
	return *e.Retries
}

// The environment variables that override events: (docs/server.md,
// Event export). Kinds takes a comma-separated list.
const (
	EnvEventsURL        = "ARIESD_EVENTS_URL"
	EnvEventsSource     = "ARIESD_EVENTS_SOURCE"
	EnvEventsMode       = "ARIESD_EVENTS_MODE"
	EnvEventsHeader     = "ARIESD_EVENTS_HEADER"
	EnvEventsHeaderFile = "ARIESD_EVENTS_HEADER_FILE"
	EnvEventsCAFile     = "ARIESD_EVENTS_CA_FILE"
	EnvEventsKinds      = "ARIESD_EVENTS_KINDS"
	EnvEventsBuffer     = "ARIESD_EVENTS_BUFFER"
	EnvEventsBatchEvts  = "ARIESD_EVENTS_BATCH_EVENTS"
	EnvEventsBatchBytes = "ARIESD_EVENTS_BATCH_BYTES"
	EnvEventsFlush      = "ARIESD_EVENTS_FLUSH_INTERVAL"
	EnvEventsRate       = "ARIESD_EVENTS_RATE"
	EnvEventsTimeout    = "ARIESD_EVENTS_TIMEOUT"
	EnvEventsRetries    = "ARIESD_EVENTS_RETRIES"
	EnvEventsDrain      = "ARIESD_EVENTS_DRAIN_TIMEOUT"
)

// resolveEvents applies the environment's overrides to e and then the
// defaults, and refuses, each with a fix: a URL the sink will not POST
// to, a file given with no URL, a source that is no URI-reference, a
// mode or kind it does not know, a header name it refuses, a header
// without its file or the other way round, a path that is not absolute,
// a cap out of its range and a duration that is zero or past its
// ceiling. All but the URL's own checks run with no URL too. The files
// themselves are read when the sink opens, at start.
func resolveEvents(e EventsSettings, getenv func(string) string) (EventsSettings, error) {
	for _, o := range []struct {
		dst *string
		env string
	}{
		{&e.URL, EnvEventsURL}, {&e.Source, EnvEventsSource}, {&e.Mode, EnvEventsMode}, {&e.Header, EnvEventsHeader},
		{&e.HeaderFile, EnvEventsHeaderFile}, {&e.CAFile, EnvEventsCAFile},
	} {
		if v := getenv(o.env); v != "" {
			*o.dst = v
		}
	}
	if v := getenv(EnvEventsKinds); v != "" {
		e.Kinds = nil
		for k := range strings.SplitSeq(v, ",") {
			if k = strings.TrimSpace(k); k != "" {
				e.Kinds = append(e.Kinds, k)
			}
		}
	}
	for _, o := range []struct {
		dst      *int
		env, key string
	}{
		{&e.Buffer, EnvEventsBuffer, "buffer"}, {&e.BatchEvents, EnvEventsBatchEvts, "batch_events"},
		{&e.BatchBytes, EnvEventsBatchBytes, "batch_bytes"}, {&e.Rate, EnvEventsRate, "rate"},
	} {
		if v := getenv(o.env); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return e, fmt.Errorf("events: %s: %s is not a whole number; fix: set it to one, or unset it", o.key, o.env)
			}
			*o.dst = n
		}
	}
	if v := getenv(EnvEventsRetries); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return e, fmt.Errorf("events: retries: %s is not a whole number; fix: set it to one from 0 to %d, or unset it", EnvEventsRetries, cesink.MaxRetries)
		}
		e.Retries = &n
	}
	for _, o := range []struct {
		dst      **Duration
		env, key string
	}{
		{&e.FlushInterval, EnvEventsFlush, "flush_interval"}, {&e.Timeout, EnvEventsTimeout, "timeout"},
		{&e.DrainTimeout, EnvEventsDrain, "drain_timeout"},
	} {
		if v := getenv(o.env); v != "" {
			d, err := proto.ParseDuration(v)
			if err != nil {
				return e, fmt.Errorf("events: %s: %s is not a duration; fix: set it to one such as 5s, or unset it", o.key, o.env)
			}
			dd := Duration(d)
			*o.dst = &dd
		}
	}

	// Everything but the URL and its files is checked whether or not the
	// URL is set, so that a value out of range waits for no one to turn
	// the sink on.
	if e.URL == "" && (e.Header != "" || e.HeaderFile != "" || e.CAFile != "") {
		return e, fmt.Errorf("events: header, header_file or ca_file is set and url is not; fix: set events: url: (or %s), or remove them", EnvEventsURL)
	}
	if e.URL != "" {
		if err := cesink.CheckURL(e.URL); err != nil {
			return e, err
		}
	}
	if e.Source == "" {
		e.Source = cesink.DefaultSource
	}
	if err := cesink.CheckSource(e.Source); err != nil {
		return e, err
	}
	if e.Mode == "" {
		e.Mode = cesink.ModeBatched
	}
	if e.Mode != cesink.ModeBatched && e.Mode != cesink.ModeStructured {
		return e, fmt.Errorf("events: mode is not %s or %s; fix: set it to one of them, or leave it out for %s",
			cesink.ModeBatched, cesink.ModeStructured, cesink.ModeBatched)
	}
	if e.Kinds == nil {
		e.Kinds = cesink.Classes()
	}
	if len(e.Kinds) == 0 {
		return e, fmt.Errorf("events: kinds is empty; fix: list any of %s, or leave it out for all of them", strings.Join(cesink.Classes(), ", "))
	}
	for _, k := range e.Kinds {
		if !slices.Contains(cesink.Classes(), k) {
			return e, fmt.Errorf("events: kinds names %q, which is not a kind of event; fix: list any of %s", k, strings.Join(cesink.Classes(), ", "))
		}
	}
	if (e.Header == "") != (e.HeaderFile == "") {
		return e, fmt.Errorf("events: header and header_file go together; fix: set both, or neither")
	}
	if e.Header != "" {
		if err := cesink.CheckHeaderName(e.Header); err != nil {
			return e, err
		}
	}
	for _, f := range []struct{ key, path string }{{"header_file", e.HeaderFile}, {"ca_file", e.CAFile}} {
		if f.path != "" && !filepath.IsAbs(f.path) {
			return e, fmt.Errorf("events: %s is not an absolute path; fix: give the file's absolute path, such as /etc/aries/events/%s",
				f.key, strings.TrimSuffix(f.key, "_file"))
		}
	}
	for _, c := range []struct {
		v              *int
		key            string
		def, low, high int
	}{
		{&e.Buffer, "buffer", cesink.DefaultBuffer, 1, cesink.MaxBuffer},
		{&e.BatchEvents, "batch_events", cesink.DefaultBatchEvents, 1, cesink.MaxBatchEvents},
		{&e.BatchBytes, "batch_bytes", cesink.DefaultBatchBytes, cesink.MinBatchBytes, cesink.MaxBatchBytes},
		{&e.Rate, "rate", cesink.DefaultRate, 1, cesink.MaxRate},
	} {
		if *c.v == 0 {
			*c.v = c.def
		}
		if *c.v < c.low || *c.v > c.high {
			return e, fmt.Errorf("events: %s is %d; it must be from %d to %d; fix: set it within that, or leave it out for %d",
				c.key, *c.v, c.low, c.high, c.def)
		}
	}
	if r := e.RetriesOrDefault(); r < 0 || r > cesink.MaxRetries {
		return e, fmt.Errorf("events: retries is %d; it must be from 0 to %d; fix: set it within that, or leave it out for %d",
			r, cesink.MaxRetries, cesink.DefaultRetries)
	}
	for _, d := range []struct {
		v         **Duration
		key       string
		def, high time.Duration
	}{
		{&e.FlushInterval, "flush_interval", cesink.DefaultFlushInterval, cesink.MaxFlushInterval},
		{&e.Timeout, "timeout", cesink.DefaultTimeout, cesink.MaxTimeout},
		{&e.DrainTimeout, "drain_timeout", cesink.DefaultDrainTimeout, cesink.MaxDrainTimeout},
	} {
		if *d.v == nil {
			v := Duration(d.def)
			*d.v = &v
		}
		if v := time.Duration(**d.v); v <= 0 || v > d.high {
			return e, fmt.Errorf("events: %s is %s; it must be more than zero and at most %s; fix: set it within that, or leave it out for %s",
				d.key, v, d.high, d.def)
		}
	}
	return e, nil
}
