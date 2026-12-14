package modellabels

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want []Label
		err  string
	}{
		{name: "two labels, sorted by name",
			in:   "version: 1\nlabels:\n  zeta: {harness: claude-code, model: example-model-2}\n  alpha: {harness: claude-code, model: example-model-1}\n",
			want: []Label{{Name: "alpha", Harness: "claude-code", Model: "example-model-1"}, {Name: "zeta", Harness: "claude-code", Model: "example-model-2"}}},
		{name: "dots in a model id", in: "version: 1\nlabels:\n  big: {harness: claude-code, model: example-4.1-mini}\n",
			want: []Label{{Name: "big", Harness: "claude-code", Model: "example-4.1-mini"}}},
		{name: "no version", in: "labels:\n  a: {harness: claude-code, model: m}\n", err: "no version"},
		{name: "a later version", in: "version: 2\nlabels:\n  a: {harness: claude-code, model: m}\n", err: "upgrade aries"},
		{name: "no labels", in: "version: 1\n", err: "no labels"},
		{name: "an unknown key", in: "version: 1\nsources: []\nlabels:\n  a: {harness: claude-code, model: m}\n", err: "sources"},
		{name: "an unknown key in a label", in: "version: 1\nlabels:\n  a: {harness: claude-code, model: m, url: x}\n", err: "url"},
		{name: "no harness", in: "version: 1\nlabels:\n  a: {model: m}\n", err: "no harness"},
		{name: "a harness not driven yet", in: "version: 1\nlabels:\n  a: {harness: codex, model: m}\n", err: `harness "codex"`},
		{name: "no model", in: "version: 1\nlabels:\n  a: {harness: claude-code}\n", err: "no model"},
		{name: "a model id with a space", in: "version: 1\nlabels:\n  a: {harness: claude-code, model: \"m --x\"}\n", err: "model"},
		{name: "a model id that is a flag", in: "version: 1\nlabels:\n  a: {harness: claude-code, model: \"-m\"}\n", err: "model"},
		{name: "a name with capitals", in: "version: 1\nlabels:\n  Big: {harness: claude-code, model: m}\n", err: `"Big"`},
		{name: "a name with the prefix", in: "version: 1\nlabels:\n  \"model:a\": {harness: claude-code, model: m}\n", err: "model:a"},
		{name: "not YAML", in: "version: [1\n", err: "line"},
		{name: "a version that is not an integer", in: "version: 1.0\nlabels:\n  a: {harness: claude-code, model: m}\n", err: "version"},
		{name: "a version that is a string", in: "version: \"1\"\nlabels:\n  a: {harness: claude-code, model: m}\n", err: "version"},
		{name: "a second document", in: "version: 1\nlabels:\n  a: {harness: claude-code, model: m}\n---\nlabels:\n  b: {harness: claude-code, model: m}\n", err: "one document"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Parse([]byte(tc.in))
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("Parse error = %v; want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.Labels, tc.want) {
				t.Errorf("Parse = %+v; want %+v", got.Labels, tc.want)
			}
			if got.Source != File {
				t.Errorf("Source = %q; want %q", got.Source, File)
			}
		})
	}
}

// Too many labels is refused: the table is read on every wake.
func TestParseCapsLabels(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("version: 1\nlabels:\n")
	for i := range MaxLabels + 1 {
		b.WriteString("  l" + strconv.Itoa(i) + ": {harness: claude-code, model: m}\n")
	}
	if _, err := Parse([]byte(b.String())); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("Parse of %d labels = %v; want a refusal", MaxLabels+1, err)
	}
}

// The built-in table is today's three labels, so a project without the
// file dispatches as before.
func TestDefault(t *testing.T) {
	t.Parallel()
	d := Default()
	if got := d.Names(); !slices.Equal(got, []string{"haiku", "opus", "sonnet"}) {
		t.Errorf("Default names = %v", got)
	}
	if d.Source != SourceBuiltIn {
		t.Errorf("Default source = %q", d.Source)
	}
	for _, l := range d.Labels {
		if l.Harness != HarnessClaudeCode || !strings.HasPrefix(l.Model, "claude-"+l.Name+"-") {
			t.Errorf("default label %+v", l)
		}
	}
}

// The repository's own file parses, and keeps the built-in labels with
// the same ids, so that this project's runs do not change model when
// the file is read instead of the defaults.
func TestRepositoryFile(t *testing.T) {
	t.Parallel()
	tb, err := Load(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if tb.Source != File {
		t.Fatalf("the repository's table came from %q", tb.Source)
	}
	for _, l := range Default().Labels {
		got, ok := tb.ByName(l.Name)
		if !ok || got != l {
			t.Errorf("the repository's file has %+v for %s; the built-in table %+v", got, l.Name, l)
		}
	}
}

func TestLoad(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tb, err := Load(dir)
	if err != nil || tb.Source != SourceBuiltIn {
		t.Fatalf("Load without the file = %+v, %v; want the built-in table", tb, err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".aries"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, File), []byte("version: 1\nlabels:\n  x: {harness: claude-code, model: example-x}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tb, err = Load(dir)
	if err != nil || tb.Source != File || !slices.Equal(tb.Names(), []string{"x"}) {
		t.Fatalf("Load = %+v, %v", tb, err)
	}
	if err := os.WriteFile(filepath.Join(dir, File), []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), File) {
		t.Fatalf("Load of a malformed file = %v; want an error naming it", err)
	}
	var malformed *MalformedError
	if _, err := Load(dir); !errors.As(err, &malformed) {
		t.Errorf("Load of a malformed file = %T; want a *MalformedError", err)
	}
	// Too large, and not a regular file: refused, and not as malformed.
	if err := os.WriteFile(filepath.Join(dir, File), []byte("version: 1\n"+strings.Repeat("#\n", MaxBytes)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("Load of a large file = %v", err)
	}
	if err := os.Remove(filepath.Join(dir, File)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere.yaml"), filepath.Join(dir, File)); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "not a regular file") || errors.As(err, &malformed) {
		t.Errorf("Load of a symlink = %v", err)
	}
}

// Read takes the file as a commit has it (the dispatcher reads it at the
// default branch): absent is the built-in table, and too large or
// malformed is refused as Load refuses it.
func TestRead(t *testing.T) {
	t.Parallel()
	if tb, err := Read(nil, false); err != nil || tb.Source != SourceBuiltIn {
		t.Errorf("Read of no file = %+v, %v; want the built-in table", tb, err)
	}
	tb, err := Read([]byte("version: 1\nlabels:\n  x: {harness: claude-code, model: example-x, capped: true}\n  y: {harness: claude-code, model: example-y}\n"), true)
	if err != nil || tb.Source != File || !slices.Equal(tb.CappedIDs(), []string{"example-x"}) {
		t.Errorf("Read = %+v, %v", tb, err)
	}
	if _, err := Read([]byte("version: 1\nlabels:\n  x: {harness: claude-code, model: example-x, capped: yes please}\n"), true); err == nil {
		t.Error("Read of capped that is not true or false did not fail")
	}
	var malformed *MalformedError
	if _, err := Read([]byte("version: 1\n"), true); !errors.As(err, &malformed) {
		t.Errorf("Read of a malformed file = %v", err)
	}
	if _, err := Read([]byte(strings.Repeat("#", MaxBytes+1)), true); err == nil || errors.As(err, &malformed) || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("Read of a large file = %v", err)
	}
	if got := Default().CappedIDs(); !slices.Equal(got, []string{"claude-opus-5-5"}) {
		t.Errorf("Default().CappedIDs() = %v; want Opus alone, as the cap was", got)
	}
}

func TestLookup(t *testing.T) {
	t.Parallel()
	tb, err := Parse([]byte("version: 1\nlabels:\n  small: {harness: claude-code, model: example-small-1}\n  big: {harness: claude-code, model: example-big-1}\n"))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		label   string
		name    string
		known   bool
		isModel bool
	}{
		{label: "model:small", name: "small", known: true, isModel: true},
		{label: "model:big", name: "big", known: true, isModel: true},
		{label: "model:huge", isModel: true},
		{label: "model:", isModel: true},
		{label: "small"},
		{label: "ui"},
	}
	for _, tc := range tests {
		l, known, isModel := tb.Lookup(tc.label)
		if l.Name != tc.name || known != tc.known || isModel != tc.isModel {
			t.Errorf("Lookup(%q) = %+v, %v, %v", tc.label, l, known, isModel)
		}
	}
	if got := tb.ModelID("big"); got != "example-big-1" {
		t.Errorf("ModelID(big) = %q", got)
	}
	if got := tb.ModelID("example-other-2"); got != "example-other-2" {
		t.Errorf("ModelID of an id = %q; want it unchanged", got)
	}
	var nilTable *Table
	if got := nilTable.ModelID("opus"); got != Default().ModelID("opus") {
		t.Errorf("a nil table's ModelID = %q; want the built-in", got)
	}
}
