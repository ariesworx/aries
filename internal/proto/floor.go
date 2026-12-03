package proto

import (
	"fmt"
	"slices"
)

// FloorError refuses a project workflow that drops a required line of
// the server workflow. Path is the key, as types.bug.checks, and Line
// is the check, the approver, or the ci principal.
type FloorError struct {
	Path string
	Line string
}

func (e *FloorError) Error() string {
	return fmt.Sprintf("%s: %s is required by the server workflow", e.Path, e.Line)
}

// Floor merges the server workflow and the project workflow (design
// §21.9, organization-memory.md §6). A project document may add a line.
// It may not drop a server check, a server review or approval, or one of
// that gate's approvers, or a principal of ci: those are the required
// lines, and the error names the one it dropped. Acceptance items are
// the type's defaults: naming the type replaces them. Close-out lines of
// the server document come first. A zero server document returns the
// project document. A type the project does not name keeps the server's
// profile.
//
// The result is the effective document. Callers that only refuse a
// loosening use the error and store the project document as it was given.
func Floor(server, project Workflow) (Workflow, error) {
	if workflowZero(server) {
		return project, nil
	}
	out := server
	out.Types = map[string]WorkflowProfile{}
	if project.Version != 0 {
		out.Version = project.Version
	}
	if project.CI != nil {
		for _, name := range server.CI {
			if !contains(project.CI, name) {
				return Workflow{}, &FloorError{Path: "ci", Line: name}
			}
		}
		out.CI = appendUnique(server.CI, project.CI)
	}
	names := make([]string, 0, len(server.Types))
	for name := range server.Types {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		sp := server.Types[name]
		pp, named := project.Types[name]
		if !named {
			out.Types[name] = sp
			continue
		}
		merged, err := mergeProfile("types."+name, sp, pp)
		if err != nil {
			return Workflow{}, err
		}
		out.Types[name] = merged
	}
	for name, pp := range project.Types {
		if _, ok := server.Types[name]; !ok {
			out.Types[name] = pp
		}
	}
	return out, nil
}

func workflowZero(w Workflow) bool {
	return w.Version == 0 && len(w.CI) == 0 && len(w.Types) == 0
}

func mergeProfile(path string, server, project WorkflowProfile) (WorkflowProfile, error) {
	for _, c := range server.Checks {
		if !contains(project.Checks, c) {
			return WorkflowProfile{}, &FloorError{Path: path + ".checks", Line: c}
		}
	}
	out := project
	out.Checks = appendUnique(server.Checks, project.Checks)
	out.Closeout = appendUnique(server.Closeout, project.Closeout)
	var err error
	if out.Review, err = mergeApprovers(path+".review", server.Review, project.Review); err != nil {
		return WorkflowProfile{}, err
	}
	if out.Approve, err = mergeApprovers(path+".approve", server.Approve, project.Approve); err != nil {
		return WorkflowProfile{}, err
	}
	return out, nil
}

func mergeApprovers(path string, server, project *WorkflowApprovers) (*WorkflowApprovers, error) {
	if server == nil {
		return project, nil
	}
	if project == nil {
		return nil, &FloorError{Path: path, Line: "approvers"}
	}
	for _, name := range server.Approvers {
		if !contains(project.Approvers, name) {
			return nil, &FloorError{Path: path + ".approvers", Line: name}
		}
	}
	return &WorkflowApprovers{Approvers: appendUnique(server.Approvers, project.Approvers)}, nil
}

func contains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

func appendUnique(base, extra []string) []string {
	out := append([]string{}, base...)
	for _, s := range extra {
		if !contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
