package merges

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/forge"
)

// fakeForge answers Required and Files by pull request; one it has no
// answer for fails as the forge would.
type fakeForge struct {
	checks map[int][]Check
	files  map[int][]Change
	err    map[int]error // Files' error
	down   bool
	calls  int
}

func (f *fakeForge) Open(context.Context) ([]forge.Change, error) { return nil, nil }

func (f *fakeForge) Required(_ context.Context, n int) ([]Check, error) {
	f.calls++
	if f.down {
		return nil, &forge.Unavailable{Op: "gh pr checks", Err: errors.New("HTTP 502")}
	}
	return f.checks[n], nil
}

func (f *fakeForge) Files(_ context.Context, n int) ([]Change, error) {
	f.calls++
	if err := f.err[n]; err != nil {
		return nil, err
	}
	return f.files[n], nil
}

// A change as the forge lists it becomes a pull request to classify,
// with the paths the list gave.
func TestFromChange(t *testing.T) {
	t.Parallel()
	c := forge.Change{Number: 8, URL: "https://example.com/pr/8", Title: "a", Base: "main", Branch: "fix/ar-b1b2c3d4-y", Head: "abc",
		Draft: true, Files: []forge.File{{Path: "docs/a.md"}}, Labels: []string{"x"}}
	want := PR{Number: 8, URL: "https://example.com/pr/8", Title: "a", Base: "main", Branch: "fix/ar-b1b2c3d4-y", Head: "abc",
		Draft: true, Files: []Change{{Path: "docs/a.md"}}}
	if got := FromChange(c); !reflect.DeepEqual(got, want) {
		t.Errorf("FromChange = %+v; want %+v", got, want)
	}
}

// Read joins the diff's paths to those the list gave, so that a path
// either names is classified, and records what it cannot read on the
// pull request.
func TestRead(t *testing.T) {
	t.Parallel()
	f := &fakeForge{
		checks: map[int][]Check{8: {{Name: "lint", Required: true, Conclusion: forge.Pass}, {Name: "test", Required: true, Conclusion: forge.Fail}}},
		files:  map[int][]Change{8: {{Path: "docs/a.md", Added: 1, Removed: 1}}},
		err:    map[int]error{9: errors.New("gh pr diff: exit status 1: HTTP 406: the diff exceeded the maximum number of lines")},
	}
	got, err := Read(t.Context(), f, PR{Number: 8, Files: []Change{{Path: "docs/a.md"}, {Path: "go.sum"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Checks, f.checks[8]) || got.ChecksErr != "" {
		t.Errorf("checks %+v %q", got.Checks, got.ChecksErr)
	}
	// The listed go.sum, absent from the diff, is still classified.
	if want := []Change{{Path: "docs/a.md", Added: 1, Removed: 1}, {Path: "go.sum"}}; !reflect.DeepEqual(got.Files, want) {
		t.Errorf("files %+v, want %+v", got.Files, want)
	}
	if got, err = Read(t.Context(), f, PR{Number: 9}); err != nil {
		t.Fatal(err)
	}
	if got.Checks != nil || got.ChecksErr != "" {
		t.Errorf("no required checks: %+v %q", got.Checks, got.ChecksErr)
	}
	if !strings.Contains(got.FilesErr, "maximum number of lines") {
		t.Errorf("an unreadable diff: %q", got.FilesErr)
	}
	if v := Classify(load(t, testRules), Context{Base: "main"}, got); v.Queue {
		t.Errorf("queued an unreadable pull request: %s", v)
	}
}

// Read stops at an outage rather than holding the pull request as
// unreadable: every later read would meet it too.
func TestReadOutage(t *testing.T) {
	t.Parallel()
	f := &fakeForge{down: true}
	if _, err := Read(t.Context(), f, PR{Number: 8}); !forge.IsUnavailable(err) || f.calls != 1 {
		t.Errorf("Read = %v after %d calls, want unavailable after the checks and no diff", err, f.calls)
	}
}
