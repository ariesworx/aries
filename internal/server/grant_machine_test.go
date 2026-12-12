package server

import (
	"testing"

	"github.com/ariesworx/aries/internal/telemetry"
)

// A sign-in's grant and a workload's keep the machine as record_machine
// says, as a connection's events do: the stand-in under hash, and
// nothing, never the name, with no key. The grant's machine reaches the
// inbox's announcement and `aries admin signin list`.
func TestGrantMachine(t *testing.T) {
	t.Parallel()
	keyed, _ := spanned(t, telemetry.Config{})
	laptop, _ := keyed.MachineHandle("laptop-a")
	runner, _ := keyed.MachineHandle("runner-1")
	for _, tc := range []struct {
		name            string
		tel             *telemetry.Telemetry
		login, workload string
	}{
		{"hash", keyed, laptop.String(), runner.String()},
		{"hash with no key", nil, MachineUnrecorded, MachineUnrecorded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hash := func(cfg *Config) { cfg.RecordMachine, cfg.Telemetry = RecordMachineHash, tc.tel }

			w := newSignInWorldWith(t, Limits{}, nil, tc.tel, nil, hash)
			ans := w.mustSignIn(t, newAttempt(t))
			if g, ok := w.ctl.TokenGrant(hashOf(ans.AccessToken)); !ok || g.Machine != tc.login {
				t.Errorf("the sign-in's grant = %+v, %t; want its machine %q", g, ok, tc.login)
			}

			wl := newWorkloadWorldWith(t, Limits{}, nil, hash)
			j := newJob(t)
			got := wl.post(t, j, exchangeForm(wl.token(j, nil)), "")
			if g, ok := wl.ctl.TokenGrant(hashOf(got.AccessToken)); !ok || g.Machine != tc.workload {
				t.Errorf("the workload's grant = %+v, %t; want its machine %q", g, ok, tc.workload)
			}
		})
	}
}
