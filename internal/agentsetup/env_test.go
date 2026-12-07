package agentsetup

import (
	"strings"
	"testing"
)

// Setup sets ARIES_AGENT in Codex's [shell_environment_policy.set]
// table, beside what the person keeps there, and takes it out again.
func TestAgentEnv(t *testing.T) {
	t.Parallel()
	const set = "[shell_environment_policy.set]\n"
	const mine = `ARIES_AGENT = "codex"` + "\n"
	tests := []struct {
		name, in, want string
		res            Result
	}{
		{"a new file", "", set + mine, Added},
		{"after the rest", "model = \"o4\"\n", "model = \"o4\"\n\n" + set + mine, Added},
		{"after the rest, which ends in no newline", "model = \"o4\"", "model = \"o4\"\n\n" + set + mine, Added},
		{"beside the policy's other keys", "[shell_environment_policy]\ninherit = \"core\"\n",
			"[shell_environment_policy]\ninherit = \"core\"\n\n" + set + mine, Added},
		{"into the person's table", set + "FOO = \"bar\" # theirs\n\n[other]\nx = 1\n",
			set + "FOO = \"bar\" # theirs\n" + mine + "\n[other]\nx = 1\n", Added},
		{"into an empty table at the end", "x = 1\n" + set, "x = 1\n" + set + mine, Added},
		{"another value replaced", set + "ARIES_AGENT = \"other\"\nFOO = \"bar\"\n", set + mine + "FOO = \"bar\"\n", Updated},
		{"a trailing comment kept", set + "ARIES_AGENT = \"mine\" # keep\n", set + "ARIES_AGENT = \"codex\" # keep\n", Updated},
		{"a literal string read", set + "ARIES_AGENT = 'codex'\n", set + "ARIES_AGENT = 'codex'\n", Unchanged},
		{"already there", "x = 1\n\n" + set + mine, "x = 1\n\n" + set + mine, Unchanged},
		{"already there, with a comment", set + "ARIES_AGENT = \"codex\" # ours\n", set + "ARIES_AGENT = \"codex\" # ours\n", Unchanged},
		{"a CRLF file", "x = 1\r\n", "x = 1\r\n\r\n[shell_environment_policy.set]\r\nARIES_AGENT = \"codex\"\r\n", Added},
		{"into a CRLF table", "[shell_environment_policy.set]\r\nFOO = \"bar\"\r\n",
			"[shell_environment_policy.set]\r\nFOO = \"bar\"\r\nARIES_AGENT = \"codex\"\r\n", Added},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, res, err := applyAgentEnv([]byte(tc.in), "codex")
			if err != nil || string(out) != tc.want || res != tc.res {
				t.Fatalf("apply = %q, %v, %v; want %q, %v", out, res, err, tc.want, tc.res)
			}
			if _, err := scanTOML(out); err != nil {
				t.Fatalf("apply wrote TOML the scanner refuses: %v\n%s", err, out)
			}
			again, res, err := applyAgentEnv(out, "codex")
			if err != nil || string(again) != string(out) || res != Unchanged {
				t.Fatalf("apply again = %q, %v, %v; want it unchanged", again, res, err)
			}
		})
	}
}

func TestAgentEnvRemove(t *testing.T) {
	t.Parallel()
	const set = "[shell_environment_policy.set]\n"
	const mine = `ARIES_AGENT = "codex"` + "\n"
	tests := []struct {
		name, in, want string
		res            Result
	}{
		{"none there", "x = 1\n", "x = 1\n", Unchanged},
		{"the table setup made, at the end", "x = 1\n\n" + set + mine, "x = 1\n", Removed},
		{"the table setup made, between others", "[a]\nx = 1\n\n" + set + mine + "\n[b]\ny = 2\n", "[a]\nx = 1\n\n[b]\ny = 2\n", Removed},
		{"the person's keys kept", set + "FOO = \"bar\"\n" + mine, set + "FOO = \"bar\"\n", Removed},
		{"the person's comment kept", set + "# mine\n" + mine, set + "# mine\n", Removed},
		{"all of it", set + mine, "", Removed},
		{"with its trailing comment", "x = 1\n\n" + set + "ARIES_AGENT = \"codex\" # ours\n", "x = 1\n", Removed},
		{"remove keeps a person's own ARIES_AGENT", set + "ARIES_AGENT = \"mine\"\n", set + "ARIES_AGENT = \"mine\"\n", Unchanged},
		{"a CRLF file keeps its line ends", "x = 1\r\n\r\n" + "[shell_environment_policy.set]\r\nARIES_AGENT = \"codex\"\r\n", "x = 1\r\n", Removed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, res, err := removeAgentEnv([]byte(tc.in), "codex")
			if err != nil || string(out) != tc.want || res != tc.res {
				t.Fatalf("remove = %q, %v, %v; want %q, %v", out, res, err, tc.want, tc.res)
			}
		})
	}
}

// A set table setup does not edit is refused, so setup prints the line
// to add by hand.
func TestAgentEnvRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ in, want string }{
		{"[shell_environment_policy]\nset = { FOO = \"bar\" }\n", "inline table or dotted keys"},
		{"shell_environment_policy.set.FOO = \"bar\"\n", "inline table or dotted keys"},
		{"shell_environment_policy = { inherit = \"core\" }\n", "inline table or dotted keys"},
		{"[shell_environment_policy.set]\nA = 1\n[shell_environment_policy.set]\nB = 2\n", "defined twice"},
		{"[[shell_environment_policy]]\ninherit = \"core\"\n", "array of tables"},
		{"[shell_environment_policy.set]\nA.B = 1\n", "inline table or dotted keys"},
		{"[shell_environment_policy.set.sub]\nA = 1\n", "[shell_environment_policy.set.sub] is a subtable"},
	} {
		if out, _, err := applyAgentEnv([]byte(tc.in), "codex"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("apply(%q) = %q, %v; want a refusal saying %q", tc.in, out, err, tc.want)
		}
		if _, _, err := removeAgentEnv([]byte(tc.in), "codex"); err == nil {
			t.Errorf("remove(%q): want a refusal", tc.in)
		}
	}
}

// Only Codex has a static environment setup edits; every other harness
// sets a session id or a marker of its own, or none that aries reads.
func TestAgentEnvTargets(t *testing.T) {
	t.Parallel()
	for _, name := range Names() {
		a := Agents[name]
		for _, global := range []bool{false, true} {
			var env []string
			for _, tg := range a.Targets(global) {
				if tg.Kind == KindEnv {
					env = append(env, tg.Path)
				}
			}
			want := 0
			if name == "codex" {
				want = 1
			}
			if len(env) != want {
				t.Errorf("%s (global %v): env targets %v, want %d", name, global, env, want)
			}
		}
		if a.ShellSession != "" && a.ShellMarker != "" {
			t.Errorf("%s: both a shell session id and a marker", name)
		}
	}
	tg := Agents["codex"].Targets(false)
	snip := tg[len(tg)-1].Snippet(DefaultEntry)
	if !strings.Contains(snip, "[shell_environment_policy.set]") || !strings.Contains(snip, `ARIES_AGENT = "codex"`) {
		t.Errorf("codex env snippet = %q", snip)
	}
}
