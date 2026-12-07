package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

// start and show tell, in one line, that the issue's last claim lapsed
// with no handoff since: who held it until when, the likely branch, the
// git search for its commits, and its paths. A long one is cut, and the
// result still fits the cap.
func TestStartAndShowTellALapse(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 7, 12, 15, 0, 0, time.UTC)
	lapse := &proto.Lapse{By: "alice", Session: "sess-a", Epoch: 1, At: at, Paths: []string{"a.go", "b.go", "c.go"}, PathsMore: 2}
	is := proto.Issue{ID: "ar-1", Title: "Login", Type: "bug", Status: "in_progress"}
	f := &fakeConn{reply: func(op string, _ any) (any, error) {
		if op == proto.OpStart {
			return proto.StartResult{Issue: is, Claim: &proto.Claim{Issue: "ar-1", Epoch: 2}, Lapse: lapse}, nil
		}
		return proto.ShowResult{Issue: is, Lapse: lapse}, nil
	}}
	cs, _ := connect(t, f)
	want := `the last claim's lease ran out at 2026-10-07T12:15Z with no handoff since: ` +
		`continue its pushed work, not beside it (likely branch fix/ar-1-login; git log --all --grep "Aries: ar-1"); ` +
		`held by alice/sess-a at epoch 1; paths a.go, b.go, c.go +2`

	var st Started
	if err := json.Unmarshal([]byte(text(t, callTool(t, cs, "start", map[string]any{"id": "ar-1"}))), &st); err != nil {
		t.Fatal(err)
	}
	if st.Lapse != want {
		t.Errorf("start's lapse:\n got %q\nwant %q", st.Lapse, want)
	}
	var sh Issue
	if err := json.Unmarshal([]byte(text(t, callTool(t, cs, "show", map[string]any{"id": "ar-1"}))), &sh); err != nil {
		t.Fatal(err)
	}
	if sh.Lapse != want {
		t.Errorf("show's lapse:\n got %q\nwant %q", sh.Lapse, want)
	}
}

func TestLapseFitsTheCap(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 1000)
	big := strings.Repeat("word ", 20000)
	lapse := &proto.Lapse{By: long[:255], Session: long[:255], Epoch: 1, At: time.Now(), Paths: []string{long, long, long}, PathsMore: 99}
	is := proto.Issue{ID: "ar-1", Title: "Login", Type: "bug", Status: "in_progress", Body: big}
	f := &fakeConn{reply: func(op string, _ any) (any, error) {
		if op == proto.OpStart {
			return proto.StartResult{Issue: is, Claim: &proto.Claim{Issue: "ar-1", Epoch: 2}, Lapse: lapse}, nil
		}
		return proto.ShowResult{Issue: is, Lapse: lapse}, nil
	}}
	cs, _ := connect(t, f)
	for _, tool := range []string{"start", "show"} {
		got := text(t, callTool(t, cs, tool, map[string]any{"id": "ar-1"}))
		var r struct {
			Lapse string `json:"lapse"`
		}
		if err := json.Unmarshal([]byte(got), &r); err != nil {
			t.Fatal(err)
		}
		if n := Tokens([]byte(got)); n > MaxResultTokens || r.Lapse == "" || len(r.Lapse) > maxLapseText+len("…") {
			t.Errorf("%s: %d tokens (cap %d), lapse of %d bytes (cap %d)", tool, n, MaxResultTokens, len(r.Lapse), maxLapseText)
		}
		// The cut takes the names and paths, never the hint.
		if !strings.Contains(r.Lapse, `git log --all --grep "Aries: ar-1")`) {
			t.Errorf("%s: the cut lapse lost the git hint: %q", tool, r.Lapse)
		}
	}
}
