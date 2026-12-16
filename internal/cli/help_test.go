package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ariesworx/aries/internal/mcpserver"
)

// Every command is under one heading of aries help, once, and every name
// there is a command's.
func TestHelpGroups(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for _, g := range helpGroups {
		for _, l := range g.commands {
			if lookup(l.name) == nil || alias(l.name) != "" {
				t.Errorf("heading %s lists %q, which is no command", g.title, l.name)
			}
			if was, ok := seen[l.name]; ok {
				t.Errorf("%s is under %s and %s", l.name, was, g.title)
			}
			seen[l.name] = g.title
		}
	}
	for _, l := range hookCommands {
		if lookup(l.name) == nil || alias(l.name) != "" {
			t.Errorf("aries help hooks lists %q, which is no command", l.name)
		}
		if was, ok := seen[l.name]; ok && l.name != "guard" {
			t.Errorf("%s is under %s and in aries help hooks", l.name, was)
		}
		seen[l.name] = "hooks"
	}
	for _, c := range commands {
		if _, ok := seen[c.name]; !ok {
			t.Errorf("%s is under no heading of aries help, nor in aries help hooks", c.name)
		}
	}
	_, out, _ := runCLI(t, "help")
	for _, want := range []string{"Issues:", "Coordination:", "Memory:", "Cost and usage:", "Gates:", "Offline and cache:", "Setup:", "Admin:", "Experimental:"} {
		if !strings.Contains(out, "\n"+want+"\n") {
			t.Errorf("aries help has no heading %q:\n%s", want, out)
		}
	}
}

// Help fits a terminal 80 columns wide, and is written to stdout alone.
func TestHelpFits(t *testing.T) {
	t.Parallel()
	runs := [][]string{{"help"}, {"--help"}, {"help", "hooks"}, {"help", "agent"}}
	for _, c := range commands {
		runs = append(runs, []string{"help", c.name}, []string{c.name, "--help"})
	}
	runs = append(runs, []string{"help", "admin", "member"}, []string{"help", "admin", "status"},
		[]string{"gate", "add", "-h"}, []string{"lock", "run", "-h"})
	for _, args := range runs {
		_, out, errb := runCLI(t, args...)
		if errb != "" {
			t.Errorf("aries %s wrote to stderr: %q", strings.Join(args, " "), errb)
		}
		for line := range strings.SplitSeq(out, "\n") {
			if n := utf8.RuneCountInString(line); n > helpWidth {
				t.Errorf("aries %s: a line of %d columns: %q", strings.Join(args, " "), n, line)
			}
		}
	}
}

// help, -h and --help exit 0 with the help on stdout; bare aries prints
// the help and exits 2, and so does a mistake.
func TestHelpExitCodes(t *testing.T) {
	t.Parallel()
	empty := t.TempDir()
	tests := []struct {
		name string
		args []string
		code int
		// stdout and stderr are what each holds, unwrapped; "" holds anything.
		stdout, stderr []string
		// noStdout says stdout is empty.
		noStdout bool
	}{
		{name: "bare aries", args: nil, code: ExitUsage, stdout: []string{"Issues:", "Admin:"}},
		{name: "help", args: []string{"help"}, code: ExitOK, stdout: []string{"Issues:", "aries help COMMAND"}},
		{name: "-h", args: []string{"-h"}, code: ExitOK, stdout: []string{"Issues:"}},
		{name: "help of a command", args: []string{"help", "start"}, code: ExitOK,
			stdout: []string{"usage: aries start [ID] [--for DURATION] [--take] [--force] [--reason TEXT] [--new-branch | --worktree DIR]",
				"flags: --for DURATION how long the claim lasts", "--new-branch", "examples: # Claim the top ready issue aries start"}},
		{name: "--help after a command", args: []string{"start", "--help"}, code: ExitOK,
			stdout: []string{"usage: aries start [ID]", "flags: --for DURATION", "examples:"}},
		{name: "-h among a command's arguments", args: []string{"-C", empty, "start", "ar-a1b2c3d4", "-h"}, code: ExitOK,
			stdout: []string{"usage: aries start [ID]", "examples: # Claim the top ready issue aries start #"}},
		{name: "help of a subcommand", args: []string{"help", "admin", "member"}, code: ExitOK,
			stdout: []string{"usage: aries admin member add NAME", "--role member|admin", "examples: # Make bob an admin of the project"}},
		{name: "--help after a subcommand", args: []string{"gate", "add", "--help"}, code: ExitOK,
			stdout: []string{"flags: --approver P", "--blocks ID", "aries gate add --blocks ar-a1b2c3d4 --approver alice"}},
		{name: "--help of a command that dispatches", args: []string{"gate", "--help"}, code: ExitOK,
			stdout: []string{"usage: aries gate add --blocks ID", "aries gate pass|rearm ID", "examples:"}},
		{name: "two names of one flag are one line", args: []string{"help", "list"}, code: ExitOK,
			stdout: []string{"-t, --type TYPE types", "-l, --label L labels, all required"}},
		{name: "--json and --no-queue are the top help's", args: []string{"help", "ready"}, code: ExitOK,
			stdout: []string{"flags: -n N how many examples:"}},
		{name: "help of an alias", args: []string{"help", "log"}, code: ExitOK, stdout: []string{"usage: aries hours DURATION ID"}},
		{name: "a mistake is still one", args: []string{"ready", "--colour"}, code: ExitUsage, noStdout: true,
			stderr: []string{"flag provided but not defined: -colour", "fix: usage: aries ready [-n N]"}},
		{name: "-h after -- is an argument", args: []string{"-C", empty, "lock", "run", "deploy", "--", "make", "-h"}, code: ExitFailure,
			noStdout: true, stderr: []string{".aries.yaml not found"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, out, errb := runCLI(t, tc.args...)
			if code != tc.code || tc.noStdout && out != "" {
				t.Fatalf("aries %s: exit %d (want %d)\nstdout %q\nstderr %q", strings.Join(tc.args, " "), code, tc.code, out, errb)
			}
			for _, want := range tc.stdout {
				if !strings.Contains(unwrap(out), want) {
					t.Errorf("aries %s: stdout lacks %q:\n%s", strings.Join(tc.args, " "), want, out)
				}
			}
			for _, want := range tc.stderr {
				if !strings.Contains(errb, want) {
					t.Errorf("aries %s: stderr lacks %q: %q", strings.Join(tc.args, " "), want, errb)
				}
			}
		})
	}
}

// Every command has two or three examples, each a command line its flag
// set takes: run with -h, it gets as far as the help of the command, or
// subcommand, it names, past every flag it gives. Examples name only
// example.com, alice and bob (rule 1).
func TestHelpExamples(t *testing.T) {
	t.Parallel()
	for _, c := range commands {
		if n := len(examplesOf(c.name)); n < 2 || n > 3 {
			t.Errorf("%s has %d examples; want two or three", c.name, n)
		}
	}
	seen := map[string]bool{}
	for _, e := range examples {
		if lookup(e.name) == nil {
			t.Errorf("examples of %q, which is no command", e.name)
		}
		if seen[e.name] {
			t.Errorf("examples of %q twice: examplesOf reads only the first", e.name)
		}
		seen[e.name] = true
	}
	people := []string{"--to", "--assignee", "--by", "--approver", "--principal", "--owner"}
	for _, e := range examples {
		name, exs := e.name, e.list
		for _, ex := range exs {
			words := shellWords(t, ex.line)
			if len(words) < 2 || words[0] != "aries" {
				t.Errorf("%s: example %q is not an aries command line", name, ex.line)
				continue
			}
			if len("  "+ex.line) > helpWidth || len("  # "+ex.does) > helpWidth {
				t.Errorf("%s: example %q is wider than %d columns", name, ex.line, helpWidth)
			}
			for i, w := range words {
				if strings.Contains(w, "://") && !strings.Contains(w, "example.com") {
					t.Errorf("%s: example %q names a host that is not example.com", name, ex.line)
				}
				if i > 0 && slices.Contains(people, words[i-1]) && w != "alice" && w != "bob" {
					t.Errorf("%s: example %q names %q; examples name alice and bob", name, ex.line, w)
				}
			}
			checkExample(t, name, words[1:])
		}
	}
}

// checkExample runs an example's arguments, with -h before any "--", as
// commandHelp runs them, and fails unless they reached a flag set's -h.
func checkExample(t *testing.T, name string, args []string) {
	t.Helper()
	line := strings.Join(args, " ")
	var out, errb bytes.Buffer
	r := &runner{env: Env{Stdout: &out, Stderr: &errb, Getenv: func(string) string { return "" }}.withDefaults(), dir: t.TempDir()}
	r.wrapOutput()
	args, err := r.globals(args)
	if err != nil || len(args) == 0 {
		t.Errorf("example aries %s: %v", line, err)
		return
	}
	c := lookup(args[0])
	if c == nil || c.name != name {
		t.Errorf("example aries %s is not of %s", line, name)
		return
	}
	rest := args[1:]
	at := slices.Index(rest, "--")
	if at < 0 {
		at = len(rest)
	}
	rest = slices.Concat(rest[:at], []string{"-h"}, rest[at:])
	r.helping = true
	err = c.run(t.Context(), r, rest)
	if ue, ok := errors.AsType[*usageError](err); !ok || ue.flags == nil {
		t.Errorf("example aries %s does not parse: %v", line, err)
	}
}

// shellWords splits an example as a POSIX shell would: at spaces, with
// "double quotes" around a word that has them. Examples use no other
// quoting.
func shellWords(t *testing.T, line string) []string {
	t.Helper()
	var words []string
	var cur strings.Builder
	quoted, in := false, false
	for _, ch := range line {
		switch {
		case ch == '"':
			quoted, in = !quoted, true
		case ch == ' ' && !quoted:
			if in {
				words, in = append(words, cur.String()), false
				cur.Reset()
			}
		default:
			cur.WriteRune(ch)
			in = true
		}
	}
	if quoted {
		t.Fatalf("example %q has an unclosed quote", line)
	}
	if in {
		words = append(words, cur.String())
	}
	return words
}

func TestSplitUsage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		usage, name string
		want        []string
	}{
		{"ready [-n N]", "ready", []string{"ready [-n N]"}},
		{"hours DURATION ID | hours --undo ENTRY", "hours", []string{"hours DURATION ID", "hours --undo ENTRY"}},
		{"admin plan list | set NAME | admin status", "admin", []string{"admin plan list | set NAME", "admin status"}},
		{"dep add|remove FROM TO", "dep", []string{"dep add|remove FROM TO"}},
	}
	for _, tc := range tests {
		if got := splitUsage(tc.usage, tc.name); !slices.Equal(got, tc.want) {
			t.Errorf("splitUsage(%q) = %q, want %q", tc.usage, got, tc.want)
		}
	}
}

func TestUsageUnits(t *testing.T) {
	t.Parallel()
	tests := []struct {
		usage string
		want  []string
	}{
		{"start [ID] [--new-branch | --worktree DIR]", []string{"start", "[ID]", "[--new-branch | --worktree DIR]"}},
		{"setup [--global [--key-file PATH]] AGENT", []string{"setup", "[--global [--key-file PATH]]", "AGENT"}},
		{"label add|remove ID LABEL...", []string{"label", "add|remove", "ID", "LABEL..."}},
	}
	for _, tc := range tests {
		if got := usageUnits(tc.usage); !slices.Equal(got, tc.want) {
			t.Errorf("usageUnits(%q) = %q, want %q", tc.usage, got, tc.want)
		}
	}
}

// docs/cli.md quotes `aries help start` as aries prints it (rule 17).
func TestDocsQuoteHelp(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "cli.md"))
	if err != nil {
		t.Fatal(err)
	}
	const prompt = "$ aries help start\n"
	_, quoted, ok := strings.Cut(string(doc), prompt)
	if !ok {
		t.Fatalf("docs/cli.md does not quote %q", prompt)
	}
	quoted, _, _ = strings.Cut(quoted, "```")
	if _, out, _ := runCLI(t, "help", "start"); quoted != out {
		t.Errorf("docs/cli.md quotes aries help start as\n%s\nand it prints\n%s", quoted, out)
	}
}

// The main listing is a recorded list, testdata/help-listing.golden: the
// names of the commands `aries help` shows, in order, each under its
// heading. A command is added to the listing, or taken from it, only with
// a change to the golden file, which the maintainer approves in the pull
// request (decision 9 of docs/design/cli-review.md): growth is asked for,
// not allowed by room under a count. Hidden aliases (log, tick,
// memories) are not in it.
func TestHelpListing(t *testing.T) {
	t.Parallel()
	_, out, _ := runCLI(t, "help")
	titles, under := listing(out)
	var got strings.Builder
	n := 0
	for _, title := range titles {
		if !slices.ContainsFunc(helpGroups, func(g helpGroup) bool { return g.title == title }) {
			continue
		}
		fmt.Fprintf(&got, "%s:\n", title)
		for _, line := range under[title] {
			fmt.Fprintf(&got, "  %s\n", strings.Fields(line)[0])
			n++
		}
	}
	if n != len(commandsListed()) {
		t.Errorf("aries help lists %d command lines, helpGroups has %d", n, len(commandsListed()))
	}
	const golden = "testdata/help-listing.golden"
	if *updateGolden {
		if err := os.WriteFile(golden, []byte(got.String()), 0o644); err != nil { //nolint:gosec // a test file in the repository
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v; run go test ./internal/cli -run TestHelpListing -update", err)
	}
	if string(want) != got.String() {
		t.Errorf("the commands in aries help differ from %s:\n--- recorded\n%s--- listed\n%s"+
			"if the change is wanted, run go test ./internal/cli -run TestHelpListing -update and explain the new command in the pull request, for the maintainer to approve; otherwise move it to aries help hooks or drop it",
			golden, want, got.String())
	}
}

func commandsListed() []string {
	var names []string
	for _, g := range helpGroups {
		for _, l := range g.commands {
			names = append(names, l.name)
		}
	}
	return names
}

// listing is the commands under each heading of the top help, in order.
func listing(out string) (titles []string, under map[string][]string) {
	under = map[string][]string{}
	title := ""
	for line := range strings.SplitSeq(out, "\n") {
		switch {
		case strings.HasSuffix(line, ":") && !strings.HasPrefix(line, " "):
			title = strings.TrimSuffix(line, ":")
			titles = append(titles, title)
		case strings.HasPrefix(line, "  ") && title != "":
			under[title] = append(under[title], line)
		case line == "":
			title = ""
		}
	}
	return titles, under
}

// The hook and job commands are listed by aries help hooks and not by the
// main listing, and their own --help still works.
func TestHelpHooks(t *testing.T) {
	t.Parallel()
	hooks := []string{"mcp", "usage", "guard", "pull-job"}
	_, top, _ := runCLI(t, "help")
	code, out, errb := runCLI(t, "help", "hooks")
	if code != ExitOK || errb != "" {
		t.Fatalf("aries help hooks = exit %d, stderr %q, want 0 and none", code, errb)
	}
	for _, h := range hooks {
		if !strings.Contains(out, "\n  "+h+" ") {
			t.Errorf("aries help hooks does not list %s:\n%s", h, out)
		}
		if h != "guard" && strings.Contains(top, "\n  "+h+" ") {
			t.Errorf("aries help lists %s, which aries help hooks has", h)
		}
		if _, o, _ := runCLI(t, h, "--help"); !strings.Contains(o, "usage: aries "+h) {
			t.Errorf("aries %s --help = %q, want its usage", h, o)
		}
	}
	if !strings.Contains(top, "aries help hooks") {
		t.Errorf("aries help does not point at aries help hooks:\n%s", top)
	}
}

// aries help agent, which aries help does not mention, lists exactly the
// commands the MCP tools have, each with its line of aries help, and
// ends by forbidding the rest by name (docs/design/setup.md §4 item 4).
func TestHelpAgent(t *testing.T) {
	t.Parallel()
	code, out, errb := runCLI(t, "help", "agent")
	if code != ExitOK || errb != "" {
		t.Fatalf("aries help agent = exit %d, stderr %q, want 0 and none", code, errb)
	}
	briefs := map[string]string{}
	for _, g := range helpGroups {
		for _, l := range g.commands {
			briefs[l.name] = l.brief
		}
	}
	var names []string
	for line := range strings.SplitSeq(out, "\n") {
		name, brief, ok := strings.Cut(strings.TrimPrefix(line, "  "), " ")
		if !strings.HasPrefix(line, "  ") || !ok {
			continue
		}
		names = append(names, name)
		if want := briefs[name]; want == "" || strings.TrimSpace(brief) != want {
			t.Errorf("aries help agent: %q, want %s's line of aries help, %q", line, name, want)
		}
	}
	if want := mcpserver.ToolCommands(); !slices.Equal(names, want) {
		t.Errorf("aries help agent lists %v, want the MCP tools' commands %v", names, want)
	}
	_, tail, _ := strings.Cut(out, "\n  "+names[len(names)-1]+" ")
	_, tail, _ = strings.Cut(tail, "\n")
	// The list is all an agent runs: upgrade, logout, lock, land and the
	// rest are as much not for it as admin is.
	const never = "Run no other aries command but doctor, whoami and version; never `aries admin`, `gate`, `setup --write`, `login`, `outbox drop`, or any command with `--force`."
	if got := strings.Join(strings.Fields(tail), " "); got != never {
		t.Errorf("aries help agent ends %q, want %q", got, never)
	}
	for line := range strings.SplitSeq(out, "\n") {
		if len(line) > 80 {
			t.Errorf("aries help agent: %q is %d columns, want at most 80", line, len(line))
		}
	}
	if _, top, _ := runCLI(t, "help"); strings.Contains(top, "help agent") {
		t.Errorf("aries help mentions aries help agent, which is hidden:\n%s", top)
	}
}

// Dispatch, outcome and guard are under an Experimental heading, and the
// commands a person alone runs say so.
func TestHelpMarks(t *testing.T) {
	t.Parallel()
	_, top, _ := runCLI(t, "help")
	_, under := listing(top)
	var names []string
	for _, l := range under["Experimental"] {
		names = append(names, strings.Fields(l)[0])
	}
	if want := []string{"dispatch", "outcome", "guard"}; !slices.Equal(names, want) {
		t.Errorf("aries help lists %q under Experimental, want %q", names, want)
	}
	for title, lines := range under {
		for _, l := range lines {
			name := strings.Fields(l)[0]
			if title != "Experimental" && (name == "dispatch" || name == "outcome") {
				t.Errorf("%s is under %s as well as Experimental", name, title)
			}
		}
	}
	for _, name := range []string{"away", "hours", "gate", "resolve"} {
		if line := listedLine(top, name); !strings.Contains(line, "(a person's)") {
			t.Errorf("aries help line of %s = %q, want it to say (a person's)", name, line)
		}
	}
	for _, name := range []string{"create", "start", "finish", "lock"} {
		if line := listedLine(top, name); strings.Contains(line, "(a person's)") {
			t.Errorf("aries help line of %s = %q, which an agent runs", name, line)
		}
	}
}

func listedLine(out, name string) string {
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "  "+name+" ") {
			return line
		}
	}
	return ""
}

// twoDefaults matches a flag's description that ends in a default and
// then shows another.
var twoDefaults = regexp.MustCompile(`\(default [^()]*\) \(default `)

// Each bug the CLI review found in the help (docs/design/cli-review.md, P1).
func TestHelpRepairs(t *testing.T) {
	t.Parallel()
	empty := t.TempDir()
	t.Run("global flags may precede a group's action", func(t *testing.T) {
		t.Parallel()
		// Each reaches its action, which then needs a .aries.yaml that the
		// empty directory lacks: --json before it prints that refusal as
		// one JSON document, and --no-queue before it reaches it too.
		for _, args := range [][]string{
			{"gate", "--json", "list"}, {"lock", "--json", "list"}, {"dispatch", "--json", "status"},
			{"gate", "--no-queue", "--json", "list"}, {"lock", "--json", "--no-queue", "list"},
			{"dispatch", "--no-queue", "--json", "status"},
		} {
			_, out, errb := runCLI(t, append([]string{"-C", empty}, args...)...)
			var doc struct {
				Error jsonError `json:"error"`
			}
			dec := json.NewDecoder(strings.NewReader(out))
			if err := dec.Decode(&doc); err != nil || dec.More() || !strings.Contains(doc.Error.Message, ".aries.yaml not found") {
				t.Errorf("aries %s = %q %q, want it to reach the action and print one JSON document", strings.Join(args, " "), out, errb)
			}
		}
		for _, args := range [][]string{{"gate", "--no-queue", "list"}, {"lock", "--no-queue", "list"}, {"dispatch", "--no-queue", "status"}} {
			_, out, errb := runCLI(t, append([]string{"-C", empty}, args...)...)
			if !strings.Contains(errb, ".aries.yaml not found") || strings.Contains(out+errb, "unknown") {
				t.Errorf("aries %s = %q %q, want it to reach the action", strings.Join(args, " "), out, errb)
			}
		}
	})
	t.Run("create --id is hidden", func(t *testing.T) {
		t.Parallel()
		if h := helpText(t, "create"); strings.Contains(h, "--id") {
			t.Errorf("aries help create names --id:\n%s", h)
		}
	})
	t.Run("groups print their flags", func(t *testing.T) {
		t.Parallel()
		for name, want := range map[string][]string{
			"gate":     {"flags:", "--approver", "--from-branch", "--all"},
			"lock":     {"flags:", "--capacity", "--grace", "--wait"},
			"dispatch": {"flags:", "--dry-run", "--max-budget-usd", "--now"},
		} {
			h := helpText(t, name)
			for _, w := range want {
				if !strings.Contains(h, w) {
					t.Errorf("aries help %s lacks %q:\n%s", name, w, h)
				}
			}
		}
	})
	t.Run("an admin subcommand has its own summary and examples", func(t *testing.T) {
		t.Parallel()
		h := helpText(t, "admin", "status")
		if strings.Contains(h, "list model prices") || strings.Contains(h, "principal add bob") {
			t.Errorf("aries help admin status prints the group's summary or another command's example:\n%s", h)
		}
		if !strings.Contains(h, "# What the server knows of itself aries admin status") {
			t.Errorf("aries help admin status lacks its own example:\n%s", h)
		}
		if h := helpText(t, "admin", "key"); strings.Contains(h, "aries admin member add") {
			t.Errorf("aries help admin key prints member's example:\n%s", h)
		}
	})
	t.Run("a flag shows one default", func(t *testing.T) {
		t.Parallel()
		for _, c := range commands {
			if h := helpText(t, c.name); twoDefaults.MatchString(h) {
				t.Errorf("aries help %s shows two defaults:\n%s", c.name, h)
			}
		}
	})
	t.Run("an unknown topic is a mistake", func(t *testing.T) {
		t.Parallel()
		code, out, errb := runCLI(t, "help", "bogus")
		if code != ExitUsage || out != "" || !strings.Contains(errb, `unknown help topic "bogus"`) {
			t.Errorf("aries help bogus = exit %d, stdout %q, stderr %q, want 2, none and an unknown help topic", code, out, errb)
		}
	})
	t.Run("show has one summary", func(t *testing.T) {
		t.Parallel()
		_, top, _ := runCLI(t, "help")
		brief := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(listedLine(top, "show")), "show"))
		if h := helpText(t, "show"); !strings.Contains(h, brief) {
			t.Errorf("aries help show lacks the listing's summary %q:\n%s", brief, h)
		}
	})
	t.Run("watch names --events", func(t *testing.T) {
		t.Parallel()
		if h := helpText(t, "watch"); !strings.Contains(h, "usage: aries watch [--events]") {
			t.Errorf("aries help watch lacks --events in its usage:\n%s", h)
		}
	})
}

// groupActions are the actions gate, lock and dispatch take: each one,
// asked for -h, answers with its flags, and none is "unknown".
func TestHelpGroupActions(t *testing.T) {
	t.Parallel()
	for name, actions := range groupActions {
		c := lookup(name)
		for _, action := range actions {
			var out, errb bytes.Buffer
			r := &runner{env: Env{Stdout: &out, Stderr: &errb, Getenv: func(string) string { return "" }}.withDefaults(), dir: t.TempDir(), helping: true}
			r.wrapOutput()
			err := c.run(t.Context(), r, []string{action, "-h"})
			if ue, ok := errors.AsType[*usageError](err); !ok || ue.flags == nil {
				t.Errorf("aries %s %s -h = %v, want help from the action's flag set", name, action, err)
			}
		}
	}
}

// helpBlock is the long names of the flags listed under heading in out,
// in order, until the block's blank line; nil when out has no such
// heading.
func helpBlock(out, heading string) []string {
	_, rest, ok := strings.Cut(out, "\n"+heading+"\n")
	if !ok {
		return nil
	}
	block, _, _ := strings.Cut(rest, "\n\n")
	names := []string{}
	for line := range strings.SplitSeq(block, "\n") {
		if !strings.HasPrefix(line, "  -") {
			continue // a description wrapped onto its own line
		}
		for word := range strings.SplitSeq(strings.TrimSpace(line), " ") {
			word = strings.TrimSuffix(word, ",")
			if strings.HasPrefix(word, "--") {
				names = append(names, word)
				break
			}
		}
	}
	return names
}

// create, update and finish list the flags a person types first, and
// the rest in a second block, keeping every flag (cli-review.md, P5).
// create's and update's first block is the flags their usage line names,
// and finish's second is the handoff fields, the flags handoff has too.
func TestHelpSecondBlock(t *testing.T) {
	t.Parallel()
	const handoffFields = "handoff fields, as `handoff` takes them:"
	tests := []struct {
		cmd     string
		first   []string
		heading string
		second  []string
	}{
		{"create", []string{"--account", "--body", "--defer-until", "--due", "--label", "--priority", "--parent", "--paths", "--type"},
			"also:", []string{"--acceptance", "--assignee", "--design", "--notes", "--owner", "--status"}},
		{"update", []string{"--account", "--assignee", "--body", "--defer-until", "--due", "--priority", "--parent", "--paths", "--rev", "--status", "--type", "--title"},
			"also:", []string{"--acceptance", "--design", "--notes", "--owner"}},
		{"finish", []string{"--discovered", "--handoff", "--reason", "--tick", "--waive"},
			handoffFields, []string{"--branch", "--epoch", "--next", "--state", "--to", "--worktree"}},
	}
	_, handoff, _ := runCLI(t, "help", "handoff")
	handoffFlags := helpBlock(handoff, "flags:")
	for _, tc := range tests {
		t.Run(tc.cmd, func(t *testing.T) {
			t.Parallel()
			_, out, _ := runCLI(t, "help", tc.cmd)
			first, second := helpBlock(out, "flags:"), helpBlock(out, tc.heading)
			if !slices.Equal(first, tc.first) || !slices.Equal(second, tc.second) {
				t.Errorf("aries help %s lists\n  flags: %q\n  %s %q\nwant\n  flags: %q\n  %s %q\n%s",
					tc.cmd, first, tc.heading, second, tc.first, tc.heading, tc.second, out)
			}
			usage, _, _ := strings.Cut(out, "\n\n")
			for _, f := range first {
				if tc.cmd != "finish" && !strings.Contains(usage, f+" ") && !strings.Contains(usage, f+"]") && !usesShort(usage, f) {
					t.Errorf("aries help %s lists %s first, which its usage line does not name", tc.cmd, f)
				}
				if tc.cmd == "finish" && slices.Contains(handoffFlags, f) {
					t.Errorf("aries help finish lists %s first, a flag handoff has too", f)
				}
			}
			for _, f := range second {
				if tc.cmd != "finish" && strings.Contains(usage, f+" ") {
					t.Errorf("aries help %s lists %s under %s, which its usage line names", tc.cmd, f, tc.heading)
				}
				if tc.cmd == "finish" && !slices.Contains(handoffFlags, f) {
					t.Errorf("aries help finish lists %s as a handoff field, which handoff does not take", f)
				}
			}
		})
	}
}

// usesShort reports whether usage names long's short form: -p for
// --priority, -t for --type.
func usesShort(usage, long string) bool {
	short := map[string]string{"--priority": "-p", "--type": "-t", "--label": "-l"}[long]
	return short != "" && strings.Contains(usage, "["+short+" ")
}

// --by is the one filter by a principal (docs/design/cli-review.md, P9):
// each command that filters a list by one takes it and says so, and
// outbox keeps --principal, its name before, on the same line.
func TestHelpByFilter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ cmd, flag string }{
		{"digest", "--by PRINCIPAL"},
		{"hours", "--by PRINCIPAL"},
		{"outbox", "--by, --principal P"},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			t.Parallel()
			h := helpText(t, tc.cmd)
			if !strings.Contains(h, " "+tc.flag+" ") || !strings.Contains(h, byFilterNote) {
				t.Errorf("aries help %s lacks %q or %q:\n%s", tc.cmd, tc.flag, byFilterNote, h)
			}
		})
	}
}
