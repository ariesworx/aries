package doctor

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/gitx"
	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/offline"
	"github.com/ariesworx/aries/internal/safetext"
)

// need is one thing an agent's workflow does (docs/design/setup.md §3.4),
// with commands that each do it: a need is met when one of them runs.
type need struct {
	name string
	cmds []string
}

// needs are the agent's workflow's. A read through gh api is given in
// the form an agent types, naming the repository, and in the form the
// guard lets through a rule that denies gh api, which gh fills in from
// the checkout; the owner and repository named are an example's, since
// no rule tells one repository from another.
var needs = []need{
	{"push a branch", []string{"git push -u origin doctor-check"}},
	{"read a pull request", []string{"gh api repos/example/example/pulls/1", "gh api repos/{owner}/{repo}/pulls/1", "gh api 'repos/{owner}/{repo}/pulls/1'", "gh pr view 1"}},
	{"read CI checks", []string{"gh api repos/example/example/commits/0123abc/check-runs", "gh api repos/{owner}/{repo}/commits/0123abc/check-runs", "gh api 'repos/{owner}/{repo}/commits/0123abc/check-runs'", "gh pr checks 1"}},
	{"read a job's log", []string{"gh api repos/example/example/actions/jobs/1/logs", "gh api repos/{owner}/{repo}/actions/jobs/1/logs", "gh api 'repos/{owner}/{repo}/actions/jobs/1/logs'", "gh run view --job 1 --log"}},
	{"take a lock", []string{"aries lock acquire doctor-check"}},
}

// graphQL reports whether cmd goes through gh's GraphQL API, which a
// Claude Code cloud session refuses: gh pr and gh run, as gh's own
// commands, rather than gh api's REST.
func graphQL(cmd string) bool {
	return strings.HasPrefix(cmd, "gh pr ") || strings.HasPrefix(cmd, "gh run ")
}

// porcelain is the gh command cmd is, as a fix names it: gh pr checks.
func porcelain(cmd string) string {
	f := strings.Fields(cmd)
	return strings.Join(f[:min(len(f), 3)], " ")
}

// runnable are the commands of n this session can run at all.
func (st *state) runnable(n need) []string {
	if !st.cloud {
		return n.cmds
	}
	return slices.DeleteFunc(slices.Clone(n.cmds), graphQL)
}

func stepGuard(ctx context.Context, st *state) Result {
	if st.files() != "claude-code" {
		return Result{Status: Note, Found: "the guard is Claude Code's PreToolUse hook; " + title(st.harness) + " runs none"}
	}
	abs, err := filepath.Abs(st.in.Dir)
	top := guard.Top(abs)
	if err != nil || top == "" {
		return Result{Status: Note, Found: "not in a git repository, so no policy applies"}
	}
	base, _ := gitx.DefaultBranch(ctx, top)
	base = cmp.Or(base, "main")
	var found []string
	var fs []Fix
	// The default branch's name is origin's, and quoted.
	branch := safetext.From("origin/" + base).Quote()
	policy, src := guard.BuiltinPolicy(), "the built-in rules ("+branch+" has no "+guard.File+")"
	origin := gitx.HasRemote(ctx, top, "origin")
	b, present, err := gitx.ShowFile(ctx, top, "origin/"+base, guard.File)
	switch {
	case !origin:
		// git fetch origin would fail: there is nothing to fetch from.
		found = append(found, "this checkout has no remote named origin, so only the built-in rules apply")
		fs = append(fs, person(Restart, "add the origin remote (git remote add origin URL), or clone from it, and start a new session"))
		src = "the built-in rules"
	case err != nil:
		found = append(found, branch+" is not here, so only the built-in rules apply")
		fs = append(fs, agent("git fetch origin"), person(Restart, "start a new session after the fetch"))
		src = "the built-in rules"
	case present:
		p, err := guard.Load(b)
		if err != nil {
			// guard.Load quotes what it names of the file (yamlError).
			found = append(found, fmt.Sprintf("%s in %s does not load: %s", guard.File, branch, safetext.Line(err.Error())))
			fs = append(fs, person(Stop, "mend %s by pull request", guard.File))
			break
		}
		policy, src = p, guard.File+" in "+branch
	}
	if url, _ := guard.PushOrigin(top, st.in.Getenv); origin && url == "" {
		// The guard refuses every push then (docs/design/guard.md, As
		// built: push to the origin).
		found = append(found, "the git configuration, the checkout's or the user's, could send a push to origin somewhere else (a pushurl, a URL rewrite, an include, a worktree's own configuration, an ssh command, or submodules pushed with it), so the guard refuses git push")
		fs = append(fs, person(Restart, "remove that setting from the git configuration, and start a new session"))
	}
	if session := client.SessionFromEnv(st.in.Getenv); session != "" && !st.hasCopy(session) {
		found = append(found, "this session has no copy of the policy, which the SessionStart hook takes")
		if origin {
			fs = append(fs, agent("git fetch origin"))
		}
		fs = append(fs, person(Restart, "start a new session"))
	}
	for _, n := range needs {
		if why := st.guardNeed(policy, n, top); why != "" {
			found = append(found, why)
			fs = append(fs, person(Stop, "allow a way in %s by pull request, or have the coordinator do it", guard.File))
		}
	}
	if len(found) == 0 {
		return Result{Status: OK, Found: "policy: " + src + "; each need of an agent's workflow has an allowed way"}
	}
	return Result{Status: Warn, Found: strings.Join(found, "; "), Fixes: tidy(fs)}
}

// hasCopy reports whether the session has its copy of the policy, which
// the SessionStart hook takes and the guard reads.
func (st *state) hasCopy(session string) bool {
	data, err := offline.DataDir(st.in.GOOS, st.in.Getenv, st.in.Home)
	if err != nil {
		return false
	}
	path, err := guard.SnapshotPath(data, session)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// guardNeed says why the policy leaves need n no allowed way in this
// session, or "" when some command of it runs.
func (st *state) guardNeed(p *guard.Policy, n need, top string) string {
	var denied guard.Verdict
	for _, c := range st.runnable(n) {
		// The policy's ways, with an origin the guard trusts: whether
		// this checkout's is one is stepGuard's own finding.
		v := p.Decide(guard.Call{Tool: "Bash", Command: c, Cwd: top, Top: top, Getenv: st.in.Getenv,
			Push: "origin", PushDefault: true}, guard.Desktop)
		if v.Answer != guard.Deny {
			return ""
		}
		if denied.Rule == "" {
			denied = v
			denied.Reason = c // the command, for the rule's words
		}
	}
	msg := "no allowed way to " + n.name + " in this session"
	if denied.Rule == "" {
		return msg + ": its commands need GraphQL, which this session refuses"
	}
	rule, words := ruleOf(p, denied.Rule, denied.Reason)
	// A policy file's words are its author's, and quoted.
	who := "the guard's built-in rule"
	if strings.HasPrefix(denied.Rule, "deny ") {
		who, words = guard.File+" "+denied.Rule, safetext.From(words).Quote()
	}
	msg += ": " + who + " refuses " + words
	if !st.cloud {
		return msg
	}
	for _, c := range n.cmds {
		if pc := porcelain(c); graphQL(c) && rule.Fix != "" && strings.Contains(rule.Fix, pc) {
			return msg + ", and its fix (" + pc + ") needs GraphQL, which this session refuses"
		}
	}
	return msg
}

// ruleOf finds the deny rule named id, and the words it refuses: its
// own, or else the command's first two.
func ruleOf(p *guard.Policy, id, cmd string) (guard.Rule, string) {
	for _, r := range p.Deny {
		if r.ID() == id && len(r.Words) > 0 {
			return r, strings.Join(r.Words, " ")
		}
	}
	f := strings.Fields(cmd)
	return guard.Rule{}, strings.Join(f[:min(len(f), 2)], " ")
}

// tidy puts the agent's fixes first and drops a fix given twice.
func tidy(fs []Fix) []Fix {
	var out []Fix
	for _, f := range fs {
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	slices.SortStableFunc(out, func(a, b Fix) int {
		return cmp.Compare(boolInt(a.Who != WhoAgent), boolInt(b.Who != WhoAgent))
	})
	return out
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// denyRule is one of Claude Code's permissions.deny rules, and the file
// that holds it.
type denyRule struct{ rule, file string }

// denyRules reads permissions.deny from the settings files Claude Code
// reads from the session's directory, and the user's.
func (st *state) denyRules() []denyRule {
	var files []string
	for _, d := range st.dirs() {
		files = append(files, filepath.Join(d, ".claude", "settings.json"), filepath.Join(d, ".claude", "settings.local.json"))
	}
	if h := st.home(); h != "" {
		files = append(files, filepath.Join(h, ".claude", "settings.json"))
	}
	var out []denyRule
	for _, f := range files {
		b, ok := read(f)
		if !ok {
			continue
		}
		var doc struct {
			Permissions struct {
				Deny []string `json:"deny"`
			} `json:"permissions"`
		}
		if json.Unmarshal(b, &doc) != nil {
			continue
		}
		for _, r := range doc.Permissions.Deny {
			out = append(out, denyRule{r, f})
		}
	}
	return out
}

func stepPermissions(_ context.Context, st *state) Result {
	if st.files() != "claude-code" {
		return Result{Status: Note, Found: "permissions rules are Claude Code's; " + title(st.harness) + " has its own"}
	}
	rules := st.denyRules()
	// The needs each rule leaves with no allowed way, by rule, in the
	// order first met.
	var by []denyRule
	refused := map[denyRule][]string{}
	for _, n := range needs {
		var first *denyRule
		for _, c := range st.runnable(n) {
			i := slices.IndexFunc(rules, func(r denyRule) bool { return bashRuleMatches(r.rule, c) })
			if i < 0 {
				first = nil
				break
			}
			if first == nil {
				first = &rules[i]
			}
		}
		if first != nil {
			if _, seen := refused[*first]; !seen {
				by = append(by, *first)
			}
			refused[*first] = append(refused[*first], n.name)
		}
	}
	if len(by) == 0 {
		return Result{Status: Note, Found: "no permissions.deny rule refuses a need; the auto-mode classifier may still refuse one, with no fix"}
	}
	var found []string
	var fs []Fix
	for _, r := range by {
		// The need leads: the file may be a long path.
		rule, file := safetext.From(r.rule), safetext.From(st.show(r.file))
		found = append(found, fmt.Sprintf("no allowed way to %s in this session: %s in %s", orList(refused[r]), rule, file))
		fs = append(fs, person(Stop, "narrow or remove %s in %s, or have the coordinator do it", rule, file))
	}
	return Result{Status: Warn, Found: strings.Join(found, "; "), Fixes: tidy(fs)}
}

// orList joins items for a sentence: "a", "a or b", "a, b or c".
func orList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " or " + items[len(items)-1]
}

// bashRuleMatches reports whether a Claude Code permission rule matches
// a Bash command: Bash alone matches every one, Bash(PREFIX:*) one that
// begins with the prefix's words, and Bash(PATTERN) one the pattern,
// whose * stands for any text, matches whole.
func bashRuleMatches(rule, cmd string) bool {
	if rule == "Bash" {
		return true
	}
	pat, ok := strings.CutPrefix(rule, "Bash(")
	if !ok || !strings.HasSuffix(pat, ")") {
		return false
	}
	pat = strings.TrimSuffix(pat, ")")
	if prefix, ok := strings.CutSuffix(pat, ":*"); ok {
		return cmd == prefix || strings.HasPrefix(cmd, prefix+" ")
	}
	return glob(pat, cmd)
}

// glob reports whether s matches pat, whose * stands for any text.
func glob(pat, s string) bool {
	parts := strings.Split(pat, "*")
	if len(parts) == 1 {
		return pat == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return strings.HasSuffix(s, last)
}
