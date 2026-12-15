package cli

import (
	"context"
	"fmt"

	"github.com/ariesworx/aries/internal/proto"
)

const memoryAdminUsage = "admin memory show [KEY] | set KEY --body TEXT [--tag T]... [--rev N] [--pin] | forget KEY [--rev N] | pin KEY | unpin KEY | grant PROJECT | revoke PROJECT | projects"

func adminMemory(ctx context.Context, r *runner, args []string) error {
	const usage = memoryAdminUsage
	fs := r.newFlags("admin memory")
	var body string
	fs.StringVar(&body, "body", "", "the memory's text")
	var tags listFlag
	fs.Var(&tags, "tag", "tag it; repeat or separate with commas (empty clears)")
	rev := fs.Int64("rev", 0, "the revision this replaces or forgets")
	pin := fs.Bool("pin", false, "pin it, so prime shows it in a granted project")
	pos, err := parse(fs, args, usage)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return usagef(usage, "admin memory needs show, set, forget, pin, unpin, grant, revoke or projects")
	}
	action := pos[0]
	rest := pos[1:]
	switch action {
	case "show":
		if err := only(fs, usage, "memory show"); err != nil {
			return err
		}
		if len(rest) > 1 {
			return usagef(usage, "memory show takes at most one key")
		}
		var in proto.OrgArgs
		if len(rest) == 1 {
			in.Key = rest[0]
		}
		return r.showOrg(ctx, in)
	case "projects":
		if err := only(fs, usage, "memory projects"); err != nil {
			return err
		}
		if len(rest) != 0 {
			return usagef(usage, "memory projects takes no arguments")
		}
		return r.audienceList(ctx)
	case "grant", "revoke":
		if err := only(fs, usage, "memory "+action); err != nil {
			return err
		}
		if len(rest) != 1 {
			return usagef(usage, "memory %s needs the project's name", action)
		}
		op := proto.OpMemoryGrant
		if action == "revoke" {
			op = proto.OpMemoryRevoke
		}
		var out proto.AudienceWriteResult
		if err := r.call(ctx, op, proto.AudienceArgs{Project: rest[0]}, &out); err != nil {
			return err
		}
		return r.wroteAudience(action, out)
	case "set":
		if len(rest) != 1 {
			return usagef(usage, "memory set needs exactly one key")
		}
		if !set(fs, "body") {
			return usagef(usage, "memory set needs --body")
		}
		in := proto.RememberArgs{Scope: "server", Key: rest[0], Body: body, Rev: *rev, Idem: proto.NewIdem("cli")}
		if set(fs, "tag") {
			t := append([]string{}, tags...)
			in.Tags = &t
		}
		if set(fs, "pin") {
			in.Pinned = pin
		}
		var out proto.WriteResult
		if err := r.call(ctx, proto.OpRemember, in, &out); err != nil {
			return err
		}
		return r.wroteMemory(in.Key, "server", out)
	case "forget":
		if err := only(fs, usage, "memory forget", "rev"); err != nil {
			return err
		}
		if len(rest) != 1 {
			return usagef(usage, "memory forget needs exactly one key")
		}
		var out proto.WriteResult
		in := proto.ForgetArgs{Scope: "server", Key: rest[0], Rev: *rev, Idem: proto.NewIdem("cli")}
		if err := r.call(ctx, proto.OpForget, in, &out); err != nil {
			return err
		}
		return r.wroteMemory(in.Key, "server", out)
	case "pin", "unpin":
		if err := only(fs, usage, "memory "+action); err != nil {
			return err
		}
		if len(rest) != 1 {
			return usagef(usage, "memory %s needs exactly one key", action)
		}
		var out proto.WriteResult
		if err := r.call(ctx, proto.OpPin, proto.PinArgs{Scope: "server", Key: rest[0], Pinned: action == "pin"}, &out); err != nil {
			return err
		}
		return r.wroteMemory(rest[0], "server", out)
	default:
		return usagef(usage, "unknown memory command %q", action)
	}
}

func (r *runner) showOrg(ctx context.Context, in proto.OrgArgs) error {
	var out proto.RecallResult
	if err := r.call(ctx, proto.OpOrg, in, &out); err != nil {
		return err
	}
	if r.json {
		if out.Memories == nil {
			out.Memories = []proto.Memory{}
		}
		r.emit(out)
		return nil
	}
	if len(out.Memories) == 0 {
		return nil
	}
	printMemories(r.env.Stdout, out)
	return nil
}

func (r *runner) wroteAudience(action string, out proto.AudienceWriteResult) error {
	if r.json {
		r.emit(out)
		return nil
	}
	name := out.Name
	if name == "" {
		name = out.Project
	}
	// Each word is named, as admin coordinator names its own.
	what := "revoked"
	if action == "grant" {
		what = "granted"
		if !out.Changed {
			what = "unchanged"
		}
	}
	_, _ = fmt.Fprintf(r.env.Stdout, "%s %s\n", esc(name), what)
	return nil
}

func (r *runner) audienceList(ctx context.Context) error {
	var out proto.AudienceListResult
	if err := r.call(ctx, proto.OpMemoryAudience, proto.Empty{}, &out); err != nil {
		return err
	}
	if r.json {
		if out.Projects == nil {
			out.Projects = []proto.AudienceProject{}
		}
		r.emit(out)
		return nil
	}
	for _, p := range out.Projects {
		_, _ = fmt.Fprintf(r.env.Stdout, "%s %s\n", esc(p.Name), esc(p.Project))
	}
	return nil
}

const orgAdminUsage = "admin org-admin grant NAME | revoke NAME | list"

func adminOrgAdmin(ctx context.Context, r *runner, args []string) error {
	const usage = orgAdminUsage
	fs := r.newFlags("admin org-admin")
	pos, err := parse(fs, args, usage)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return usagef(usage, "admin org-admin needs grant, revoke or list")
	}
	switch pos[0] {
	case "list":
		if len(pos) != 1 {
			return usagef(usage, "org-admin list takes no arguments")
		}
		var out proto.OrgAdminListResult
		if err := r.call(ctx, proto.OpOrgAdminList, proto.Empty{}, &out); err != nil {
			return err
		}
		if r.json {
			if out.Principals == nil {
				out.Principals = []proto.OrgAdminRow{}
			}
			r.emit(out)
			return nil
		}
		for _, p := range out.Principals {
			_, _ = fmt.Fprintf(r.env.Stdout, "%s rev %d\n", esc(p.Name), p.Rev)
		}
		return nil
	case "grant", "revoke":
		if len(pos) != 2 {
			return usagef(usage, "org-admin %s needs exactly one name", pos[0])
		}
		op := proto.OpOrgAdminGrant
		if pos[0] == "revoke" {
			op = proto.OpOrgAdminRevoke
		}
		var out proto.OrgAdminWriteResult
		if err := r.call(ctx, op, proto.OrgAdminArgs{Name: pos[1]}, &out); err != nil {
			return err
		}
		return r.wroteOrgAdmin(pos[0], out)
	default:
		return usagef(usage, "unknown org-admin command %q", pos[0])
	}
}

// wroteOrgAdmin prints what a grant or revoke of the organization's admin
// role did, naming each word, as admin coordinator does.
func (r *runner) wroteOrgAdmin(action string, out proto.OrgAdminWriteResult) error {
	if r.json {
		r.emit(out)
		return nil
	}
	what := "revoked"
	if action == "grant" {
		what = "granted"
		if !out.Changed {
			what = "unchanged"
		}
	}
	_, _ = fmt.Fprintf(r.env.Stdout, "%s %s\n", esc(out.Name), what)
	return nil
}
