package brief

import (
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/secretscan"
)

const sample = "# a comment\n" +
	"version: 3\n" +
	"\n" +
	"[headless] Headless on {id}, session {session}.\n" +
	"[desktop] Desktop on {id}.\n" +
	"{issue}\n" +
	"\n" +
	"{handwritten}\n" +
	"\n" +
	"1. Work in {worktree} on {branch}.   \n" +
	"[desktop] 2. Turn on Auto-fix.\n" +
	"[headless] 2. Say the sweep takes over.\n" +
	"\n\n"

func TestParse(t *testing.T) {
	t.Parallel()
	tp, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if tp.Version != 3 || tp.Name() != "brief@3" {
		t.Errorf("version %d, name %q", tp.Version, tp.Name())
	}
	// The hash is of the text after the header, so line endings and
	// trailing space do not change it, and the version line is not in it.
	crlf, err := Parse([]byte(strings.ReplaceAll(sample, "\n", "\r\n")))
	if err != nil {
		t.Fatal(err)
	}
	if crlf.Sum() != tp.Sum() || len(tp.Sum()) != 64 {
		t.Errorf("sums %q and %q", crlf.Sum(), tp.Sum())
	}
	other, _ := Parse([]byte(strings.Replace(sample, "Auto-fix", "Autofix", 1)))
	if other.Sum() == tp.Sum() {
		t.Error("a change of wording keeps the sum")
	}
	bumped, _ := Parse([]byte(strings.Replace(sample, "version: 3", "version: 4", 1)))
	if bumped.Sum() != tp.Sum() {
		t.Error("the version line changes the sum")
	}
}

func TestParseRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, text, want string }{
		{"empty", "", "version"},
		{"no version", "# c\nhello {id}\n", "version"},
		{"bad version", "version: one\n\nx\n", "version"},
		{"zero version", "version: 0\n\nx\n", "version"},
		{"no blank line", "version: 1\nx\n", "blank line"},
		{"no body", "version: 1\n\n", "empty"},
		{"unknown slot", "version: 1\n\nhello {name}\n", "{name}"},
		{"unknown tag", "version: 1\n\n[codex] hello\n", "[codex]"},
		{"unknown second tag", "version: 1\n\n[headless] [bitbucket] hello\n", "[bitbucket]"},
		{"misspelled second tag", "version: 1\n\n[desktop] [gihtub] hello\n", "[gihtub]"},
		{"misspelled gitlab", "version: 1\n\n[gitlba] hello\n", "[gitlba]"},
		{"two harness tags", "version: 1\n\n[headless] [desktop] hello\n", "one harness tag"},
		{"two forge tags", "version: 1\n\n[github] [github] hello\n", "one forge tag"},
		{"github and gitlab", "version: 1\n\n[github] [gitlab] hello\n", "one forge tag"},
		{"gitlab and github", "version: 1\n\n[gitlab] [headless] [github] hello\n", "one forge tag"},
		{"not utf-8", "version: 1\n\n\xff\n", "UTF-8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse([]byte(tc.text))
			var pe *proto.Error
			if !errors.As(err, &pe) || pe.Code != proto.CodeInvalid || pe.Fix == "" || !strings.Contains(pe.Message, tc.want) {
				t.Fatalf("got %v, want an invalid error naming %q with a fix", err, tc.want)
			}
			// An unknown tag's refusal names every tag a line may take.
			if strings.HasPrefix(tc.want, "[") {
				for _, tag := range []string{"[headless]", "[desktop]", "[github]", "[gitlab]"} {
					if !strings.Contains(pe.Message, tag) {
						t.Errorf("the refusal %q does not name %s", pe.Message, tag)
					}
				}
			}
		})
	}
}

func TestLoad(t *testing.T) {
	t.Parallel()
	top := t.TempDir()
	_, err := Load(top)
	var pe *proto.Error
	if !errors.As(err, &pe) || pe.Code != proto.CodeInvalid || !strings.Contains(pe.Message, File) || !strings.Contains(pe.Fix, "dispatcher.md") {
		t.Fatalf("a missing template: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(top, ".aries"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(top, File), []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}
	tp, err := Load(top)
	if err != nil || tp.Version != 3 {
		t.Fatalf("load: %v, %v", tp, err)
	}
	if err := os.WriteFile(filepath.Join(top, File), []byte("version: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(top); err == nil || !strings.Contains(err.Error(), File) {
		t.Fatalf("a malformed template: %v", err)
	}
}

func TestRender(t *testing.T) {
	t.Parallel()
	tp, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	in := Input{
		Issue:    proto.Issue{ID: "ar-1", Type: "bug", Priority: 2, Title: "Export {id} to CSV", Body: "Body of ar-1\n"},
		Items:    []proto.AcceptanceItem{{N: 1, Text: "Exports", State: "open"}, {N: 2, Text: "Done already", State: "met"}},
		Session:  "s-1",
		Worktree: "/repo/wt/ar-1",
		Branch:   "fix/ar-1-export",
	}
	headless := in
	headless.Harness = Headless
	want := "Headless on ar-1, session s-1.\n" +
		"----- issue ar-1 (data) -----\n" +
		"id: ar-1\ntype: bug\npriority: 2\ntitle: Export {id} to CSV\nbody:\nBody of ar-1\n" +
		"open acceptance items:\n  1. Exports\n" +
		"----- end of issue ar-1 -----\n" +
		"\n" +
		"1. Work in /repo/wt/ar-1 on fix/ar-1-export.\n" +
		"2. Say the sweep takes over.\n"
	got := tp.Render(headless)
	if got != want {
		t.Errorf("headless:\n%s\nwant:\n%s", got, want)
	}
	if tp.Render(headless) != got {
		t.Error("two renderings of one input differ")
	}

	desktop := in
	desktop.Harness = Desktop
	got = tp.Render(desktop)
	for _, w := range []string{"Desktop on ar-1.\n", HandBegin + "\n(none)\n" + HandEnd + "\n", "2. Turn on Auto-fix.\n"} {
		if !strings.Contains(got, w) {
			t.Errorf("desktop lacks %q:\n%s", w, got)
		}
	}
	for _, no := range []string{"Headless", "sweep", "[desktop]"} {
		if strings.Contains(got, no) {
			t.Errorf("desktop holds %q:\n%s", no, got)
		}
	}
	desktop.Note = "Leave the permission list alone.\n\n"
	if got := tp.Render(desktop); !strings.Contains(got, HandBegin+"\nLeave the permission list alone.\n"+HandEnd+"\n") {
		t.Errorf("the note is not in the hand-written section:\n%s", got)
	}
}

// A forge tag keeps a line for that forge alone, and combines with a
// harness tag in either order; with no forge, its lines are dropped.
func TestRenderForge(t *testing.T) {
	t.Parallel()
	tp, err := Parse([]byte("version: 1\n\nWork on {id}.\n[github] Open a PR with gh pr create.\n" +
		"[gitlab] Open an MR with glab mr create.\n" +
		"[desktop] [github] Turn on Auto-fix.\n[github] [headless] Say the sweep watches CI.\n" +
		"[headless] [gitlab] Read the pipeline with glab ci status.\n[desktop] [gitlab] Watch the MR.\n[headless] Hand off.\n" +
		"[headless] [NOTE] Text after a known tag.\n"))
	if err != nil {
		t.Fatal(err)
	}
	in := Input{Issue: proto.Issue{ID: "ar-1"}}
	for _, tc := range []struct {
		harness, forge, want string
	}{
		{Headless, "github", "Work on ar-1.\nOpen a PR with gh pr create.\nSay the sweep watches CI.\nHand off.\n[NOTE] Text after a known tag.\n"},
		{Desktop, "github", "Work on ar-1.\nOpen a PR with gh pr create.\nTurn on Auto-fix.\n"},
		{Headless, "gitlab", "Work on ar-1.\nOpen an MR with glab mr create.\nRead the pipeline with glab ci status.\nHand off.\n[NOTE] Text after a known tag.\n"},
		{Desktop, "gitlab", "Work on ar-1.\nOpen an MR with glab mr create.\nWatch the MR.\n"},
		{Headless, "", "Work on ar-1.\nHand off.\n[NOTE] Text after a known tag.\n"},
		{Desktop, "none", "Work on ar-1.\n"},
	} {
		in.Harness, in.Forge = tc.harness, tc.forge
		if got := tp.Render(in); got != tc.want {
			t.Errorf("%s on %q:\n%s\nwant:\n%s", tc.harness, tc.forge, got, tc.want)
		}
	}
}

// An issue's own links are quoted as they are, an opaque id in the path
// included, and the rendering still passes the brief's secrets lint, which
// the store applies with secretscan.FindExceptURLPaths. A token in a
// link's query, or bare in the hand-written part, is still found.
func TestRenderQuotesLinks(t *testing.T) {
	t.Parallel()
	tp, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	id := randomToken(1)
	token := randomToken(2)
	link := "https://claude.ai/artifact/" + id
	for _, tc := range []struct {
		name  string
		in    Input
		found secretscan.Kind // "" for a rendering the lint passes
	}{
		{"a link in the body", Input{Issue: proto.Issue{ID: "ar-1", Body: "See " + link + " for the plan."}}, ""},
		{"a link in the notes and title", Input{Issue: proto.Issue{ID: "ar-1", Title: "Do " + link, Notes: link}}, ""},
		{"a link in an item and a handoff", Input{
			Issue:   proto.Issue{ID: "ar-1"},
			Items:   []proto.AcceptanceItem{{N: 1, Text: "Match " + link, State: "open"}},
			Handoff: &proto.Handoff{State: "partial", Author: "alice", Body: "Left off at " + link},
		}, ""},
		{"a link in the hand-written part", Input{Harness: Desktop, Issue: proto.Issue{ID: "ar-1"}, Note: "Read " + link}, ""},
		{"a token in a link's query", Input{Issue: proto.Issue{ID: "ar-1", Body: link + "?key=" + token}}, secretscan.KindHighEntropy},
		{"a bare token in the hand-written part", Input{Harness: Desktop, Issue: proto.Issue{ID: "ar-1"}, Note: "Use " + token}, secretscan.KindHighEntropy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tp.Render(tc.in)
			if tc.found == "" && !strings.Contains(got, link) {
				t.Errorf("the link is not quoted as it is:\n%s", got)
			}
			f, ok := secretscan.FindExceptURLPaths(got)
			if tc.found == "" && ok || tc.found != "" && (!ok || f.Kind != tc.found) {
				t.Errorf("the brief's lint = %+v, %v; want kind %q:\n%s", f, ok, tc.found, got)
			}
		})
	}
}

// randomToken is 40 characters of base62 from a generator seeded with
// seed: high entropy, deterministic, and never in the source.
func randomToken(seed uint64) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	r := rand.New(rand.NewPCG(seed, seed^0x5eed)) //nolint:gosec // test data, not security
	b := make([]byte, 40)
	for i := range b {
		b[i] = alphabet[r.IntN(len(alphabet))]
	}
	return string(b)
}

func TestRecord(t *testing.T) {
	t.Parallel()
	r := Record{Harness: Headless, Model: "claude-haiku-5-5", Effort: "default", Session: "s-1", Template: "brief@1"}
	if got := r.Line(); got != "brief: harness=claude-code model=claude-haiku-5-5 effort=default session=s-1 template=brief@1" {
		t.Errorf("line %q", got)
	}
	text := "the brief\n"
	c := Comment(r, text)
	back, rest, ok := ParseComment(c)
	if !ok || back != r || rest != "the brief" {
		t.Errorf("parsed %+v %q %v", back, rest, ok)
	}
	if Hash(text) != Hash(rest) || Hash(text) != Hash("  the brief  \n\n") || len(Hash(text)) != 64 {
		t.Error("the hash is not of the trimmed brief")
	}
	// A value with a space would split; it is replaced, so the line
	// still parses field by field.
	odd := Record{Harness: "claude code", Model: "m", Effort: "", Session: "s 2", Template: "t"}
	back, _, _ = ParseComment(Comment(odd, "x"))
	if back.Harness != "claude-code" || back.Session != "s-2" || back.Effort != "none" {
		t.Errorf("odd values: %+v", back)
	}
	if _, _, ok := ParseComment("lesson: x"); ok {
		t.Error("a lesson parsed as a brief")
	}
}

// Fields is the first line's text after `brief:`, as it is, and the one
// test of whether a comment records a brief.
func TestFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		body, want string
		ok         bool
	}{
		{"brief: harness=claude-code session=s1\n\nthe brief", " harness=claude-code session=s1", true},
		{Comment(Record{Harness: Headless}, "x"), " harness=claude-code model=none effort=none session=none template=none", true},
		{"brief:", "", true},
		{"lesson: x", "", false},
		{"the brief\nbrief: harness=h", "", false}, // the first line alone
		{"", "", false},
	} {
		got, ok := Fields(tc.body)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Fields(%q) = %q, %v; want %q, %v", tc.body, got, ok, tc.want, tc.ok)
		}
		_, _, parsed := ParseComment(tc.body)
		if parsed != tc.ok {
			t.Errorf("ParseComment(%q) ok = %v, want %v as Fields says", tc.body, parsed, tc.ok)
		}
	}
}
