package server

import (
	"testing"

	"github.com/ariesworx/aries/internal/handle"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
	"github.com/ariesworx/aries/internal/telemetry"
)

// record_machine decides what the event log and the agents registry
// keep of the machine a client names (design §17.7, exit criterion I4):
// the name, a stand-in under the server's key, or nothing. Without the
// key, hash keeps nothing rather than the name.
func TestRecordMachine(t *testing.T) {
	t.Parallel()
	keyed, _ := spanned(t, telemetry.Config{})
	laptop := store.Actor{Principal: "alice", Session: "s-laptop", Machine: "alices-macbook"}
	stand, ok := keyed.MachineHandle(laptop.Machine)
	if !ok {
		t.Fatal("the test's telemetry has no key")
	}
	nameless := store.Actor{Principal: "alice", Session: "s-nameless"}
	for _, tc := range []struct {
		name  string
		mode  string
		tel   *telemetry.Telemetry
		actor store.Actor
		want  string
	}{
		{"unset: the name", "", keyed, laptop, "alices-macbook"},
		{"name", RecordMachineName, keyed, laptop, "alices-macbook"},
		{"hash", RecordMachineHash, keyed, laptop, stand.String()},
		{"hash with no key", RecordMachineHash, nil, laptop, MachineUnrecorded},
		{"off", RecordMachineOff, keyed, laptop, MachineUnrecorded},
		// A client that names no machine is unknown, which says nothing
		// and is kept as it is, not hashed.
		{"hash of no machine", RecordMachineHash, keyed, nameless, MachineUnrecorded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := newServerConfig(t, Config{RecordMachine: tc.mode, Telemetry: tc.tel, ReapInterval: -1}, nil)
			c := mustDialTo(t, s, tc.actor, project)
			w := mustAsk[proto.CreateResult](c, proto.OpCreate, proto.CreateArgs{Title: "Keep the machine out"})
			hist := mustAsk[proto.HistoryResult](c, proto.OpHistory, proto.PageArgs{ID: w.ID})
			if len(hist.Events) == 0 || hist.Events[0].Machine != tc.want {
				t.Errorf("history = %+v, want the event's machine %q", hist.Events, tc.want)
			}
			who := mustAsk[proto.WhoResult](c, proto.OpWho, proto.WhoArgs{})
			if len(who.Agents) != 1 || who.Agents[0].Machine != tc.want {
				t.Errorf("who = %+v, want one agent on %q", who.Agents, tc.want)
			}
			if tc.mode == RecordMachineHash && tc.tel != nil && tc.actor.Machine != "" && !handle.ValidMachine(tc.want) {
				t.Errorf("the stored machine %q is no machine stand-in", tc.want)
			}
		})
	}
}
