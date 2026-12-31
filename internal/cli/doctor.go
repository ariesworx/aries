package cli

import (
	"context"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/doctor"
	"github.com/ariesworx/aries/internal/proto"
)

const doctorUsage = "doctor [--step NAME] [--setup]"

// doctorWhoTimeout bounds the who that reads the server's time over SSH.
const doctorWhoTimeout = 10 * time.Second

// cmdDoctor checks, in order, what aries needs to work from here, then
// the agent's environment, and prints each step with its fixes
// (docs/design/setup.md §3). It exits 1 when a step failed. It sends no
// write: the connection it makes for access sends nothing queued.
func cmdDoctor(ctx context.Context, r *runner, args []string) error {
	fs := r.newFlags("doctor")
	only := fs.String("step", "", "run one step, after the steps it needs, and print it alone, or after the one that failed")
	setup := fs.Bool("setup", false, "for a setup script, which cannot see the environment's variables: check no credential or access")
	pos, err := parse(fs, args, doctorUsage)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef(doctorUsage, "doctor takes no arguments")
	}
	if *only != "" && !doctor.Known(*only) {
		var names []string
		for _, s := range doctor.Steps() {
			names = append(names, s.Name)
		}
		return usagef(doctorUsage, "unknown step %q; the steps are %s", *only, strings.Join(names, ", "))
	}
	in := r.doctorInput("", "")
	in.Run, in.Connect, in.Setup, in.Step = r.env.RunProgram, r.doctorConnect, *setup, *only
	rep := doctor.Run(ctx, in)
	if r.json {
		r.emit(rep)
	} else {
		rep.WriteText(r.env.Stdout)
	}
	if code := rep.Exit(); code != ExitOK {
		return exitError{code}
	}
	return nil
}

// doctorInput is what doctor reads of this process: its directory and
// environment. harness is the agent's, where the caller knows it, and
// cwd the directory the session started in, where the caller has it; ""
// leaves doctor to find each.
func (r *runner) doctorInput(harness, cwd string) doctor.Input {
	return doctor.Input{
		Dir: r.dir, DirGiven: r.dir != "." && !r.dirFromHook, Cwd: cwd, Harness: harness, Version: r.env.Version, GOOS: r.env.GOOS,
		Getenv: r.env.Getenv, LookupEnv: r.env.LookupEnv, Home: r.env.UserHomeDir, Executable: r.env.Executable, LookPath: r.env.LookPath, Now: r.env.Now,
		Ancestry: r.env.Ancestry,
	}
}

// doctorConnect makes the handshake with the server cfg names, as every
// command's connection does, and closes it. Over SSH it also reads the
// server's time from who, which HTTPS's Date header gives doctor
// otherwise. Unlike connect, it sends nothing the outbox holds.
func (r *runner) doctorConnect(ctx context.Context, cfg *client.Config) (doctor.Access, error) {
	if err := r.refuseSession(); err != nil {
		return doctor.Access{}, err
	}
	opts := r.clientOptions()
	// doctor names the key exchange in its own report (reach, access).
	opts.Warn = nil
	c, err := client.DialConfig(ctx, cfg, opts)
	if err != nil {
		return doctor.Access{}, err
	}
	defer func() { _ = c.Close() }()
	a := doctor.Access{Principal: c.Principal(), Session: c.Session(), KeyExchange: c.KeyExchange()}
	if via, _ := cfg.Transport(r.env.Getenv); via == client.TransportSSH {
		// A server that took the handshake and never answers must not
		// hold doctor: the time is a nicety, and clock says when it is
		// not known.
		wctx, cancel := context.WithTimeout(ctx, doctorWhoTimeout)
		defer cancel()
		var who proto.WhoResult
		if err := c.Call(wctx, proto.OpWho, proto.WhoArgs{Limit: 1}, &who); err == nil {
			a.Now = who.Now
		}
	}
	return a, nil
}
