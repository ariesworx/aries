// Package modellabels reads the project's model labels, .aries/models.yaml
// (docs/design/dispatcher.md §4, As built: model labels): which label
// picks which model, in which harness, for the dispatcher's runs. The
// file is the project's, changed by pull request and held for a person
// by the merge floor; a project without one gets the built-in table,
// the three labels the dispatcher knew before the file.
package modellabels

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/ariesworx/aries/internal/lazyregexp"
)

// File is where a project keeps its labels, from the repository's top.
const File = ".aries/models.yaml"

// Version is the file's version this aries reads.
const Version = 1

// Prefix begins every model label: a label model:NAME picks NAME's model.
const Prefix = "model:"

// MaxLabels bounds the file: the table is consulted for every label of
// every ready issue on each wake.
const MaxLabels = 64

// SourceBuiltIn is the Source of the built-in table.
const SourceBuiltIn = "built-in"

// HarnessClaudeCode is the one harness the dispatcher drives today.
const HarnessClaudeCode = "claude-code"

// Harnesses are the harnesses a label may name: those the dispatcher can
// launch. Another is refused until its slice adds it.
var Harnesses = []string{HarnessClaudeCode}

var (
	// nameRE is a label's name, the part after model:.
	nameRE = lazyregexp.New(`^[a-z0-9][a-z0-9.-]{0,31}$`)
	// ModelRE is a model id the dispatcher passes to a harness as one
	// argument: no space, no leading dash, nothing a shell or a flag
	// parser would read as more than a name.
	ModelRE = lazyregexp.New(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

// Label is one model label: model:Name runs Model in Harness. Capped
// says its output counts toward the dispatcher's daily cap.
type Label struct {
	Name    string
	Harness string
	Model   string
	Capped  bool
}

// Table is a project's labels, sorted by name, and where they came from:
// File, or SourceBuiltIn.
type Table struct {
	Labels []Label
	Source string
}

// Default is the built-in table: the labels a project without the file
// gets, and the ones the dispatcher knew before it.
func Default() *Table {
	return &Table{Source: SourceBuiltIn, Labels: []Label{
		{Name: "haiku", Harness: HarnessClaudeCode, Model: "claude-haiku-5-5"},
		{Name: "opus", Harness: HarnessClaudeCode, Model: "claude-opus-5-5", Capped: true},
		{Name: "sonnet", Harness: HarnessClaudeCode, Model: "claude-sonnet-5-5"},
	}}
}

// MaxBytes bounds the file's size.
const MaxBytes = 64 << 10

type fileDoc struct {
	Version yaml.Node           `yaml:"version"`
	Labels  map[string]labelDoc `yaml:"labels"`
}

// MalformedError is a file that was read but is not the file's form: the
// fix is to correct it. Any other error of Load is reading it.
type MalformedError struct {
	Err error
}

func (e *MalformedError) Error() string { return File + ": " + e.Err.Error() }

func (e *MalformedError) Unwrap() error { return e.Err }

type labelDoc struct {
	Harness string `yaml:"harness"`
	Model   string `yaml:"model"`
	Capped  bool   `yaml:"capped"`
}

// Load reads the file at the repository's top. A missing file is the
// built-in table. One that is not a regular file (a symlink included),
// is larger than MaxBytes or cannot be read is an error naming the file;
// one that is malformed is a *MalformedError.
func Load(top string) (*Table, error) {
	path := filepath.Join(top, File)
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Default(), nil
	case err != nil:
		return nil, fmt.Errorf("%s: %w", File, err)
	case !fi.Mode().IsRegular():
		return nil, fmt.Errorf("%s: not a regular file", File)
	case fi.Size() > MaxBytes:
		return nil, fmt.Errorf("%s: larger than %d bytes", File, MaxBytes)
	}
	f, err := os.Open(path) //nolint:gosec // the repository's own file
	if err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	return Read(b, true)
}

// Read takes the file's bytes as a commit has them (the dispatcher reads
// it at the default branch, as the merge rule is read): present false is
// the built-in table; past MaxBytes it is refused, and malformed it is a
// *MalformedError.
func Read(b []byte, present bool) (*Table, error) {
	switch {
	case !present:
		return Default(), nil
	case len(b) > MaxBytes:
		return nil, fmt.Errorf("%s: larger than %d bytes", File, MaxBytes)
	}
	t, err := Parse(b)
	if err != nil {
		return nil, &MalformedError{Err: err}
	}
	return t, nil
}

// CappedIDs are the model ids of the labels marked capped, sorted, each
// once: whose output counts toward the dispatcher's daily cap, beside
// every Opus model's.
func (t *Table) CappedIDs() []string {
	var out []string
	for _, l := range t.table().Labels {
		if l.Capped && !slices.Contains(out, l.Model) {
			out = append(out, l.Model)
		}
	}
	slices.Sort(out)
	return out
}

// Parse reads a file's bytes strictly: an unknown key, a harness the
// dispatcher does not drive or a model id it would not pass is an error,
// since a table read loosely would start a model its author did not mean.
func Parse(b []byte) (*Table, error) {
	var f fileDoc
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("not the file's form: %w", err)
	}
	var more yaml.Node
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one document: the file is one document, with no ---")
	}
	v := f.Version
	switch {
	case v.Kind == 0:
		return nil, errors.New("no version: the file begins `version: 1`")
	case v.Kind != yaml.ScalarNode || v.ShortTag() != "!!int":
		return nil, fmt.Errorf("version %q: the version is a whole number, `version: %d`", v.Value, Version)
	case v.Value != strconv.Itoa(Version):
		return nil, fmt.Errorf("version %s: this aries reads version %d; upgrade aries", v.Value, Version)
	case len(f.Labels) == 0:
		return nil, errors.New("no labels: name at least one under the key labels")
	case len(f.Labels) > MaxLabels:
		return nil, fmt.Errorf("%d labels: no more than %d", len(f.Labels), MaxLabels)
	}
	t := &Table{Source: File}
	for name, d := range f.Labels {
		l := Label{Name: name, Harness: d.Harness, Model: d.Model, Capped: d.Capped}
		if err := check(l); err != nil {
			return nil, fmt.Errorf("label %q: %w", name, err)
		}
		t.Labels = append(t.Labels, l)
	}
	slices.SortFunc(t.Labels, func(a, b Label) int { return strings.Compare(a.Name, b.Name) })
	return t, nil
}

func check(l Label) error {
	switch {
	case !nameRE.MatchString(l.Name):
		return errors.New("a name is lowercase letters, digits, dots and dashes, at most 32, without the model: prefix")
	case l.Harness == "":
		return errors.New("no harness: name one of " + strings.Join(Harnesses, ", "))
	case !slices.Contains(Harnesses, l.Harness):
		return fmt.Errorf("harness %q: the dispatcher drives only %s today", l.Harness, strings.Join(Harnesses, ", "))
	case l.Model == "":
		return errors.New("no model: give the full model id the harness is started with")
	case !ModelRE.MatchString(l.Model):
		return errors.New("model: a model id is lowercase letters, digits, dots, dashes and underscores, at most 64, beginning with a letter or digit")
	}
	return nil
}

// def is the built-in table, for a nil *Table.
var def = Default()

func (t *Table) table() *Table {
	if t == nil {
		return def
	}
	return t
}

// Names are the labels' names, sorted.
func (t *Table) Names() []string {
	t = t.table()
	out := make([]string, 0, len(t.Labels))
	for _, l := range t.Labels {
		out = append(out, l.Name)
	}
	return out
}

// ByName is the label named name (without the prefix).
func (t *Table) ByName(name string) (Label, bool) {
	for _, l := range t.table().Labels {
		if l.Name == name {
			return l, true
		}
	}
	return Label{}, false
}

// Lookup reads an issue's label: isModel says it begins model:, and known
// that the table has it, whose Label is returned.
func (t *Table) Lookup(label string) (l Label, known, isModel bool) {
	name, ok := strings.CutPrefix(label, Prefix)
	if !ok {
		return Label{}, false, false
	}
	l, known = t.ByName(name)
	return l, known, true
}

// ModelID is the full model id of a label's name; anything else (a full
// id already, as a state file of an earlier run holds) is returned as it
// is.
func (t *Table) ModelID(name string) string {
	if l, ok := t.ByName(name); ok {
		return l.Model
	}
	return name
}
