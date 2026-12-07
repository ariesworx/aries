package mcpserver

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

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
	for cmd, tool := range commandTools {
		if !slices.Contains(tools, tool) {
			t.Errorf("command %q is mapped to %q, which is not an MCP tool (tools: %v)", cmd, tool, tools)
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
