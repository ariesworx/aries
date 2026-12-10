package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/agentsetup"
	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/guard"
	"github.com/ariesworx/aries/internal/safetext"
)

// programTimeout bounds a program doctor runs.
const programTimeout = 15 * time.Second

// setUp is the fix for an entry or a hook the harness does not read.
func setUp(harness string) Fix {
	return person(Restart, "run aries setup %s --write in the checkout; start sessions there", harness)
}

// globalDir is the fix that has every Claude Code session serve the
// checkout dir, wherever it starts (docs/design/setup.md §6).
func globalDir(dir string) Fix {
	return person(Restart, "run aries setup claude-code --global --dir %q --write", dir)
}

// dirs are the directories whose project files the harness reads: the
// one the session started in and, when that is inside a checkout, the
// checkout's top.
func (st *state) dirs() []string {
	out := []string{st.in.Cwd}
	if top := guard.Top(st.in.Cwd); top != "" && top != st.in.Cwd {
		out = append(out, top)
	}
	return out
}

// home is the home directory, or "".
func (st *state) home() string {
	h, err := st.in.Home()
	if err != nil {
		return ""
	}
	return h
}

// show is path as a person in the session reads it: relative to the
// directory the session started in, for a file under it, else with ~ for
// the home directory.
func (st *state) show(path string) string {
	if c := st.in.Cwd; c != "" {
		if rel, ok := strings.CutPrefix(path, filepath.Clean(c)+string(filepath.Separator)); ok {
			return rel
		}
	}
	if h := st.home(); h != "" {
		if rel, ok := strings.CutPrefix(path, h+string(filepath.Separator)); ok {
			return "~" + string(filepath.Separator) + rel
		}
	}
	return path
}

// maxSettings bounds a harness's file doctor reads; ~/.claude.json
// grows with every project Claude Code opens.
const maxSettings = 32 << 20

// read returns a file's contents, and whether it could be read.
func read(path string) ([]byte, bool) {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxSettings {
		return nil, false
	}
	b, err := os.ReadFile(path) //nolint:gosec // a harness's own settings file
	return b, err == nil
}

// entry is one definition of aries that the harness reads: the file it
// is in, its scope, and the directory its -C names, if any.
type entry struct{ path, scope, dir string }

// describe says where an entry is, as a person names it.
func (st *state) describe(e entry) string {
	if e.scope == "project" {
		return "in " + safetext.From(e.path).Quote()
	}
	return "at " + e.scope + " scope"
}

// claudeProjects is the per-project part of ~/.claude.json that doctor
// reads: the local scope's servers and the answers to the approval of a
// project's .mcp.json.
type claudeProject struct {
	MCPServers json.RawMessage `json:"mcpServers"`
	Enabled    []string        `json:"enabledMcpjsonServers"`
	Disabled   []string        `json:"disabledMcpjsonServers"`
	EnableAll  bool            `json:"enableAllProjectMcpServers"`
}

// claudeJSON reads ~/.claude.json: its own bytes, and the projects' parts
// for the directories the session reads.
func (st *state) claudeJSON() (string, []byte, []claudeProject) {
	path := filepath.Join(st.home(), ".claude.json")
	b, ok := read(path)
	if !ok {
		return path, nil, nil
	}
	var doc struct {
		Projects map[string]claudeProject `json:"projects"`
	}
	_ = json.Unmarshal(b, &doc) // a file that does not parse defines nothing
	var out []claudeProject
	for _, d := range st.dirs() {
		if p, ok := doc.Projects[d]; ok {
			out = append(out, p)
		}
	}
	return path, b, out
}

// entries finds the aries entries Claude Code reads from the session's
// directory: user scope and local scope in ~/.claude.json, then each
// project's .mcp.json.
func (st *state) claudeEntries() []entry {
	cc := agentsetup.Agents["claude-code"]
	var out []entry
	path, b, projects := st.claudeJSON()
	if b != nil {
		if dir, ok := cc.ProjectDir(b, agentsetup.ServerName); ok {
			out = append(out, entry{path, "user", dir})
		}
		for _, p := range projects {
			if dir, ok := cc.ProjectDir([]byte(`{"mcpServers":`+string(bytes.TrimSpace(orNull(p.MCPServers)))+`}`), agentsetup.ServerName); ok {
				out = append(out, entry{path, "local", dir})
			}
		}
	}
	for _, d := range st.dirs() {
		p := filepath.Join(d, cc.Project)
		if b, ok := read(p); ok {
			if dir, ok := cc.ProjectDir(b, agentsetup.ServerName); ok {
				out = append(out, entry{p, "project", dir})
			}
		}
	}
	return out
}

func orNull(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("null")
	}
	return b
}

// inCheckout reports whether the session's directory finds a config of
// its own, so that an entry without -C works there.
func (st *state) inCheckout() bool {
	_, s, _ := client.FindConfig(st.in.Cwd)
	return s.Found != ""
}

func stepMCP(_ context.Context, st *state) Result {
	h := st.files()
	a, ok := agentsetup.Agents[h]
	switch {
	case !ok:
		return Result{Status: Note, Found: "aries does not know where " + title(h) + " keeps its MCP servers"}
	case a.Desktop:
		return st.desktopMCP(a)
	case a.ManualMCP():
		return Result{Status: Note, Found: a.Title + " keeps its MCP servers in its own settings, which aries does not read"}
	}
	found := st.entries(a)
	if len(found) == 0 {
		return Result{Status: Fail, Found: fmt.Sprintf("no aries entry %s reads from %s", a.Title, safetext.From(st.in.Cwd)), Fixes: fixes(setUp(h))}
	}
	if !st.inCheckout() {
		works := slices.DeleteFunc(slices.Clone(found), func(e entry) bool { return e.dir == "" })
		if len(works) == 0 {
			r := Result{Status: Fail, Found: fmt.Sprintf("aries is defined %s without -C, and %s has no %s above it", st.describe(found[0]), safetext.From(st.in.Cwd), client.ConfigFile),
				Fixes: fixes(person(Restart, "start sessions in the checkout, or have the entry pass -C and the checkout's path"))}
			if h == "claude-code" {
				r.Fixes = append(r.Fixes, person(Restart, "run aries setup claude-code --global --dir CHECKOUT --write, CHECKOUT the checkout's path"))
			}
			return r
		}
		found = works
	}
	var where []string
	for _, e := range found {
		where = append(where, st.describe(e))
	}
	if len(found) > 1 && h == "claude-code" {
		// The warning leads: the places may be long paths.
		return Result{Status: Note, Found: `Claude Code warns "Conflicting scopes", which is harmless: aries is defined ` + strings.Join(where, " and ")}
	}
	return Result{Status: OK, Found: "aries is defined " + strings.Join(where, " and ")}
}

// entries finds the aries entries harness a reads from the session's
// directory, in the files setup writes for it.
func (st *state) entries(a agentsetup.Agent) []entry {
	if a.Name == "claude-code" {
		return st.claudeEntries()
	}
	return st.otherEntries(a)
}

// otherEntries finds the aries entries of a harness other than Claude
// Code in the files setup writes for it.
func (st *state) otherEntries(a agentsetup.Agent) []entry {
	var out []entry
	for _, global := range []bool{false, true} {
		bases := st.dirs()
		scope := "project"
		if global {
			bases, scope = []string{st.home()}, "user"
		}
		for _, t := range a.Targets(global) {
			if t.Kind != agentsetup.KindMCP {
				continue
			}
			for _, base := range bases {
				p := filepath.Join(base, filepath.FromSlash(t.Path))
				b, ok := read(p)
				if !ok {
					continue
				}
				if strings.HasSuffix(p, ".toml") {
					// Codex's TOML: an entry's table; its -C is not read.
					if bytes.Contains(b, []byte("[mcp_servers."+agentsetup.ServerName+"]")) {
						out = append(out, entry{p, scope, "-"})
					}
				} else if dir, ok := a.ProjectDir(b, agentsetup.ServerName); ok {
					out = append(out, entry{p, scope, dir})
				}
			}
		}
	}
	return out
}

// desktopMCP finds a desktop app's entry for the checkout.
func (st *state) desktopMCP(a agentsetup.Agent) Result {
	path, err := a.ConfigPath(st.in.GOOS, st.home(), st.in.Getenv("APPDATA"))
	if err != nil {
		return Result{Status: Note, Found: a.Title + " does not run here"}
	}
	key := agentsetup.ServerKey(st.checkout())
	if b, ok := read(path); ok {
		if _, ok := a.ProjectDir(b, key); ok {
			return Result{Status: OK, Found: fmt.Sprintf("%s is defined in %s", safetext.From(key), safetext.From(st.show(path)))}
		}
	}
	return Result{Status: Fail, Found: fmt.Sprintf("no %s entry in %s", safetext.From(key), safetext.From(st.show(path))), Fixes: fixes(setUp(a.Name))}
}

func stepApproval(_ context.Context, st *state) Result {
	h := st.files()
	if h != "claude-code" {
		if a, ok := agentsetup.Agents[h]; ok && a.Note != "" {
			return Result{Status: Note, Found: a.Note}
		}
		return Result{Status: Note, Found: "no record of an approval is read for " + title(h)}
	}
	var project string
	for _, e := range st.claudeEntries() {
		if e.scope == "project" {
			project = e.path
			break
		}
	}
	if project == "" {
		return Result{Status: Note, Found: "nothing to approve: aries is in no .mcp.json here"}
	}
	path, _, projects := st.claudeJSON()
	for _, p := range projects {
		if slices.Contains(p.Disabled, agentsetup.ServerName) {
			return Result{Status: Warn, Found: fmt.Sprintf("aries in %s is turned off for this project in %s", safetext.From(project), safetext.From(st.show(path))),
				Fixes: fixes(person(Restart, "turn it on: approve it when Claude Code asks, or enable it with /mcp"))}
		}
	}
	for _, p := range projects {
		if p.EnableAll || slices.Contains(p.Enabled, agentsetup.ServerName) {
			return Result{Status: OK, Found: fmt.Sprintf("aries in %s is approved in %s", safetext.From(project), safetext.From(st.show(path)))}
		}
	}
	return Result{Status: Note, Found: fmt.Sprintf("Claude Code asks once to approve aries in %s; no answer is recorded in %s", safetext.From(project), safetext.From(st.show(path)))}
}

func stepHook(_ context.Context, st *state) Result {
	h := st.files()
	a, ok := agentsetup.Agents[h]
	if !ok {
		return Result{Status: Note, Found: "aries does not know where " + title(h) + " keeps its hooks"}
	}
	var files []string
	var target *agentsetup.Target
	for _, global := range []bool{false, true} {
		for _, t := range a.Targets(global) {
			if t.Kind != agentsetup.KindHook {
				continue
			}
			target = &t
			if global {
				files = append(files, filepath.Join(st.home(), filepath.FromSlash(t.Path)))
				continue
			}
			for _, d := range st.dirs() {
				files = append(files, filepath.Join(d, filepath.FromSlash(t.Path)))
				if h == "claude-code" {
					files = append(files, filepath.Join(d, ".claude", "settings.local.json"))
				}
			}
		}
	}
	if target == nil {
		return Result{Status: Note, Found: a.Title + " runs no SessionStart hook that aries sets up"}
	}
	// The hook may run aries by name or by this aries's path, as setup's
	// --command writes it.
	ents := []agentsetup.Entry{agentsetup.DefaultEntry}
	if exe, err := st.in.Executable(); err == nil {
		ents = append(ents, agentsetup.Entry{Command: exe})
	}
	if p, err := st.in.LookPath("aries"); err == nil {
		ents = append(ents, agentsetup.Entry{Command: p})
	}
	startHook := func(b []byte, e agentsetup.Entry) bool {
		return !slices.ContainsFunc(target.MissingHooks(b, e), func(ev string) bool { return strings.EqualFold(ev, "SessionStart") })
	}
	// A hook with -C, as setup's --global --dir writes it, primes the
	// directory it names, as written (agentsetup.PrimesHere's rule).
	var other, otherFile string
	for _, f := range files {
		b, ok := read(f)
		if !ok {
			continue
		}
		if slices.ContainsFunc(ents, func(e agentsetup.Entry) bool { return startHook(b, e) }) {
			return Result{Status: OK, Found: "the SessionStart hook runs aries prime from " + safetext.From(st.show(f)).Quote()}
		}
		for _, e := range ents {
			for _, d := range a.PrimeDirs(b, e) {
				switch {
				case d != "" && slices.Contains(st.dirs(), d):
					return Result{Status: OK, Found: "the SessionStart hook runs aries -C " + safetext.From(d).Quote() + " prime from " + safetext.From(st.show(f)).Quote()}
				case d != "" && other == "":
					other, otherFile = d, f
				}
			}
		}
	}
	if other != "" {
		fix := setUp(h)
		if h == "claude-code" {
			fix = globalDir(st.checkout())
		}
		return Result{Status: Warn, Found: fmt.Sprintf("the SessionStart hook in %s runs aries prime for %s, not this checkout, %s", safetext.From(st.show(otherFile)), safetext.From(other), safetext.From(st.checkout())),
			Fixes: fixes(fix)}
	}
	return Result{Status: Warn, Found: "no SessionStart hook runs aries prime from " + safetext.From(st.in.Cwd).Quote(), Fixes: fixes(setUp(h))}
}

// checkout is the top of the checkout the session started in, or the
// directory itself outside one.
func (st *state) checkout() string {
	if top := guard.Top(st.in.Cwd); top != "" {
		return top
	}
	return st.in.Cwd
}

func stepLoaded(_ context.Context, st *state) Result {
	tools := "mcp__aries__*"
	if a, ok := agentsetup.Agents[st.files()]; ok && a.Desktop {
		tools = "mcp__aries-NAME__*"
	}
	return Result{Status: Note, Found: "the aries tools loaded if this session lists tools named " + tools}
}

func stepGit(ctx context.Context, st *state) Result {
	get := st.in.Getenv
	// git -C fails in a directory that is not there, which config reports;
	// git's config is then read where the session started.
	dir := st.in.Dir
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		dir = st.in.Cwd
	}
	run := func(args ...string) bool {
		cctx, cancel := context.WithTimeout(ctx, programTimeout)
		defer cancel()
		return st.in.Run(cctx, "git", append([]string{"-C", dir}, args...)...) == nil
	}
	var r Result
	switch {
	case get("GIT_AUTHOR_NAME") != "" && get("GIT_AUTHOR_EMAIL") != "":
		r = Result{Status: OK, Found: "author set in the environment"}
	case st.in.Run == nil:
		r = Result{Status: Note, Found: "GIT_AUTHOR_NAME and GIT_AUTHOR_EMAIL are not both set; git's config is not read here"}
	case run("config", "user.name") && run("config", "user.email"):
		r = Result{Status: OK, Found: "author set in git's config"}
	default:
		r = Result{Status: Warn, Found: "author not set (GIT_AUTHOR_NAME and GIT_AUTHOR_EMAIL, or git's user.name and user.email)",
			Fixes: fixes(person(Restart, "set GIT_AUTHOR_NAME and GIT_AUTHOR_EMAIL, or git's user.name and user.email"))}
	}
	if !st.cloud {
		return r
	}
	for _, v := range []string{"GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		if get(v) != "" {
			r.Status = Warn
			r.Found += "; " + v + " is set, so a cloud session's signed commits match no one"
			r.Fixes = append(r.Fixes, person(Restart, "unset GIT_COMMITTER_NAME and GIT_COMMITTER_EMAIL in the environment"))
			break
		}
	}
	return r
}

func stepGh(ctx context.Context, st *state) Result {
	connect := ""
	if st.cloud {
		connect = ", or connect GitHub to the cloud environment"
	}
	if _, err := st.in.LookPath("gh"); err != nil {
		return Result{Status: Warn, Found: "gh is not on PATH", Fixes: fixes(person(Restart, "install gh%s", connect))}
	}
	if st.in.Run == nil {
		return Result{Status: Skip, Found: "(this aries runs no program here, so gh auth status is not run)"}
	}
	cctx, cancel := context.WithTimeout(ctx, programTimeout)
	defer cancel()
	if err := st.in.Run(cctx, "gh", "auth", "status"); err != nil {
		if st.cloud {
			// A cloud session reaches GitHub through its proxy, holding no
			// token gh would report.
			return Result{Status: Note, Found: "gh auth status fails here, which a cloud session's GitHub connection does not need; gh api calls may still work"}
		}
		return Result{Status: Warn, Found: "gh is on PATH and not signed in: gh auth status fails",
			Fixes: fixes(person(Restart, "run gh auth login%s", connect))}
	}
	return Result{Status: OK, Found: "gh is on PATH and signed in"}
}
