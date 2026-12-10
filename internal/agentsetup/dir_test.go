package agentsetup

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// An entry for one checkout (Entry.Dir, `aries setup claude-code --global
// --dir DIR`): the MCP entry, the hooks and the guard each run aries with
// -C DIR, at user scope, and remove takes them out again.
func TestEntryDir(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		dir, quoted string
	}{
		{"/home/alice/app", "/home/alice/app"},
		{"/home/alice/my app", "'/home/alice/my app'"},
		{"/home/alice/it's", `'/home/alice/it'\''s'`},
	} {
		t.Run(tc.dir, func(t *testing.T) {
			t.Parallel()
			a := Agents["claude-code"]
			e := DefaultEntry
			e.Dir, e.Deny = tc.dir, []string{"Bash(git push --force *)"}
			targets := a.DirTargets()
			var kinds []string
			for _, tg := range targets {
				kinds = append(kinds, tg.Kind.String()+" "+tg.Path)
			}
			if want := []string{"mcp .claude.json", "pointer .claude/CLAUDE.md", "hook .claude/settings.json", "guard .claude/settings.json"}; !slices.Equal(kinds, want) {
				t.Fatalf("DirTargets() = %v, want %v", kinds, want)
			}
			files := map[string][]byte{}
			for _, tg := range targets {
				out, res, err := tg.Apply(files[tg.Path], e)
				if err != nil || res != Added {
					t.Fatalf("%s Apply = %v, %v; want added", tg.Kind, res, err)
				}
				files[tg.Path] = out
			}
			var mcp struct {
				Servers map[string]struct {
					Command string            `json:"command"`
					Args    []string          `json:"args"`
					Env     map[string]string `json:"env"`
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal(files[".claude.json"], &mcp); err != nil {
				t.Fatal(err)
			}
			s, ok := mcp.Servers[ServerName]
			if !ok || s.Command != "aries" || !slices.Equal(s.Args, []string{"-C", tc.dir, "mcp"}) || s.Env[HarnessEnv] != "claude-code" || len(s.Env) != 1 {
				t.Errorf(".claude.json's %s entry = %+v, want aries -C %s mcp with %s=claude-code alone", ServerName, s, tc.dir, HarnessEnv)
			}
			settings := string(files[".claude/settings.json"])
			for _, want := range []string{
				`"command": "aries -C ` + tc.quoted + ` prime --hook"`,
				`"command": "aries -C ` + tc.quoted + ` usage --hook"`,
				`"command": "out=$(aries -C ` + tc.quoted + ` guard --hook) && case`,
				`"Bash(git push --force *)"`,
			} {
				if !strings.Contains(settings, strings.ReplaceAll(want, `\`, `\\`)) {
					t.Errorf("settings lack %s:\n%s", want, settings)
				}
			}
			if strings.Contains(settings, `"allow"`) {
				t.Errorf("settings hold a permissions allow rule:\n%s", settings)
			}
			for _, tg := range targets {
				if !tg.Registered(files[tg.Path], e) {
					t.Errorf("%s is not registered after Apply:\n%s", tg.Kind, files[tg.Path])
				}
				// The same parts for another checkout, or none, are not these.
				other := e
				other.Dir = "/home/alice/other"
				if tg.Kind != KindPointer && tg.Registered(files[tg.Path], other) {
					t.Errorf("%s is registered for another checkout", tg.Kind)
				}
			}
			for _, tg := range slices.Backward(targets) {
				out, res, err := tg.Remove(files[tg.Path], e)
				if err != nil || res != Removed {
					t.Fatalf("%s Remove = %v, %v; want removed", tg.Kind, res, err)
				}
				files[tg.Path] = out
			}
			// The deny rules stay: in the person's own settings, setup
			// cannot tell them from the person's (TestGuardUserScopeKeepsDeny).
			if left := string(files[".claude/settings.json"]); strings.Contains(left, "aries") || !strings.Contains(left, "git push") {
				t.Errorf("settings after Remove = \n%s\nwant aries's hooks out and the deny rules kept", left)
			}
		})
	}
}

// A hook without -C and one with it are the same hook of Aries's: setup
// with --dir replaces a --global hook that has none, and the reverse, so
// a session never primes twice from one settings file.
func TestEntryDirReplacesHook(t *testing.T) {
	t.Parallel()
	a := Agents["claude-code"]
	hook := a.DirTargets()[2]
	plain, _, err := applyHooks(a.hooks, nil, DefaultEntry, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	e := DefaultEntry
	e.Dir = "/home/alice/app"
	out, res, err := hook.Apply(plain, e)
	if err != nil || res != Updated || strings.Count(string(out), "prime --hook") != 1 || !strings.Contains(string(out), "aries -C /home/alice/app prime --hook") {
		t.Errorf("Apply with Dir over a hook without -C = %v, %v:\n%s\nwant the one hook updated", res, err, out)
	}
	back, res, err := hook.Apply(out, DefaultEntry)
	if err != nil || res != Updated || strings.Contains(string(back), "-C") {
		t.Errorf("Apply without Dir over a hook with -C = %v, %v:\n%s\nwant the one hook updated", res, err, back)
	}
}

// At user scope (`--global --dir`), the deny rules in the person's own
// settings are theirs: setup adds the policy's, but never takes one out,
// neither a rule an earlier aries retired nor, on remove, one that reads
// like the policy's, since setup cannot tell its own from the person's.
func TestGuardUserScopeKeepsDeny(t *testing.T) {
	t.Parallel()
	a := Agents["claude-code"]
	guardTarget := a.DirTargets()[3]
	e := DefaultEntry
	e.Dir, e.Deny = "/home/alice/app", []string{"Bash(gh pr merge *)", "Bash(git push --force *)"}
	mine := `{"permissions": {"deny": ["Bash(gh api *)", "Bash(gh pr merge *)"]}}`
	out, _, err := guardTarget.Apply([]byte(mine), e)
	if err != nil {
		t.Fatal(err)
	}
	have, err := denyRules(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Bash(gh api *)", "Bash(gh pr merge *)", "Bash(git push --force *)"}; !slices.Equal(have, want) {
		t.Errorf("Apply at user scope over %s: deny = %v, want %v", mine, have, want)
	}
	back, res, err := guardTarget.Remove(out, e)
	if err != nil || res != Removed {
		t.Fatalf("Remove at user scope = %v, %v; want removed", res, err)
	}
	if strings.Contains(string(back), "guard --hook") {
		t.Errorf("Remove at user scope left the guard's hook:\n%s", back)
	}
	if left, err := denyRules(back); err != nil || !slices.Equal(left, have) {
		t.Errorf("Remove at user scope: deny = %v, %v; want it as it was, %v", left, err, have)
	}
	// In a project's settings the policy is the project's, and setup's
	// own: retired rules go, and remove takes the policy's out.
	project := a.Targets(false)[3]
	e.Dir = ""
	out, _, err = project.Apply([]byte(mine), e)
	if err != nil {
		t.Fatal(err)
	}
	if have, _ := denyRules(out); slices.Contains(have, "Bash(gh api *)") {
		t.Errorf("Apply in a project kept the retired rule: %v", have)
	}
	back, _, err = project.Remove(out, e)
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := denyRules(back); len(left) != 0 {
		t.Errorf("Remove in a project left deny %v, want none", left)
	}
}

// PrimesHere is how `aries -C DIR prime --hook` tells that DIR's own
// settings run prime at a session's start.
func TestPrimesHere(t *testing.T) {
	t.Parallel()
	a := Agents["claude-code"]
	project, _, err := applyHooks(a.hooks, nil, DefaultEntry, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	e := DefaultEntry
	e.Dir = "/home/alice/app"
	withDir, _, err := applyHooks(a.hooks, nil, e, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	e.Dir = "/home/alice/my app"
	quoted, _, err := applyHooks(a.hooks, nil, e, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	usageOnly := `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "aries usage --hook"}]}]}}`
	for _, tc := range []struct {
		name    string
		content string
		dir     string
		want    bool
	}{
		{"the project's hooks", string(project), "/home/alice/app", true},
		{"a prime hook with -C of this directory", string(withDir), "/home/alice/app", true},
		{"a prime hook with -C of this directory, quoted", string(quoted), "/home/alice/my app", true},
		{"a prime hook with -C of another directory", string(withDir), "/home/alice/other", false},
		{"usage hooks alone", usageOnly, "/home/alice/app", false},
		{"a person's own hook", `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "make prime"}]}]}}`, "/home/alice/app", false},
		{"no file", "", "/home/alice/app", false},
		{"not JSON", "{", "/home/alice/app", false},
	} {
		if got := a.PrimesHere([]byte(tc.content), tc.dir); got != tc.want {
			t.Errorf("PrimesHere(%s, %s) = %v, want %v", tc.name, tc.dir, got, tc.want)
		}
	}
	for _, tc := range []struct {
		name    string
		content []byte
		want    []string
	}{
		{"the project's hooks", project, []string{""}},
		{"-C, quoted", quoted, []string{"/home/alice/my app"}},
		{"usage hooks alone", []byte(usageOnly), nil},
	} {
		if got := a.PrimeDirs(tc.content, DefaultEntry); !slices.Equal(got, tc.want) {
			t.Errorf("PrimeDirs(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}
