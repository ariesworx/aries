package store

import "testing"

// DecideOrg is the permission matrix of design §5, with no database.
func TestDecideOrg(t *testing.T) {
	t.Parallel()
	person := OrgDecision{Session: "cli"}
	for _, tc := range []struct {
		name string
		d    OrgDecision
		act  OrgAction
		want OrgDenial
	}{
		{"server admin writes", OrgDecision{Session: "cli", ServerAdmin: true}, OrgWrite, OrgDenialNone},
		{"server admin grants the role", OrgDecision{Session: "cli", ServerAdmin: true}, OrgGrantRole, OrgDenialNone},
		{"empty kind is a person", OrgDecision{Session: "cli", ServerAdmin: true}, OrgWrite, OrgDenialNone},
		{"org admin writes", OrgDecision{Session: "cli", OrgAdmin: true}, OrgWrite, OrgDenialNone},
		{"org admin grants the role", OrgDecision{Session: "cli", OrgAdmin: true}, OrgGrantRole, OrgDenialServer},
		{"server admin who also holds the role grants it", OrgDecision{Session: "cli", ServerAdmin: true, OrgAdmin: true}, OrgGrantRole, OrgDenialNone},
		{"member writes", person, OrgWrite, OrgDenialRole},
		{"member grants the role", person, OrgGrantRole, OrgDenialServer},
		{"server admin from another session", OrgDecision{Session: "sess-a", ServerAdmin: true}, OrgWrite, OrgDenialSession},
		{"org admin from another session", OrgDecision{Session: "sess-a", OrgAdmin: true}, OrgGrantRole, OrgDenialSession},
		{"agent server admin at a terminal", OrgDecision{Kind: KindAgent, Session: "cli", ServerAdmin: true}, OrgWrite, OrgDenialPerson},
		{"service org admin at a terminal", OrgDecision{Kind: KindService, Session: "cli", OrgAdmin: true}, OrgWrite, OrgDenialPerson},
		{"named person", OrgDecision{Kind: KindPerson, Session: "cli", ServerAdmin: true}, OrgWrite, OrgDenialNone},
		{"disabled server admin", OrgDecision{Session: "cli", ServerAdmin: true, Disabled: true}, OrgWrite, OrgDenialDisabled},
		{"disabled org admin", OrgDecision{Session: "cli", OrgAdmin: true, Disabled: true}, OrgWrite, OrgDenialDisabled},
		{"disabled agent is not a person first", OrgDecision{Kind: KindAgent, Session: "cli", Disabled: true}, OrgWrite, OrgDenialPerson},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := DecideOrg(tc.d, tc.act); got != tc.want {
				t.Errorf("DecideOrg(%+v, %d) = %q, want %q", tc.d, tc.act, got, tc.want)
			}
		})
	}
}
