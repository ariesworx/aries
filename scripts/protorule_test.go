package scripts_test

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/proto"
)

// nextProto is AGENTS.md rule 10's sentence naming the protocol of the
// next release and its range, which may wrap across lines.
var nextProto = regexp.MustCompile("Protocol (\\d+) is the next release's\\s+\\(`Proto = ProtoMax = (\\d+)`,\\s+`ProtoMin = (\\d+)`\\)")

// TestProtoRule holds AGENTS.md rule 10 to internal/proto's constants:
// the protocol it names as the next release's is Proto and ProtoMax, its
// minimum is ProtoMin, and the paragraph names the release that spoke
// ProtoMin. A bump fails it until the rule is updated (ar-yaswaqrh).
func TestProtoRule(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	m := nextProto.FindAllStringSubmatch(text, -1)
	if len(m) != 1 {
		t.Fatalf("AGENTS.md: want one sentence \"Protocol N is the next release's (`Proto = ProtoMax = N`, `ProtoMin = M`)\", found %d", len(m))
	}
	num := func(s string) int {
		n, err := strconv.Atoi(s)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	next, hi, lo := num(m[0][1]), num(m[0][2]), num(m[0][3])
	if next != proto.Proto || hi != proto.ProtoMax || lo != proto.ProtoMin {
		t.Errorf("AGENTS.md rule 10 says protocol %d is the next release's (Proto = ProtoMax = %d, ProtoMin = %d); internal/proto has Proto = %d, ProtoMax = %d, ProtoMin = %d: update the rule",
			next, hi, lo, proto.Proto, proto.ProtoMax, proto.ProtoMin)
	}
	was := "Protocol " + strconv.Itoa(proto.ProtoMin) + " was v"
	if !strings.Contains(strings.Join(strings.Fields(text), " "), was) {
		t.Errorf("AGENTS.md rule 10 does not name the release that spoke ProtoMin: want %q", was+"…'s")
	}
}
