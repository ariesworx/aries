package server

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/store"
)

// unrecorded are the store's unexported ops, which this package cannot
// name in eventViews, each with why no event of it is ever recorded. An
// unexported op not listed here fails TestEveryStoreOpHasAView.
var unrecorded = map[string]string{
	"opOrgMemory": "the op a refusal of an organization memory write names, never an event's",
}

// storeOps reads every constant of type store.Op the store declares, by
// parsing the package, so that an op added there fails
// TestEveryStoreOpHasAView until it is classified.
func storeOps(t *testing.T) map[string]store.Op {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "store", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	ops := map[string]store.Op{}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range opsIn(file, ops) {
			t.Errorf("%s: %s", f, p)
		}
	}
	if len(ops) < 60 {
		t.Fatalf("found %d ops in internal/store, fewer than the store records; the parse is wrong", len(ops))
	}
	return ops
}

// opsIn adds to ops the exported constants of type Op file declares,
// whether typed (`OpX Op = "x"`) or converted (`OpX = Op("x")`), and
// returns what is wrong: an unexported op unrecorded does not list, or a
// constant named Op… without the type in a group of typed ops, which is a
// plain string a reader of the log would never see named.
func opsIn(file *ast.File, ops map[string]store.Op) []string {
	var problems []string
	for _, d := range file.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		typedGroup := false
		for _, spec := range g.Specs {
			if typ, ok := spec.(*ast.ValueSpec).Type.(*ast.Ident); ok && typ.Name == "Op" {
				typedGroup = true
			}
		}
		for _, spec := range g.Specs {
			vs := spec.(*ast.ValueSpec)
			typ, _ := vs.Type.(*ast.Ident)
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				v, typed, ok := opValue(vs.Values[i])
				typed = typed || (typ != nil && typ.Name == "Op")
				switch {
				case !ok:
				case !typed:
					if typedGroup && strings.HasPrefix(strings.ToLower(name.Name), "op") {
						problems = append(problems, name.Name+" is a string among typed ops: give it the type Op")
					}
				case !name.IsExported():
					if _, ok := unrecorded[name.Name]; !ok {
						problems = append(problems, "the unexported op "+name.Name+" is in neither eventViews nor unrecorded: export it and list it, or say in unrecorded why no event of it is recorded")
					}
				default:
					ops[name.Name] = store.Op(v)
				}
			}
		}
	}
	return problems
}

// opValue is the string a constant's value gives, and whether it is
// converted to Op: a literal, or Op("…").
func opValue(e ast.Expr) (v string, converted, ok bool) {
	if c, isCall := e.(*ast.CallExpr); isCall {
		fn, isIdent := c.Fun.(*ast.Ident)
		if !isIdent || fn.Name != "Op" || len(c.Args) != 1 {
			return "", false, false
		}
		e, converted = c.Args[0], true
	}
	lit, isLit := e.(*ast.BasicLit)
	if !isLit || lit.Kind != token.STRING {
		return "", false, false
	}
	v, err := strconv.Unquote(lit.Value)
	return v, converted, err == nil
}

// The parse sees every form an op takes, and reports an op a reader
// could not classify.
func TestOpsInSeesEveryForm(t *testing.T) {
	t.Parallel()
	const src = `package store
const OpTyped Op = "a.typed"
const OpConverted = Op("a.converted")
const (
	OpInGroup Op = "a.group"
	OpUntyped = "a.untyped"
)
const opHidden Op = "a.hidden"
const opOrgMemory Op = "memory.set"
const notAnOp = "x"
`
	file, err := parser.ParseFile(token.NewFileSet(), "planted.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	ops := map[string]store.Op{}
	problems := opsIn(file, ops)
	if want := map[string]store.Op{"OpTyped": "a.typed", "OpConverted": "a.converted", "OpInGroup": "a.group"}; !maps.Equal(ops, want) {
		t.Errorf("ops = %v, want %v", ops, want)
	}
	if len(problems) != 2 || !strings.Contains(problems[0], "OpUntyped") || !strings.Contains(problems[1], "opHidden") {
		t.Errorf("problems = %q, want OpUntyped's and opHidden's", problems)
	}
}

// unviewed returns the names of the ops in ops that eventViews does not
// list, sorted.
func unviewed(ops map[string]store.Op, views map[store.Op]eventView) []string {
	var out []string
	for name, op := range ops {
		if _, ok := views[op]; !ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func TestEveryStoreOpHasAView(t *testing.T) {
	t.Parallel()
	if missing := unviewed(storeOps(t), eventViews()); len(missing) > 0 {
		t.Errorf("store ops with no view in eventViews (internal/server/events_view.go): %v; list each, as viewStub unless every member, the owner or the sender may see it", missing)
	}
}

// TestEveryStoreOpHasAViewFails holds the check to failing for an op the
// list leaves out.
func TestEveryStoreOpHasAViewFails(t *testing.T) {
	t.Parallel()
	views := map[store.Op]eventView{}
	for op, v := range eventViews() {
		views[op] = v
	}
	delete(views, store.OpLockAcquire)
	if got := unviewed(storeOps(t), views); len(got) != 1 || got[0] != "OpLockAcquire" {
		t.Errorf("unviewed without lock.acquire = %v, want [OpLockAcquire]", got)
	}
}

func TestEventVisible(t *testing.T) {
	t.Parallel()
	state := func(m map[string]any) json.RawMessage {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	ev := func(op store.Op, principal string, before, after json.RawMessage) store.Event {
		return store.Event{Seq: 7, Op: op, Actor: store.Actor{Principal: principal, Session: "s1"}, Target: "ar-aaaaaaaa", Before: before, After: after}
	}
	project := state(map[string]any{"scope": "project", "rev": 1})
	user := state(map[string]any{"scope": "user", "rev": 1})
	team := state(map[string]any{"scope": "team", "rev": 1})
	org := state(map[string]any{"scope_kind": "org", "scope_id": "x", "rev": 1})
	for _, tc := range []struct {
		name   string
		e      store.Event
		caller string
		want   bool
	}{
		{"an issue's, to another member", ev(store.OpIssueUpdate, "alice", nil, nil), "bob", true},
		{"a lock's, to another member", ev(store.OpLockAcquire, "alice", nil, nil), "bob", true},
		{"a gate's", ev(store.OpGatePass, "alice", nil, nil), "bob", true},
		{"the workflow's", ev(store.OpWorkflowSet, "alice", nil, nil), "bob", true},
		{"a project memory's", ev(store.OpMemoryCreate, "alice", nil, project), "bob", true},
		{"a project memory forgotten", ev(store.OpMemoryForget, "alice", project, nil), "bob", true},
		{"a user memory's, to its owner", ev(store.OpMemoryUpdate, "alice", user, user), "alice", true},
		{"a user memory's, to another", ev(store.OpMemoryUpdate, "alice", user, user), "bob", false},
		{"a team memory's", ev(store.OpMemoryCreate, "alice", nil, team), "alice", false},
		{"an organization memory's", ev(store.OpMemoryCreate, "alice", nil, org), "alice", false},
		{"a memory's with no state", ev(store.OpMemoryPin, "alice", nil, nil), "alice", false},
		{"a message, to its sender", ev(store.OpMessageSend, "alice", nil, nil), "alice", true},
		{"a message, to another", ev(store.OpMessageSend, "alice", nil, nil), "bob", false},
		{"usage", ev(store.OpUsageAdd, "alice", nil, nil), "alice", false},
		{"a price", ev(store.OpPriceSet, "alice", nil, nil), "alice", false},
		{"a conflict's", ev(store.OpConflictPark, "alice", nil, nil), "alice", false},
		{"the clock's", ev(store.OpClockStep, "alice", nil, nil), "alice", false},
		{"an op no list names", ev(store.Op("future.op"), "alice", nil, nil), "alice", false},
	} {
		if got := eventVisible(tc.e, tc.caller); got != tc.want {
			t.Errorf("%s: eventVisible = %v, want %v", tc.name, got, tc.want)
		}
	}
}
