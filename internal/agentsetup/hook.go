package agentsetup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/lazyregexp"
)

// The SessionStart hook runs `aries prime --hook=AGENT` (bare --hook for
// Claude Code) when a session starts, so the agent begins oriented.
// Claude Code also gets usage hooks: `aries usage --hook` on Stop,
// SubagentStop and SessionEnd sends the turn's token counts from its
// transcript. Stop and SubagentStop run async, so a slow server never
// holds up the agent; SessionEnd, which sends the session's last
// response, runs synchronously, since Claude Code waits for it as it
// exits, up to the hook's timeout (at most 60 s), and an async hook may
// not outlive the exit.
// Claude Code's form, which Codex and Junie share, nests the hook in a
// group:
//
//	{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "aries prime --hook"}]}]}}
//
// Gemini CLI uses the same nesting but matches a group's matcher to the
// session's source exactly, so it gets one group per source. Cursor and
// VS Code put the hook straight in the event's list (hookStyle.flat).
//
// A hook is Aries's when its whole command is one that setup writes:
// a single program word, bare or single-quoted as shellQuote writes it,
// naming aries or the program setup was given, then `-C DIR` or not, DIR
// one word as shellQuote writes it (Entry.Dir), then the hook's verb (prime,
// usage or guard) and --hook, with or without =AGENT, and for a style
// with a fallback, with or without ` || echo '…'`, or ` || if …; then
// echo '…'; else echo '…'; fi`, after it; and for a captured style
// (hookStyle.capture), `out=$(PROGRAM VERB --hook) && case "$out" in …
// esac`, with or without ` || { …; }` after it, whatever the braces
// hold, a person's own included. Any other
// hook, a person's compound command that ends in `aries prime --hook`
// included, is left alone.

// hookStyle is how one harness writes one of Aries's hooks.
type hookStyle struct {
	// event is the key under "hooks" that lists the event's hooks.
	event string
	// verb is the aries command the hook runs with --hook: prime, usage
	// or guard.
	verb string
	// flat puts hooks straight in the event's list, not in groups.
	flat bool
	// matchers are the groups' matchers, one group each; "" writes a
	// group without one, and a flat style has the one "". With a single
	// matcher, Aries's hook may sit in any group: the person may have
	// moved it.
	matchers []string
	// untyped hooks have no "type": "command".
	untyped bool
	// async runs the hook in the background (Claude Code's "async").
	async bool
	// timeout is written in a new hook, in the harness's unit; 0 for none.
	timeout int
	// version is written as the file's "version" when it has none.
	version int
	// own: the file is Aries's alone, deleted when Remove empties it.
	own bool
	// fallback, when set, is what the command runs after `||`, when
	// aries exits other than 0: what the harness reads instead of
	// aries's exit code.
	fallback string
	// capture keeps aries's output and prints it only when aries exits 0
	// and it is empty or one `{…}` (captureCmd); otherwise the fallback
	// runs, and nothing aries printed reaches the harness.
	capture bool
	// onFailure is written as Claude Code's "onFailure" in a new hook,
	// and in one of Aries's that has none; "" writes none.
	onFailure string
	// ownOnFailure: onFailure is setup's, not the person's: Apply
	// replaces another value, and Registered is false for a hook of
	// Aries's (ours) that has another, so --check reports it.
	ownOnFailure bool
}

var (
	// claudeHook is Claude Code's, Junie's, and with a matcher Codex's.
	claudeHook = hookStyle{event: "SessionStart", verb: "prime", matchers: []string{""}}
	// codexHook: Codex's matcher is a regex on the session's source.
	codexHook = hookStyle{event: "SessionStart", verb: "prime", matchers: []string{"startup|resume|clear|compact|fork"}}
	// geminiHook: Gemini's matcher is an exact source, and its timeout is
	// in milliseconds.
	geminiHook = hookStyle{event: "SessionStart", verb: "prime", matchers: []string{"startup", "resume", "clear"}, timeout: 15000}
	// cursorHook: Cursor's hooks are flat and untyped, under
	// sessionStart, in a file with a version.
	cursorHook = hookStyle{event: "sessionStart", verb: "prime", flat: true, matchers: []string{""}, untyped: true, timeout: 30, version: 1}
	// vscodeHook: VS Code's hooks are flat, in a file of Aries's own
	// (.github/hooks/aries.json).
	vscodeHook = hookStyle{event: "SessionStart", verb: "prime", flat: true, matchers: []string{""}, timeout: 15, own: true}
)

// UsageTimeout is the timeout setup gives Claude Code's async usage hooks
// (Stop and SubagentStop), and SessionEndTimeout its synchronous
// SessionEnd hook, which Claude Code waits for as it exits. `aries usage
// --hook` gives up before each.
const (
	UsageTimeout      = 30 * time.Second
	SessionEndTimeout = 10 * time.Second
)

// claudeUsage is Claude Code's usage hook on event: async, in the
// background, so the turn does not wait on the server, or synchronous
// with a shorter timeout. Timeouts are in seconds. A group without a
// matcher runs for every subagent type and session end reason.
func claudeUsage(event string, async bool, timeout time.Duration) hookStyle {
	return hookStyle{event: event, verb: "usage", matchers: []string{""}, async: async, timeout: int(timeout / time.Second)}
}

// claudeHooks are Claude Code's: prime at session start, and usage at
// the end of each turn, each subagent and the session.
var claudeHooks = []hookStyle{claudeHook, claudeUsage("Stop", true, UsageTimeout),
	claudeUsage("SubagentStop", true, UsageTimeout), claudeUsage("SessionEnd", false, SessionEndTimeout)}

var (
	// shellSafe matches a word the shell reads as itself, which
	// shellQuote leaves bare.
	shellSafe = lazyregexp.New(`^[A-Za-z0-9_./:@%+=,-]+$`)
	// hookCmd splits a hook's command into its program, one word as
	// shellQuote writes it, the directory after -C, one such word, if
	// there, its verb, and any fallback after it.
	hookCmd = lazyregexp.New(`^([A-Za-z0-9_./:@%+=,-]+|'(?:[^']|'\\'')*')(?: -C ([A-Za-z0-9_./:@%+=,-]+|'(?:[^']|'\\'')*'))? (prime|usage|guard) --hook(?:=[a-z][a-z-]*)?( \|\| (?:echo '[^']*'|if [^']*; then echo '[^']*'; else echo '[^']*'; fi))?$`)
	// hookCaptureCmd splits a captured hook's command (captureCmd) into
	// its program, -C's directory and verb, as hookCmd does; any fallback
	// in braces may follow.
	hookCaptureCmd = lazyregexp.New(`^out=\$\(([A-Za-z0-9_./:@%+=,-]+|'(?:[^']|'\\'')*')(?: -C ([A-Za-z0-9_./:@%+=,-]+|'(?:[^']|'\\'')*'))? (prime|usage|guard) --hook(?:=[a-z][a-z-]*)?\) && case "\$out" in .* esac( \|\| \{ .*; \})?$`)
)

// captureCmd is a captured hook's command for cmd: aries's output is
// printed only when it exits 0 and the output is empty or starts with
// `{` and ends with `}`; else the command fails, and the fallback after
// it runs. Claude Code lets a call go on when a hook exits 0 having
// printed what is not JSON, and does not document onFailure as covering
// that, so output cut short or followed by more never reaches it.
func captureCmd(cmd string) string {
	return `out=$(` + cmd + `) && case "$out" in ""|"{"*"}") printf '%s\n' "$out";; *) false;; esac`
}

// captureObjectCmd is captureCmd for a harness that blocks output that
// is not one JSON object. Empty output fails, and the fallback runs.
func captureObjectCmd(cmd string) string {
	return `out=$(` + cmd + `) && case "$out" in "{"*"}") printf '%s\n' "$out";; *) false;; esac`
}

// ShellQuote quotes s as one word for a POSIX shell, as setup writes a
// hook's program and -C's directory.
func ShellQuote(s string) string { return shellQuote(s) }

// shellQuote quotes s for the POSIX shell the harness runs hooks with.
func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// HookCommand is the command the harness's SessionStart hook runs: e's
// program, quoted for the shell, then prime --hook=harness, or bare
// --hook for Claude Code, which aries prime reads as claude-code.
func HookCommand(e Entry, harness string) string {
	return hookStyle{verb: "prime"}.command(e, harness)
}

// command is the command the hook runs: e's program, quoted for the
// shell, then -C and e's Dir when it has one, then the style's verb and
// --hook=harness, or bare --hook for Claude Code, then the style's
// fallback.
func (s hookStyle) command(e Entry, harness string) string {
	cmd := shellQuote(e.Command)
	if e.Dir != "" {
		cmd += " -C " + shellQuote(e.Dir)
	}
	cmd += " " + s.verb + " --hook"
	if harness != "claude-code" {
		cmd += "=" + harness
	}
	if s.capture {
		// Cursor's guard is flat. Its permission hooks block output that
		// is not one JSON object, so empty output is a failure and the
		// fallback runs. Claude Code's capture keeps an empty decision.
		if s.cursorGuard() {
			cmd = captureObjectCmd(cmd)
		} else {
			cmd = captureCmd(cmd)
		}
	}
	if s.fallback != "" {
		cmd += " || " + s.fallback
	}
	return cmd
}

// HookOutput is the SessionStart hook's stdout document, carrying
// context for the session: Cursor's own shape, else Claude Code's, which
// the others share.
func (a Agent) HookOutput(context string) any {
	return a.HookOutputEnv(context, nil)
}

// HookOutputEnv is HookOutput with env for the shell commands the
// session then runs. Cursor's sessionStart document has an env object;
// the others have nowhere to put one, so env is ignored for them. An
// empty env leaves the document as HookOutput prints it.
func (a Agent) HookOutputEnv(context string, env map[string]string) any {
	if len(a.hooks) > 0 && a.hooks[0].event == "sessionStart" {
		if len(env) == 0 {
			return map[string]string{"additional_context": context}
		}
		return map[string]any{"additional_context": context, "env": env}
	}
	return map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName": "SessionStart", "additionalContext": context}}
}

// Hooks lists the agents setup writes a hook for, sorted: the values
// `aries prime --hook=` takes.
func Hooks() []string {
	var out []string
	for _, n := range Names() {
		if a := Agents[n]; a.Hook != "" || a.GlobalHook != "" {
			out = append(out, n)
		}
	}
	return out
}

// UsageHooks lists the agents setup writes usage hooks for, sorted: the
// values `aries usage --hook=` takes.
func UsageHooks() []string {
	var out []string
	for _, n := range Names() {
		if slices.ContainsFunc(Agents[n].hooks, func(s hookStyle) bool { return s.verb == "usage" }) {
			out = append(out, n)
		}
	}
	return out
}

// program is a command's program name, without directory, quotes or .exe.
func program(cmd string) string {
	if len(cmd) >= 2 && cmd[0] == '\'' {
		cmd = strings.ReplaceAll(cmd[1:len(cmd)-1], `'\''`, "'")
	}
	if i := strings.LastIndexAny(cmd, `/\`); i >= 0 {
		cmd = cmd[i+1:]
	}
	return strings.TrimSuffix(strings.ToLower(cmd), ".exe")
}

// hookParts reads a hook's type and command; ok is false when it is not
// a command hook.
func hookParts(h object) (cmd string, ok bool) {
	if raw, has := h.get("type"); has {
		var typ string
		if json.Unmarshal(raw, &typ) != nil || typ != "command" {
			return "", false
		}
	}
	raw, has := h.get("command")
	if !has || json.Unmarshal(raw, &cmd) != nil {
		return "", false
	}
	return cmd, true
}

// ours reports whether h is this style's Aries hook: it runs exactly
// s.command(e, harness), or one program word as shellQuote writes it,
// naming aries or e's program, then s.verb --hook with or without =AGENT,
// and, for a style with a fallback, with or without one of any wording.
// It takes any -C, so that setup replaces or removes its hook whichever
// checkout it named.
func (s hookStyle) ours(h object, e Entry, harness string) bool {
	_, ok := s.ourDir(h, e, harness)
	return ok
}

// ourDir reports whether h is this style's Aries hook, as ours does, and
// the directory it gives -C, unquoted; "" without -C.
func (s hookStyle) ourDir(h object, e Entry, harness string) (string, bool) {
	cmd, ok := hookParts(h)
	if !ok {
		return "", false
	}
	if cmd == s.command(e, harness) {
		return e.Dir, true
	}
	m := hookCmd.FindStringSubmatch(cmd)
	if m == nil && s.capture {
		m = hookCaptureCmd.FindStringSubmatch(cmd)
	}
	if m == nil || m[3] != s.verb || m[4] != "" && s.fallback == "" ||
		program(m[1]) != "aries" && program(m[1]) != program(e.Command) {
		return "", false
	}
	return shellUnquote(m[2]), true
}

// shellUnquote is the word shellQuote wrote as w.
func shellUnquote(w string) string {
	if len(w) >= 2 && w[0] == '\'' {
		return strings.ReplaceAll(w[1:len(w)-1], `'\''`, "'")
	}
	return w
}

// exact reports whether h runs exactly the command setup writes, async
// or not as setup writes it, and with setup's onFailure where that is
// setup's (ownOnFailure). Its timeout is the person's to change.
func (s hookStyle) exact(h object, e Entry, harness string) bool {
	cmd, ok := hookParts(h)
	if s.ownOnFailure {
		var v string
		if raw, has := h.get("onFailure"); !has || json.Unmarshal(raw, &v) != nil || v != s.onFailure {
			return false
		}
	}
	if s.cursorGuard() && !cursorGuardExact(h, s.flatMatcher()) {
		return false
	}
	return ok && cmd == s.command(e, harness) && async(h) == s.async
}

// cursorGuard reports a Cursor guard hook: flat, verb guard. It is the
// only flat guard, so the Cursor-only keys (failClosed, a per-hook
// matcher) hang off that without a field of their own. A field would
// grow every hook value, and initialization is at its bound
// (cmd/aries TestInitAllocations).
func (s hookStyle) cursorGuard() bool { return s.verb == "guard" && s.flat }

// flatMatcher is the matcher written on a flat hook. "" matches every
// call and is not written. A non-empty one is the style's only matcher.
func (s hookStyle) flatMatcher() string {
	if len(s.matchers) == 1 {
		return s.matchers[0]
	}
	return ""
}

// cursorGuardExact reports whether h has Cursor's failClosed and the
// style's matcher, and no other matcher. A matcher on the shell hook
// would skip commands.
func cursorGuardExact(h object, matcher string) bool {
	var b bool
	if raw, has := h.get("failClosed"); !has || json.Unmarshal(raw, &b) != nil || !b {
		return false
	}
	var got string
	if raw, has := h.get("matcher"); has && json.Unmarshal(raw, &got) != nil {
		return false
	}
	return got == matcher
}

// async reports whether h is set to run in the background.
func async(h object) bool {
	raw, ok := h.get("async")
	var b bool
	return ok && json.Unmarshal(raw, &b) == nil && b
}

// fix is h, one of this style's hooks, with the command setup writes,
// and the style's onFailure where h has none, or has another and the
// style's is setup's (ownOnFailure). A hook async where the
// style is not, or the reverse, also gets the style's async setting and
// timeout, which go together; its other keys are kept.
func (s hookStyle) fix(h object, e Entry, harness string) object {
	h = h.set("command", mustJSON(s.command(e, harness)))
	if _, ok := h.get("onFailure"); s.onFailure != "" && (!ok || s.ownOnFailure) {
		h = h.set("onFailure", mustJSON(s.onFailure))
	}
	if s.cursorGuard() {
		h = h.set("failClosed", mustJSON(true))
		if m := s.flatMatcher(); m != "" {
			h = h.set("matcher", mustJSON(m))
		} else {
			h = h.del("matcher")
		}
	}
	if async(h) == s.async {
		return h
	}
	if s.async {
		h = h.set("async", mustJSON(true))
	} else {
		h = h.del("async")
	}
	if s.timeout > 0 {
		h = h.set("timeout", mustJSON(s.timeout))
	}
	return h
}

// parseArray reads a JSON array, keeping each element as written; empty
// input is an empty array.
func parseArray(raw json.RawMessage) ([]json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '[' {
		return nil, fmt.Errorf("not a JSON array")
	}
	var a []json.RawMessage
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("not JSON: %w", err)
	}
	return a, nil
}

// marshalArray writes a compactly, each element as it was.
func marshalArray(a []json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('[')
	for i, v := range a {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(v)
	}
	b.WriteByte(']')
	return b.Bytes()
}

// hookDoc is a settings file opened down to one event's list: the
// groups, or for a flat style the hooks themselves.
type hookDoc struct {
	style       hookStyle
	root, hooks object
	list        []json.RawMessage
}

// open reads content down to the style's event list. A missing level is
// empty; a level of the wrong type is an error naming its path.
func (s hookStyle) open(content []byte) (*hookDoc, error) {
	d := &hookDoc{style: s, hooks: object{}}
	var err error
	if d.root, err = parseObject(content); err != nil {
		return nil, err
	}
	if raw, ok := d.root.get("hooks"); ok {
		if d.hooks, err = parseObject(raw); err != nil {
			return nil, fmt.Errorf("hooks: %w", err)
		}
	}
	raw, _ := d.hooks.get(s.event)
	if d.list, err = parseArray(raw); err != nil {
		return nil, fmt.Errorf("hooks.%s: %w", s.event, err)
	}
	return d, nil
}

// edit calls f on each group's matcher and hook list and keeps what it
// returns; a group f empties is dropped. A flat list is one group with
// no matcher.
func (d *hookDoc) edit(f func(matcher string, hs []json.RawMessage) ([]json.RawMessage, error)) error {
	path := "hooks." + d.style.event
	if d.style.flat {
		kept, err := f("", d.list)
		d.list = kept
		return err
	}
	var out []json.RawMessage
	for i, raw := range d.list {
		g, err := parseObject(raw)
		if err != nil {
			return fmt.Errorf("%s[%d]: %w", path, i, err)
		}
		hraw, _ := g.get("hooks")
		hs, err := parseArray(hraw)
		if err != nil {
			return fmt.Errorf("%s[%d].hooks: %w", path, i, err)
		}
		var matcher string
		if m, ok := g.get("matcher"); ok {
			_ = json.Unmarshal(m, &matcher) // not a string: matches no source of ours
		}
		kept, err := f(matcher, hs)
		if err != nil {
			return err
		}
		switch {
		case len(kept) == 0 && len(hs) > 0:
			continue
		case string(marshalArray(kept)) == string(marshalArray(hs)):
			out = append(out, raw)
		default:
			out = append(out, g.set("hooks", marshalArray(kept)).marshal())
		}
	}
	d.list = out
	return nil
}

// slot is the index in style.matchers that a group with this matcher
// fills, or -1.
func (s hookStyle) slot(matcher string) int {
	if len(s.matchers) == 1 {
		return 0
	}
	return slices.Index(s.matchers, matcher)
}

// marshal writes the list back into the document, dropping the levels
// it leaves empty, and formats it. A file of Aries's own that is left
// empty comes back nil, to be deleted.
func (d *hookDoc) marshal() ([]byte, error) {
	if len(d.list) > 0 {
		d.hooks = d.hooks.set(d.style.event, marshalArray(d.list))
	} else {
		d.hooks = d.hooks.del(d.style.event)
	}
	if len(d.hooks) > 0 {
		d.root = d.root.set("hooks", d.hooks.marshal())
	} else {
		d.root = d.root.del("hooks")
	}
	if d.style.own && len(d.root) == 0 {
		return nil, nil
	}
	return indent(d.root.marshal())
}

// entry is a new hook for e, in the style's shape.
func (s hookStyle) entry(e Entry, harness string) json.RawMessage {
	o := object{}
	if !s.untyped {
		o = o.set("type", mustJSON("command"))
	}
	o = o.set("command", mustJSON(s.command(e, harness)))
	if s.async {
		o = o.set("async", mustJSON(true))
	}
	if s.timeout > 0 {
		o = o.set("timeout", mustJSON(s.timeout))
	}
	if s.onFailure != "" {
		o = o.set("onFailure", mustJSON(s.onFailure))
	}
	if s.cursorGuard() {
		o = o.set("failClosed", mustJSON(true))
		if m := s.flatMatcher(); m != "" {
			o = o.set("matcher", mustJSON(m))
		}
	}
	return o.marshal()
}

// group is a new group holding a new hook, with matcher if it is set.
func (s hookStyle) group(matcher string, e Entry, harness string) json.RawMessage {
	g := object{}
	if matcher != "" {
		g = g.set("matcher", mustJSON(matcher))
	}
	return g.set("hooks", marshalArray([]json.RawMessage{s.entry(e, harness)})).marshal()
}

// apply puts the hook in place: it updates an existing Aries hook's
// command and async setting (fix), keeping its other keys, and adds a hook, or a group holding
// one, for each matcher that has none. A duplicate is dropped.
func (s hookStyle) apply(content []byte, e Entry, harness string) ([]byte, Result, error) {
	if s.registered(content, e, harness) {
		return content, Unchanged, nil
	}
	d, err := s.open(content)
	if err != nil {
		return nil, Unchanged, err
	}
	filled := make([]bool, len(s.matchers))
	found := false
	err = d.edit(func(matcher string, hs []json.RawMessage) ([]json.RawMessage, error) {
		out := make([]json.RawMessage, 0, len(hs))
		for _, raw := range hs {
			h, err := parseObject(raw)
			if err != nil || !s.ours(h, e, harness) {
				out = append(out, raw)
				continue
			}
			found = true
			if i := s.slot(matcher); i >= 0 && !filled[i] {
				filled[i] = true
				out = append(out, s.fix(h, e, harness).marshal())
			}
		}
		return out, nil
	})
	if err != nil {
		return nil, Unchanged, err
	}
	for i, m := range s.matchers {
		switch {
		case filled[i]:
		case s.flat:
			d.list = append(d.list, s.entry(e, harness))
		default:
			d.list = append(d.list, s.group(m, e, harness))
		}
	}
	if _, ok := d.root.get("version"); s.version > 0 && !ok {
		d.root = append(object{{"version", mustJSON(s.version)}}, d.root...)
	}
	res := Added
	if found {
		res = Updated
	}
	out, err := d.marshal()
	return out, res, err
}

// remove takes out every Aries hook, keeping the person's hooks and
// dropping the groups it empties.
func (s hookStyle) remove(content []byte, e Entry, harness string) ([]byte, Result, error) {
	d, err := s.open(content)
	if err != nil {
		return nil, Unchanged, err
	}
	found := false
	err = d.edit(func(_ string, hs []json.RawMessage) ([]json.RawMessage, error) {
		out := make([]json.RawMessage, 0, len(hs))
		for _, raw := range hs {
			if h, err := parseObject(raw); err == nil && s.ours(h, e, harness) {
				found = true
				continue
			}
			out = append(out, raw)
		}
		return out, nil
	})
	if err != nil || !found {
		return content, Unchanged, err
	}
	out, err := d.marshal()
	return out, Removed, err
}

// dirs lists the -C directory, "" for none, of each of this style's
// Aries hooks in content (ourDir), as setup writes them or not.
func (s hookStyle) dirs(content []byte, e Entry, harness string) []string {
	d, err := s.open(content)
	if err != nil {
		return nil
	}
	var out []string
	_ = d.edit(func(_ string, hs []json.RawMessage) ([]json.RawMessage, error) {
		for _, raw := range hs {
			h, err := parseObject(raw)
			if err != nil {
				continue
			}
			if c, ok := s.ourDir(h, e, harness); ok {
				out = append(out, c)
			}
		}
		return hs, nil
	}) // f never fails; a malformed group just is not ours
	return out
}

// registered reports whether every matcher's group has a hook running
// exactly s.command(e, harness).
func (s hookStyle) registered(content []byte, e Entry, harness string) bool {
	d, err := s.open(content)
	if err != nil {
		return false
	}
	filled := make([]bool, len(s.matchers))
	_ = d.edit(func(matcher string, hs []json.RawMessage) ([]json.RawMessage, error) {
		for _, raw := range hs {
			if h, err := parseObject(raw); err == nil && s.exact(h, e, harness) {
				if i := s.slot(matcher); i >= 0 {
					filled[i] = true
				}
			}
		}
		return hs, nil
	}) // f never fails; a malformed group just is not ours
	return !slices.Contains(filled, false)
}

// The functions below apply an agent's hook styles, each its own event
// in one settings file, as one target.

// applyHooks puts every style's hook in place. The result is Unchanged
// when none changed, Added when each was added, and Updated otherwise,
// as when an install from before the usage hooks gains them.
func applyHooks(styles []hookStyle, content []byte, e Entry, harness string) ([]byte, Result, error) {
	out, changed, added := content, false, true
	for _, s := range styles {
		var res Result
		var err error
		if out, res, err = s.apply(out, e, harness); err != nil {
			return nil, Unchanged, err
		}
		changed = changed || res != Unchanged
		added = added && res == Added
	}
	switch {
	case !changed:
		return content, Unchanged, nil
	case added:
		return out, Added, nil
	}
	return out, Updated, nil
}

// removeHooks takes every style's Aries hooks out; empty output means
// the file was Aries's own and may be deleted.
func removeHooks(styles []hookStyle, content []byte, e Entry, harness string) ([]byte, Result, error) {
	out, removed := content, false
	for _, s := range styles {
		var res Result
		var err error
		if out, res, err = s.remove(out, e, harness); err != nil {
			return nil, Unchanged, err
		}
		removed = removed || res == Removed
	}
	if !removed {
		return content, Unchanged, nil
	}
	return out, Removed, nil
}

// missingHooks lists the events whose hooks are not registered as setup
// writes them, in the styles' order.
func missingHooks(styles []hookStyle, content []byte, e Entry, harness string) []string {
	var out []string
	for _, s := range styles {
		if !s.registered(content, e, harness) {
			out = append(out, s.event)
		}
	}
	return out
}

// hooksSnippet is every style's hook, as a new file holding them, to
// paste by hand.
func hooksSnippet(styles []hookStyle, e Entry, harness string) string {
	b, _, err := applyHooks(styles, nil, e, harness)
	if err != nil {
		panic(fmt.Sprintf("agentsetup: hook snippet: %v", err)) // only on a programming error
	}
	return string(b)
}
