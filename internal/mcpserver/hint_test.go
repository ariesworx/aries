package mcpserver

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/agentsetup"
	"github.com/ariesworx/aries/internal/offline"
	"github.com/ariesworx/aries/internal/proto"
)

// Prime names the MCP tools as the way, once, in its text and in its JSON,
// and says why; the line is not part of what fit may drop.
func TestPrimeNamesTheTools(t *testing.T) {
	t.Parallel()
	f := &fakeConn{who: "alice", reply: func(string, any) (any, error) {
		return proto.ListResult{Issues: summaries(5, 500), Next: "more"}, nil
	}}
	p, err := BuildPrime(t.Context(), f, "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	txt := p.Text()
	for _, want := range []string{"tools: use the aries MCP tools", "not the `aries` command", "no permission prompt", "typed results", "session's identity"} {
		if !strings.Contains(txt, want) {
			t.Errorf("prime text lacks %q:\n%s", want, txt)
		}
	}
	if n := strings.Count(txt, "MCP tools"); n != 1 {
		t.Errorf("prime text says MCP tools %d times, want once:\n%s", n, txt)
	}
	var doc map[string]any
	b, _ := json.Marshal(p)
	if err := json.Unmarshal(b, &doc); err != nil || doc["use"] == "" || doc["use"] == nil {
		t.Errorf("prime JSON has no use line: %s (%v)", b, err)
	}
	// The line's cost is inside the cap, in both forms.
	if Tokens(b) > MaxPrimeTokens || Tokens([]byte(txt)) > MaxPrimeTokens {
		t.Errorf("prime is %d tokens as JSON, %d as text; cap %d", Tokens(b), Tokens([]byte(txt)), MaxPrimeTokens)
	}
}

// The tools line ends with the fallback the pointer block gives, for a
// session whose tools did not load, at most 40 tokens by this package's
// estimate (docs/design/setup.md §4 item 3).
func TestPrimeGivesTheFallback(t *testing.T) {
	t.Parallel()
	if n := Tokens([]byte(agentsetup.Fallback)); n > 40 {
		t.Errorf("the fallback is %d tokens, want at most 40: %q", n, agentsetup.Fallback)
	}
	p, err := BuildPrime(t.Context(), &fakeConn{who: "alice", reply: func(string, any) (any, error) { return proto.ListResult{}, nil }}, "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Text(), "tools: ") || !strings.HasSuffix(p.Use, " "+agentsetup.Fallback) {
		t.Errorf("prime's use = %q, want it to end with the fallback %q", p.Use, agentsetup.Fallback)
	}
}

// The line stays through fit, which cuts lists and notices, so a prime
// cut to the budget still tells an agent which tools to use.
func TestPrimeFitKeepsTheToolsLine(t *testing.T) {
	t.Parallel()
	p := &Prime{Project: "example", Session: "s", Use: primeUse, Working: summaries(50, 100), Ready: summaries(50, 100),
		Notices: []string{strings.Repeat("n", 5000)}}
	p.fit()
	if !strings.Contains(p.Text(), primeUse) {
		t.Errorf("fit dropped the tools line:\n%s", p.Text())
	}
	if b, _ := json.Marshal(p); Tokens(b) > MaxPrimeTokens {
		t.Errorf("%d tokens after fit", Tokens(b))
	}
}

// The commands of the CLI that have an MCP tool name a tool the server
// lists, and the commands that are a person's or the machine's have none.
func TestToolForCommand(t *testing.T) {
	t.Parallel()
	cs, _ := connect(t)
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var tools []string
	for _, tool := range res.Tools {
		tools = append(tools, tool.Name)
	}
	seen := map[string]bool{}
	var commands []string
	for _, ct := range commandTools {
		commands = append(commands, ct.command)
		if !slices.Contains(tools, ct.tool) {
			t.Errorf("command %q is mapped to %q, which is not an MCP tool (tools: %v)", ct.command, ct.tool, tools)
		}
		if seen[ct.command] {
			t.Errorf("command %q is listed twice", ct.command)
		}
		seen[ct.command] = true
		if got := ToolForCommand(ct.command); got != ct.tool {
			t.Errorf("ToolForCommand(%q) = %q, want %q", ct.command, got, ct.tool)
		}
	}
	if got := ToolCommands(); !slices.Equal(got, commands) {
		t.Errorf("ToolCommands() = %v, want %v", got, commands)
	}
	// Every tool but gate, whose CLI command is mostly a person's act, has
	// a command, so that a new tool cannot drop out of `aries help agent`.
	for _, tool := range tools {
		if tool != "gate" && !slices.ContainsFunc(commandTools[:], func(ct struct{ command, tool string }) bool { return ct.tool == tool }) {
			t.Errorf("MCP tool %q has no command in commandTools, so `aries help agent` does not list it", tool)
		}
	}
	for cmd, want := range map[string]string{"show": "show", "list": "list", "ready": "ready", "start": "start", "handoff": "handoff",
		"memories": "recall", "comment": "comment", "prime": "prime"} {
		if got := ToolForCommand(cmd); got != want {
			t.Errorf("ToolForCommand(%q) = %q, want %q", cmd, got, want)
		}
	}
	// Admin commands are CLI only (AGENTS.md rule 12): no tool to name.
	for _, cmd := range []string{"admin", "setup", "upgrade", "login", "mcp", "guard", "usage", "lock", "land", "resolve", "outbox", "nope", ""} {
		if got := ToolForCommand(cmd); got != "" {
			t.Errorf("ToolForCommand(%q) = %q, want none", cmd, got)
		}
	}
}

// The cache keeps prime without the line, and the cached prime says it
// afresh, once: a copy kept before the line existed, or by another
// version, never carries stale words.
func TestCachedPrimeCarriesTheToolsLine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a directory: 0700 is owner-only
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 13, 14, 2, 0, 0, time.UTC)
	cache := offline.Open(dir, "SHA256:hostkey", "6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f", offline.Options{Now: func() time.Time { return now }}).Cache("alice")
	live := &Prime{Project: "demo", You: "alice", Session: "old", Use: primeUse, Working: []proto.Summary{{ID: "ar-a1b2", Title: "Held work", Status: "in_progress"}}}
	if err := KeepPrime(cache, live); err != nil {
		t.Fatal(err)
	}
	if live.Use != primeUse {
		t.Errorf("KeepPrime changed the caller's prime: use = %q", live.Use)
	}
	var kept Prime
	if _, ok := cache.Get(offline.PrimeKey, &kept); !ok || kept.Use != "" {
		t.Errorf("the kept copy = %+v (found %v), want it without the use line", kept, ok)
	}
	p, _, ok := CachedPrime(cache, "s-1", now.Add(time.Hour))
	if !ok {
		t.Fatal("no cached prime")
	}
	if txt := p.Text(); strings.Count(txt, "tools: "+primeUse) != 1 || p.Use != primeUse {
		t.Errorf("cached prime (use %q) text:\n%s\nwant the tools line once", p.Use, txt)
	}
}
