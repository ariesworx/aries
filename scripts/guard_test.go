package scripts_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/agentsetup"
	"github.com/ariesworx/aries/internal/guard"
)

// briefCommands are the commands the brief template tells a worker to
// run; each must stay in the template as written.
var briefCommands = []string{
	"go test -p 2 ./...",
	"scripts/gate.sh --quick --pgtest-lock",
}

// ghAPICommands are the gh api calls docs/agents.md gives for a session
// where gh pr fails (The guard, gh api), which the brief template points
// to; each must stay in that guide as written.
var ghAPICommands = []string{
	"gh api 'repos/{owner}/{repo}/pulls/12' --jq .head.sha",
	"gh api 'repos/{owner}/{repo}/pulls?head={owner}:feature/x'",
	"gh api 'repos/{owner}/{repo}/commits/{branch}/check-runs'",
	"gh api 'repos/{owner}/{repo}/rules/branches/main'",
	"gh api 'repos/{owner}/{repo}/actions/jobs/99/logs'",
	"gh api 'repos/{owner}/{repo}/actions/runs/123/jobs' --jq .jobs",
	"gh api 'repos/{owner}/{repo}/actions/jobs/456/logs'",
	"gh run view --job 456 --log-failed",
	"gh run view 123 --log-failed",
	"gh api 'repos/{owner}/{repo}/pulls' -f title='fix: x' -f base=main \\\n  -F 'head={branch}' -F body=@- < pr.md",
}

// testTierCommands are the commands AGENTS.md's Test tiers and
// CONTRIBUTING.md's short soak name.
var testTierCommands = []string{
	"go test ./scripts/",
	"scripts/gate.sh --quick",
	"go test -race -count=3 -run TestX ./internal/store/",
	"go test -race -run 'TestSoak$' ./internal/e2e",
	"deploy/docker/smoke.sh",
}

// Every command a worker is told to run is one the repository's policy
// allows in a headless run, in the environment the dispatcher gives it,
// so that a change to the brief template, AGENTS.md or
// .aries/guard.yaml that would deny a run fails here first
// (docs/design/guard.md §8, the preflight).
func TestGuardAllowsWorkersCommands(t *testing.T) {
	t.Parallel()
	top, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	top = guard.Top(top)
	b, err := os.ReadFile(filepath.Join(top, guard.File)) //nolint:gosec // the repository's own policy
	if err != nil {
		t.Fatal(err)
	}
	p, err := guard.Load(b)
	if err != nil {
		t.Fatalf("%s: %v", guard.File, err)
	}
	brief := read(t, ".aries/brief.txt")
	for _, c := range briefCommands {
		if !strings.Contains(brief, "`"+c+"`") {
			t.Errorf(".aries/brief.txt no longer says `%s`: update briefCommands", c)
		}
	}
	agents := read(t, "AGENTS.md")
	for _, c := range []string{"go test ./scripts/", "scripts/gate.sh --quick", "-count=3", "deploy/docker/smoke.sh"} {
		if !strings.Contains(agents, c) {
			t.Errorf("AGENTS.md's Test tiers no longer say %q: update testTierCommands", c)
		}
	}
	guide := read(t, "docs/agents.md")
	for _, c := range ghAPICommands {
		if !strings.Contains(guide, c) {
			t.Errorf("docs/agents.md no longer says %q: update ghAPICommands", c)
		}
	}
	env := map[string]string{"GOTOOLCHAIN": "local", "GOFLAGS": "-mod=readonly"}
	cmds := append(append(append(append([]string{}, briefCommands...), testTierCommands...), ghAPICommands...), agentsCommands(t)...)
	for _, c := range cmds {
		v := p.Decide(guard.Call{Tool: "Bash", Command: c, Cwd: top, Top: top, Getenv: func(k string) string { return env[k] }}, guard.Headless)
		if v.Answer != guard.Allow {
			t.Errorf("%s does not allow %q in a headless run: %s (%s) %s", guard.File, c, v.Answer, v.Rule, v.Reason)
		}
	}
}

// The repository's Claude Code settings allow gh only as the CI reads
// (guard.CIReads), so that no allow rule reaches a write or another
// repository; docs/agents.md gives the same rules for other projects
// (ar-s44dcoz5).
func TestSettingsAllowOnlyCIReads(t *testing.T) {
	t.Parallel()
	var settings struct {
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(read(t, ".claude/settings.json")), &settings); err != nil {
		t.Fatal(err)
	}
	for _, r := range settings.Permissions.Allow {
		if strings.HasPrefix(r, "Bash(gh") && !slices.Contains(guard.CIReads, r) {
			t.Errorf(".claude/settings.json allows %q, which is not one of guard.CIReads", r)
		}
	}
	guide := read(t, "docs/agents.md")
	for _, r := range guard.CIReads {
		if !strings.Contains(guide, `"`+r+`"`) {
			t.Errorf("docs/agents.md does not give the CI read %q", r)
		}
	}
}

// The repository's own Claude Code settings, once `aries setup
// claude-code --write` has given them the guard, hold the coarse copy of
// every deny rule .aries/guard.yaml has, so that a change to the policy
// that leaves them behind fails here (docs/design/guard.md §8, decision
// 5). The dispatcher renders its --disallowedTools from the same
// function at each launch (internal/dispatch's TestRunReadsPolicySnapshot).
func TestGuardSettingsInStep(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", guard.File))
	if err != nil {
		t.Fatal(err)
	}
	p, err := guard.Load(b)
	if err != nil {
		t.Fatalf("%s: %v", guard.File, err)
	}
	settings, err := os.ReadFile(filepath.Join("..", ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := agentsetup.DefaultEntry
	e.Deny = guard.Coarse(p)
	for _, tg := range agentsetup.Agents["claude-code"].Targets(false) {
		if tg.Kind != agentsetup.KindGuard {
			continue
		}
		hooked := len(tg.MissingHooks(settings, e)) == 0
		missing := tg.MissingDeny(settings, e)
		for _, r := range agentsetup.RetiredDeny() {
			if !slices.Contains(e.Deny, r) && strings.Contains(string(settings), strconv.Quote(r)) {
				t.Errorf(".claude/settings.json still holds %q, which would deny what the guard allows: run `aries setup claude-code --write`", r)
			}
		}
		switch {
		case hooked && len(missing) > 0:
			t.Errorf(".claude/settings.json runs the guard but lacks %d of %s's deny rules, %q first: run `aries setup claude-code --write`",
				len(missing), guard.File, missing[0])
		case !hooked && len(missing) < len(e.Deny):
			t.Errorf(".claude/settings.json holds the guard's deny rules but not its hook: run `aries setup claude-code --write`")
		}
		return
	}
	t.Fatal("Claude Code has no guard target")
}
