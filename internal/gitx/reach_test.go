package gitx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/clienttest"
)

// ReachesRemote tells an origin that answers, refs or a refusal of
// credentials alike, from one that cannot be reached, whatever the
// checkout's or the user's git configuration says.
func TestReachesRemote(t *testing.T) {
	t.Parallel()
	origin, _ := newOrigin(t, "version: 1\n")
	if !ReachesRemote(t.Context(), origin) {
		t.Errorf("ReachesRemote of a working origin = false")
	}
	if ReachesRemote(t.Context(), filepath.Join(t.TempDir(), "none.git")) {
		t.Errorf("ReachesRemote of a missing origin = true")
	}
	for _, url := range []string{"", "--upload-pack=touch x"} {
		if ReachesRemote(t.Context(), url) {
			t.Errorf("ReachesRemote(%q) = true", url)
		}
	}

	// A server that answers every request by asking for credentials:
	// git, with prompts off, cannot read a username. It was reached.
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="example"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(auth.Close)
	if !ReachesRemote(t.Context(), auth.URL+"/example/example.git") {
		t.Errorf("ReachesRemote of a server that refuses credentials = false")
	}
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(forbidden.Close)
	if !ReachesRemote(t.Context(), forbidden.URL+"/example/example.git") {
		t.Errorf("ReachesRemote of a server that answers 403 = false")
	}
	if ReachesRemote(t.Context(), "http://"+clienttest.DeadPort(t)+"/example.git") {
		t.Errorf("ReachesRemote of a port that resets = true")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	if ReachesRemote(ctx, "git://"+clienttest.SilentPort(t)+"/origin.git") {
		t.Errorf("ReachesRemote of an origin that never answers = true")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("ReachesRemote of a hung origin took %v; want it bounded by the context", d)
	}
}
