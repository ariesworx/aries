package relay

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// docBlock is the first fenced block of lang after heading in
// docs/relay.md.
func docBlock(t *testing.T, heading, lang string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "relay.md"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "\n"+heading+"\n")
	if i < 0 {
		t.Fatalf("docs/relay.md has no %q", heading)
	}
	s = s[i:]
	open := "```" + lang + "\n"
	j := strings.Index(s, open)
	if j < 0 {
		t.Fatalf("docs/relay.md has no %s block after %q", lang, heading)
	}
	s = s[j+len(open):]
	return s[:strings.Index(s, "```")]
}

// The guide's relay.yaml for NATS is one the relay reads, its files put
// where the test can make them.
func TestDocsNATSConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, f := range []string{"nats.creds", "nats-ca.pem", "receiver-header"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	y := strings.ReplaceAll(docBlock(t, "### A relay.yaml for NATS", "yaml"), "/etc/aries-relay/", dir+"/")
	cfg, err := Parse([]byte(y), dir)
	if err != nil {
		t.Fatalf("the guide's relay.yaml: %v", err)
	}
	if cfg.Adapter != AdapterNATS || !cfg.NATS.JetStream {
		t.Errorf("adapter %q, jetstream %v; want nats with JetStream", cfg.Adapter, cfg.NATS.JetStream)
	}
}

// The guide's stream definition is one nats-server takes, on every
// subject the adapter publishes to, with a duplicate window.
func TestDocsNATSStream(t *testing.T) {
	t.Parallel()
	var sc jetstream.StreamConfig
	if err := json.Unmarshal([]byte(docBlock(t, "### The JetStream stream", "json")), &sc); err != nil {
		t.Fatalf("the guide's stream: %v", err)
	}
	if !slices.Equal(sc.Subjects, []string{"aries.v1.>"}) || sc.Duplicates < time.Hour || sc.Storage != jetstream.FileStorage {
		t.Errorf("stream %+v: want aries.v1.>, file storage and an hour's duplicate window", sc)
	}
	srv := startNATS(t)
	sc.Replicas = 1 // the test's server is one, not a cluster
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := jsContext(t, srv).CreateStream(ctx, sc); err != nil {
		t.Fatalf("nats-server refuses the guide's stream: %v", err)
	}
}
