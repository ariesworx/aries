package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// A caller that supplies Getenv keeps LookupEnv nil. Filling it with
// os.LookupEnv would ignore that Getenv's ARIES_PRIVATE_KEY, which is
// how the end-to-end tests sign in. The process default sets both.
func TestLookupEnvFollowsGetenv(t *testing.T) {
	t.Parallel()
	custom := Env{Getenv: func(string) string { return "from-the-caller" }}.withDefaults()
	if custom.LookupEnv != nil {
		t.Fatal("withDefaults set LookupEnv beside a caller's Getenv")
	}
	if custom.Getenv("ARIES_PRIVATE_KEY") != "from-the-caller" {
		t.Fatalf("Getenv() = %q, want the caller's", custom.Getenv("ARIES_PRIVATE_KEY"))
	}
	def := (Env{}).withDefaults()
	if def.Getenv == nil || def.LookupEnv == nil {
		t.Fatal("a default Env has no Getenv or LookupEnv")
	}
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(t.Context(), args, Env{Stdout: &out, Stderr: &errb,
		Getenv: func(string) string { return "" }, Version: "v0.3.0"})
	return code, out.String(), errb.String()
}

// helpText is `aries help ARGS...`'s output, unwrapped.
func helpText(t *testing.T, args ...string) string {
	t.Helper()
	_, out, _ := runCLI(t, append([]string{"help"}, args...)...)
	return unwrap(out)
}

// unwrap joins the lines help wraps, so that a test can look for a usage
// line whole: every run of spaces and newlines becomes one space.
func unwrap(s string) string { return strings.Join(strings.Fields(s), " ") }

// These need no server: they fail or finish before connecting.
func TestRunWithoutServer(t *testing.T) {
	t.Parallel()
	empty := t.TempDir()
	tests := []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{name: "no command prints help", args: nil, code: ExitUsage, stdout: "usage: aries"},
		{name: "help", args: []string{"help"}, code: ExitOK, stdout: "ready"},
		{name: "help for a command", args: []string{"help", "dep"}, code: ExitOK, stdout: "usage: aries dep add|remove FROM TO"},
		{name: "help for label", args: []string{"help", "label"}, code: ExitOK, stdout: "usage: aries label add|remove ID LABEL..."},
		// rm is a hidden alias of remove: it is no usage error, and gets as
		// far as looking for the repository's config.
		{name: "dep rm is remove", args: []string{"-C", empty, "dep", "rm", "ar-a", "ar-b"}, code: ExitFailure, stderr: ".aries.yaml not found"},
		{name: "label rm is remove", args: []string{"-C", empty, "label", "rm", "ar-a", "x"}, code: ExitFailure, stderr: ".aries.yaml not found"},
		{name: "dep has no -t", args: []string{"-C", empty, "dep", "add", "ar-a", "ar-b", "-t", "related"}, code: ExitUsage,
			stderr: "flag provided but not defined: -t"},
		{name: "help for hours", args: []string{"help", "hours"}, code: ExitOK, stdout: "usage: aries hours DURATION ID"},
		{name: "help for log, an alias of hours", args: []string{"help", "log"}, code: ExitOK, stdout: "usage: aries hours DURATION ID"},
		{name: "log is hours", args: []string{"-C", empty, "log", "1h"}, code: ExitUsage, stderr: "hours needs a time and an issue id"},
		{name: "cost groups with --group-by", args: []string{"-C", empty, "cost", "--since", "7d", "--group-by", "team"}, code: ExitUsage,
			stderr: "--group-by must be account, issue, epic, person, model or outcome"},
		{name: "cost has no --by", args: []string{"-C", empty, "cost", "--since", "7d", "--by", "issue"}, code: ExitUsage,
			stderr: "flag provided but not defined: -by"},
		{name: "admin price needs an action", args: []string{"-C", empty, "admin", "price"}, code: ExitUsage, stderr: "admin price needs list or set"},
		{name: "admin plan needs an action", args: []string{"-C", empty, "admin", "plan"}, code: ExitUsage, stderr: "admin plan needs list or set"},
		{name: "admin prices is no command", args: []string{"-C", empty, "admin", "prices"}, code: ExitUsage, stderr: `unknown admin command "prices"`},
		{name: "admin plans is no command", args: []string{"-C", empty, "admin", "plans"}, code: ExitUsage, stderr: `unknown admin command "plans"`},
		{name: "gate add has no --subject", args: []string{"-C", empty, "gate", "add", "--kind", "ci", "--check", "build", "--subject", "ar-a"},
			code: ExitUsage, stderr: "flag provided but not defined: -subject"},
		{name: "gate add has no --by", args: []string{"-C", empty, "gate", "add", "--kind", "ci", "--check", "build", "--issue", "ar-a", "--by", "ci-x"},
			code: ExitUsage, stderr: "flag provided but not defined: -by"},
		{name: "send needs a target and text", args: []string{"-C", empty, "send"}, code: ExitUsage,
			stderr: "send needs a target and text (or - for standard input)"},
		{name: "send needs text", args: []string{"-C", empty, "send", "s-1"}, code: ExitUsage,
			stderr: "fix: usage: aries send TO TEXT...|-"},
		{name: "help for send", args: []string{"help", "send"}, code: ExitOK, stdout: "usage: aries send TO TEXT...|-"},
		{name: "start has no --branch", args: []string{"start", "--branch"}, code: ExitUsage, stderr: "flag provided but not defined: -branch"},
		{name: "version", args: []string{"version"}, code: ExitOK, stdout: "aries v0.3.0 (protocol 15)\n"},
		{name: "version json", args: []string{"--json", "version"}, code: ExitOK, stdout: `{"dev":false,"protocol":15,"version":"v0.3.0"}`},
		{name: "version json after the command", args: []string{"version", "--json"}, code: ExitOK, stdout: `{"dev":false,"protocol":15,"version":"v0.3.0"}`},
		{name: "remember rejects server scope", args: []string{"-C", empty, "remember", "k", "body", "--scope", "server"}, code: ExitUsage,
			stderr: `scope must be project, user or team, not "server"`},
		{name: "org takes no scope", args: []string{"-C", empty, "org", "--scope", "project"}, code: ExitUsage,
			stderr: "flag provided but not defined: -scope"},
		{name: "admin memory needs an action", args: []string{"-C", empty, "admin", "memory"}, code: ExitUsage, stderr: "admin memory needs show"},
		{name: "admin org-admin needs an action", args: []string{"-C", empty, "admin", "org-admin"}, code: ExitUsage, stderr: "admin org-admin needs grant"},
		{name: "admin coordinator needs an action", args: []string{"-C", empty, "admin", "coordinator"}, code: ExitUsage, stderr: "admin coordinator needs grant"},
		{name: "admin coordinator grant needs a name", args: []string{"-C", empty, "admin", "coordinator", "grant"}, code: ExitUsage, stderr: "coordinator grant needs one principal"},
		{name: "admin coordinator unknown", args: []string{"-C", empty, "admin", "coordinator", "promote", "bob"}, code: ExitUsage, stderr: `unknown coordinator command "promote"`},
		{name: "unknown global flag", args: []string{"--colour", "ready"}, code: ExitUsage, stderr: "unknown flag --colour"},
		{name: "unknown command flag", args: []string{"ready", "--colour"}, code: ExitUsage, stderr: "fix: usage: aries ready [-n N]"},
		{name: "bad priority", args: []string{"-C", empty, "create", "x", "-p", "9"}, code: ExitUsage, stderr: "priority must be 0-4"},
		{name: "update with nothing", args: []string{"-C", empty, "update", "ar-aaaa"}, code: ExitUsage, stderr: "nothing to update"},
		{name: "a due date that is no date", args: []string{"-C", empty, "create", "x", "--due", "soon"}, code: ExitUsage, stderr: "--due: \"soon\" is not a date"},
		{name: "a deferral that is no date", args: []string{"-C", empty, "update", "ar-aaaa", "--defer-until", "13/10"}, code: ExitUsage, stderr: "--defer-until: \"13/10\" is not a date"},
		{name: "gate needs an action", args: []string{"gate"}, code: ExitUsage, stderr: "usage: aries gate add"},
		{name: "gate add needs what it holds", args: []string{"-C", empty, "gate", "add"}, code: ExitUsage, stderr: "--blocks"},
		{name: "a waive says why", args: []string{"-C", empty, "gate", "waive", "ar-aaaa"}, code: ExitUsage, stderr: "--reason"},
		{name: "a ci gate names its check", args: []string{"-C", empty, "gate", "add", "--kind", "ci", "--issue", "ar-a", "--approver", "ci-x"},
			code: ExitUsage, stderr: "a ci gate needs --check NAME, --issue ID and --approver PRINCIPAL"},
		{name: "a human gate has no check", args: []string{"-C", empty, "gate", "add", "--blocks", "ar-a", "--check", "build"},
			code: ExitUsage, stderr: "--check and --issue are a ci gate's"},
		{name: "a gate kind that is none", args: []string{"-C", empty, "gate", "add", "--kind", "timer", "--blocks", "ar-a"},
			code: ExitUsage, stderr: `--kind "timer"`},
		{name: "pass names a gate or a check", args: []string{"-C", empty, "gate", "pass"}, code: ExitUsage,
			stderr: "gate pass takes a gate id, or --check NAME and the issue"},
		{name: "fail names a gate or a check", args: []string{"-C", empty, "gate", "fail", "--sha", "abc1234"}, code: ExitUsage,
			stderr: "gate fail takes a gate id, or --check NAME and the issue"},
		{name: "a check needs its issue", args: []string{"-C", empty, "gate", "pass", "--check", "build"}, code: ExitUsage,
			stderr: "--issue ID, --branch NAME, --from-branch or --from-commit"},
		{name: "one way to the issue", args: []string{"-C", empty, "gate", "fail", "--check", "build", "--issue", "ar-a", "--from-branch"},
			code: ExitUsage, stderr: "give one of --issue, --branch, --from-branch and --from-commit"},
		{name: "evidence is a check's", args: []string{"-C", empty, "gate", "waive", "ar-a", "--reason", "r", "--url", "https://ci.example.com/1"},
			code: ExitUsage, stderr: "-url"},
		{name: "lock needs an action", args: []string{"lock"}, code: ExitUsage, stderr: "usage: aries lock acquire NAME"},
		{name: "lock acquire takes a name", args: []string{"-C", empty, "lock", "acquire"}, code: ExitUsage, stderr: "one lock name"},
		{name: "a lease that is no duration", args: []string{"-C", empty, "lock", "acquire", "deploy", "--for", "soon"}, code: ExitUsage, stderr: `--for "soon"`},
		{name: "a release names the epoch", args: []string{"-C", empty, "lock", "release", "deploy"}, code: ExitUsage, stderr: "the epoch it is held at"},
		{name: "an epoch is a number", args: []string{"-C", empty, "lock", "renew", "deploy", "one"}, code: ExitUsage, stderr: `the epoch "one"`},
		{name: "lock run needs a command", args: []string{"-C", empty, "lock", "run", "deploy"}, code: ExitUsage, stderr: "after --"},
		{name: "lock run takes no --json", args: []string{"-C", empty, "--json", "lock", "run", "deploy", "--", "true"}, code: ExitUsage,
			stdout: "--json is for the other lock commands"},
		{name: "dep needs an action", args: []string{"dep", "link", "a", "b"}, code: ExitUsage, stderr: `unknown dep action "link"`},
		{name: "help for start", args: []string{"help", "start"}, code: ExitOK, stdout: "usage: aries start [ID] [--for DURATION] [--take] [--force] [--reason TEXT] [--new-branch | --worktree DIR]"},
		{name: "start takes one id", args: []string{"start", "ar-a", "ar-b"}, code: ExitUsage, stderr: "start takes at most one issue id"},
		{name: "start branch or worktree", args: []string{"start", "--new-branch", "--worktree", "wt"}, code: ExitUsage,
			stderr: "give --new-branch or --worktree, not both"},
		{name: "finish needs an id", args: []string{"finish", "--reason", "done"}, code: ExitUsage,
			stderr: "finish needs exactly one issue id\nfix: usage: aries finish ID"},
		{name: "handoff needs a note", args: []string{"handoff", "ar-a"}, code: ExitUsage, stderr: "handoff needs an issue id and a note"},
		{name: "inbox ack or ack-all", args: []string{"inbox", "--ack", "1", "--ack-all"}, code: ExitUsage, stderr: "give --ack or --ack-all, not both"},
		{name: "inbox ack does not list", args: []string{"inbox", "--ack", "1", "--all"}, code: ExitUsage, stderr: "they do not go with --ack"},
		{name: "inbox ack needs ids", args: []string{"inbox", "--ack", "x"}, code: ExitUsage, stderr: `"x" is not an inbox id`},
		{name: "inbox takes no arguments", args: []string{"inbox", "12"}, code: ExitUsage, stderr: "give ids with --ack"},
		{name: "watch takes no arguments", args: []string{"watch", "now"}, code: ExitUsage, stderr: "watch takes no arguments"},
		{name: "away needs a duration", args: []string{"away"}, code: ExitUsage,
			stderr: "away needs exactly one duration\nfix: usage: aries away DURATION"},
		{name: "away takes one duration", args: []string{"away", "1h", "2h"}, code: ExitUsage,
			stderr: "away needs exactly one duration\nfix: usage: aries away DURATION"},
		{name: "help for handoff", args: []string{"help", "handoff"}, code: ExitOK, stdout: "[--state S] [--next TEXT] [--branch B] [--worktree DIR] [--to P]"},
		{name: "help for digest", args: []string{"help", "digest"}, code: ExitOK, stdout: "usage: aries digest [--since 24h|7d|DATE|TIME]"},
		{name: "digest takes no arguments", args: []string{"digest", "7d"}, code: ExitUsage, stderr: "digest takes no arguments"},
		{name: "help for who", args: []string{"help", "who"}, code: ExitOK, stdout: "usage: aries who [--since DURATION]"},
		{name: "who takes no arguments", args: []string{"who", "alice"}, code: ExitUsage, stderr: "who takes no arguments"},
		{name: "who checks its window", args: []string{"who", "--since", "soon"}, code: ExitUsage, stderr: `"soon": not a duration`},
		{name: "help for accept", args: []string{"help", "accept"}, code: ExitOK, stdout: "usage: aries accept ID N... [--undo | --waive REASON]"},
		{name: "tick is accept", args: []string{"tick", "ar-a"}, code: ExitUsage, stderr: "accept needs an issue id and item numbers"},
		{name: "help for tick, an alias of accept", args: []string{"help", "tick"}, code: ExitOK, stdout: "usage: aries accept ID N..."},
		{name: "memories is recall", args: []string{"memories", "--scope", "world"}, code: ExitUsage,
			stderr: "fix: usage: aries recall [TEXT...]"},
		{name: "help for memories, an alias of recall", args: []string{"help", "memories"}, code: ExitOK, stdout: "usage: aries recall [TEXT...]"},
		{name: "principal add --key is deprecated", args: []string{"-C", empty, "admin", "principal", "add", "bob", "--key", "nofile.pub"}, code: ExitFailure, stderr: "--key is deprecated"},
		{name: "accept needs items", args: []string{"accept", "ar-a"}, code: ExitUsage, stderr: "accept needs an issue id and item numbers"},
		{name: "accept items are numbers", args: []string{"accept", "ar-a", "one"}, code: ExitUsage, stderr: `"one" is not an item number`},
		{name: "accept undo or waive", args: []string{"accept", "ar-a", "1", "--undo", "--waive", "r"}, code: ExitUsage,
			stderr: "give --undo or --waive, not both"},
		{name: "finish waive needs a reason", args: []string{"finish", "ar-a", "--waive", "2"}, code: ExitUsage,
			stderr: `--waive "2" is not N=REASON`},
		{name: "finish tick numbers", args: []string{"finish", "ar-a", "--tick", "x"}, code: ExitUsage, stderr: `"x" is not an item number`},
		{name: "resolve needs a choice", args: []string{"resolve", "3"}, code: ExitUsage, stderr: "give one of --mine, --theirs, --text and --accept"},
		{name: "resolve takes one choice", args: []string{"resolve", "3", "--mine", "--accept"}, code: ExitUsage,
			stderr: "give one of --mine, --theirs, --text and --accept"},
		{name: "resolve needs a number", args: []string{"resolve", "ar-a", "--mine"}, code: ExitUsage, stderr: `"ar-a" is not a conflict number`},
		{name: "conflicts lists or shows one", args: []string{"conflicts", "3", "-n", "5"}, code: ExitUsage,
			stderr: "-n and --after list; they do not go with a conflict's number"},
		{name: "help for resolve", args: []string{"help", "resolve"}, code: ExitOK, stdout: "usage: aries resolve N --mine|--theirs|--text TEXT|-|--accept"},
		{name: "no config", args: []string{"-C", empty, "ready"}, code: ExitFailure,
			stderr: "aries: .aries.yaml not found here or in any parent directory\nfix: run aries inside a repository"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errb := runCLI(t, tc.args...)
			if code != tc.code || !strings.Contains(out, tc.stdout) && !strings.Contains(unwrap(out), tc.stdout) || !strings.Contains(errb, tc.stderr) {
				t.Fatalf("exit %d (want %d)\nstdout %q (want %q)\nstderr %q (want %q)", code, tc.code, out, tc.stdout, errb, tc.stderr)
			}
			if code != ExitOK && !strings.Contains(errb, "fix: ") && tc.stdout == "" {
				t.Fatalf("failure without a fix line: %q", errb)
			}
		})
	}
}

// --json prints a refusal as one document, {"error": {"code", "message",
// "fix", "req"}}: the shape the MCP server gives an agent, with the
// wire's one-letter keys spelled out.
func TestJSONErrorIsOneDocument(t *testing.T) {
	t.Parallel()
	code, out, errb := runCLI(t, "-C", t.TempDir(), "show", "ar-aaaa", "--json")
	if code != ExitFailure || errb != "" {
		t.Fatalf("aries show --json outside a repository: exit %d, stderr %q; want %d and nothing", code, errb, ExitFailure)
	}
	var doc map[string]map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("aries show --json printed %q: %v", out, err)
	}
	e := doc["error"]
	if e["code"] != string(proto.CodeInvalid) || e["message"] == "" || e["fix"] == "" {
		t.Errorf("aries show --json error = %v, want code %q, a message and a fix", e, proto.CodeInvalid)
	}
	keys := slices.Sorted(maps.Keys(e))
	if want := []string{"code", "fix", "message"}; !slices.Equal(keys, want) {
		t.Errorf("aries show --json error has keys %q, want %q", keys, want)
	}
}

// version --json gives the protocol as a number, as the status report
// gives its range.
func TestVersionJSON(t *testing.T) {
	t.Parallel()
	code, out, _ := runCLI(t, "version", "--json")
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != ExitOK {
		t.Fatalf("aries version --json: exit %d, %q (%v)", code, out, err)
	}
	if got, ok := doc["protocol"].(float64); !ok || got != proto.Proto {
		t.Errorf("aries version --json protocol = %#v, want the number %d", doc["protocol"], proto.Proto)
	}
}

// A build that is not a release says so, and that a server on an older
// release may refuse it, before anyone tries; --json says so in a field
// and prints nothing else. A release prints no note.
func TestVersionDevBuild(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		version, stdout, stderr string
		json                    bool
	}{
		{version: "dev", stdout: "aries dev (protocol 15, a dev build)\n",
			stderr: "aries: note: a dev build speaks the protocol of the commit it was built from, which a server on an older release may refuse; keep a released aries beside it for that server (docs/install.md, \"A dev build beside a release\")\n"},
		{version: "v0.10.0-dirty-x", stdout: "aries v0.10.0-dirty-x (protocol 15)\n"},
		{version: "(devel)", stdout: "aries (devel) (protocol 15, a dev build)\n", stderr: "aries: note: a dev build"},
		{version: "dev", json: true, stdout: `{"dev":true,"protocol":15,"version":"dev"}` + "\n"},
		{version: "v0.10.0", stdout: "aries v0.10.0 (protocol 15)\n"},
	} {
		args := []string{"version"}
		if tc.json {
			args = append(args, "--json")
		}
		var out, errb bytes.Buffer
		code := Run(t.Context(), args, Env{Stdout: &out, Stderr: &errb,
			Getenv: func(string) string { return "" }, Version: tc.version})
		if code != ExitOK || out.String() != tc.stdout || !strings.HasPrefix(errb.String(), tc.stderr) || tc.stderr == "" && errb.Len() > 0 {
			t.Errorf("aries %s with version %q: exit %d\nstdout %q (want %q)\nstderr %q (want %q)",
				strings.Join(args, " "), tc.version, code, out.String(), tc.stdout, errb.String(), tc.stderr)
		}
	}
}

// aries help lists each command once, by its name: hours, and not its
// alias log.
func TestHelpListsNamesNotAliases(t *testing.T) {
	t.Parallel()
	_, out, _ := runCLI(t, "help")
	if !strings.Contains(out, "\n  hours ") || strings.Contains(out, "\n  log ") {
		t.Errorf("aries help lists:\n%s\nwant hours and not log", out)
	}
}

func TestParseInterspersed(t *testing.T) {
	t.Parallel()
	r := &runner{}
	fs := r.newFlags("x")
	n := fs.Int("n", 0, "")
	pos, err := parse(fs, []string{"a", "-n", "3", "b", "--json", "--", "-c", "--json"}, "x")
	if err != nil {
		t.Fatal(err)
	}
	if *n != 3 || !r.json || strings.Join(pos, " ") != "a b -c --json" {
		t.Fatalf("n=%d json=%v pos=%q", *n, r.json, pos)
	}
}

func TestPriority(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]int{"0": 0, "4": 4, "P1": 1, "p2": 2} {
		if got, err := priority(in); err != nil || got != want {
			t.Errorf("priority(%q) = %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "5", "P", "12", "high"} {
		if _, err := priority(in); err == nil {
			t.Errorf("priority(%q) accepted", in)
		}
	}
}
