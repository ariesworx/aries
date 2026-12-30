package cli

import (
	"bytes"
	"testing"
	"time"

	"github.com/ariesworx/aries/internal/proto"
)

func TestPrintEvents(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 30, 9, 15, 0, 0, time.UTC)
	var b bytes.Buffer
	err := printEvents(&b, proto.EventsResult{Epoch: "0123456789abcdef0123456789abcdef", Head: 9, Events: []proto.LogEvent{
		{Seq: 7, Epoch: "0123456789abcdef0123456789abcdef", At: &at, Op: "issue.update", TargetKind: "issue", Issue: "ar-a1b2c3d4", Principal: "p_00112233aabbccdd"},
		{Seq: 8, Op: "message.send"},
		{Seq: 9, At: &at, Op: "lock.acquire", TargetKind: "lock"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := "epoch 0123456789abcdef0123456789abcdef  head 9\n" +
		"#7  2026-12-30 09:15 UTC  issue.update  issue        ar-a1b2c3d4  p_00112233aabbccdd\n" +
		"#8  -                     message.send  (not shown)  -            -\n" +
		"#9  2026-12-30 09:15 UTC  lock.acquire  lock         -            -\n"
	if b.String() != want {
		t.Errorf("printEvents =\n%s\nwant\n%s", b.String(), want)
	}
}

func TestEventsUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"events", "now"}, {"events", "--after", "-1"}, {"events", "--limit", "-5"}} {
		if code, _, _ := runCLI(t, args...); code != 2 {
			t.Errorf("aries %q exits %d, want 2", args, code)
		}
	}
}
