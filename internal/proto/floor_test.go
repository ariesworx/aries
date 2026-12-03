package proto

import (
	"errors"
	"slices"
	"testing"
)

func TestFloor(t *testing.T) {
	t.Parallel()
	server := Workflow{
		Version: 1,
		CI:      []string{"ci"},
		Types: map[string]WorkflowProfile{
			"default": {
				Acceptance: []WorkflowItem{{Text: "Tests run"}},
				Checks:     []string{"landed"},
				Closeout:   []string{"remove the worktree"},
			},
			"epic": {Approve: &WorkflowApprovers{Approvers: []string{"bob"}}},
		},
	}
	project := Workflow{
		Version: 1,
		CI:      []string{"ci", "ci-extra"},
		Types: map[string]WorkflowProfile{
			"default": {
				Acceptance: []WorkflowItem{{Text: "Design note"}},
				Checks:     []string{"landed", "build"},
				Closeout:   []string{"close the draft"},
			},
			"bug": {Checks: []string{"build"}},
		},
	}

	got, err := Floor(Workflow{}, project)
	if err != nil || got.Types["bug"].Checks[0] != "build" {
		t.Fatalf("Floor(zero, project) = %+v, %v; want the project document", got, err)
	}

	got, err = Floor(server, project)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.CI, []string{"ci", "ci-extra"}) {
		t.Errorf("ci = %v, want ci then the project's extra", got.CI)
	}
	def := got.Types["default"]
	if def.Acceptance[0].Text != "Design note" {
		t.Errorf("acceptance = %+v, want the project's defaults", def.Acceptance)
	}
	if !slices.Equal(def.Checks, []string{"landed", "build"}) {
		t.Errorf("checks = %v, want landed then build", def.Checks)
	}
	if !slices.Equal(def.Closeout, []string{"remove the worktree", "close the draft"}) {
		t.Errorf("closeout = %v, want the server's line first", def.Closeout)
	}
	if got.Types["epic"].Approve == nil || got.Types["epic"].Approve.Approvers[0] != "bob" {
		t.Errorf("epic = %+v, want the server's approval; the project did not name the type", got.Types["epic"])
	}
	if got.Types["bug"].Checks[0] != "build" {
		t.Errorf("bug = %+v, want the type the project added", got.Types["bug"])
	}

	loose := project
	loose.Types = map[string]WorkflowProfile{
		"default": {Checks: []string{"build"}},
		"epic":    {},
	}
	_, err = Floor(server, loose)
	var fe *FloorError
	if !errors.As(err, &fe) || fe.Path != "types.default.checks" || fe.Line != "landed" {
		t.Fatalf("dropping landed = %v, want the check named", err)
	}
	loose.Types["default"] = WorkflowProfile{Checks: []string{"landed"}}
	_, err = Floor(server, loose)
	if !errors.As(err, &fe) || fe.Path != "types.epic.approve" {
		t.Fatalf("dropping the approval = %v, want types.epic.approve", err)
	}
}
