package relay

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
)

// Exit codes, as aries's: 0 ok, 1 a failure, 2 a mistake on the command
// line.
const (
	ExitOK      = 0
	ExitFailure = 1
	ExitUsage   = 2
)

// CommandEnv is the process the relay runs in; main fills it.
type CommandEnv struct {
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	Hostname       func() (string, error)
	Version        string
}

// Command runs aries-relay with args, the command line after the
// program's name, and returns its exit code. Its log goes to Stderr, and
// the stdout adapter's events to Stdout.
func Command(ctx context.Context, args []string, env CommandEnv) int {
	fs := flag.NewFlagSet("aries-relay", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintf(env.Stderr, "usage: aries-relay [-config FILE] [-check] [-version]\n\n"+
			"aries-relay carries the event logs of the projects its config names, and the events\n"+
			"ariesd's sink POSTs to it, to a bus (docs/relay.md).\n\n")
		fs.PrintDefaults()
	}
	path := fs.String("config", DefaultConfig, "the config `file`")
	check := fs.Bool("check", false, "check the config, print what it says, and exit")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(env.Stderr, "aries-relay takes no argument, and was given %q\n", fs.Arg(0))
		fs.Usage()
		return ExitUsage
	}
	if *showVersion {
		_, _ = fmt.Fprintf(env.Stdout, "aries-relay %s\n", env.Version)
		return ExitOK
	}
	cfg, err := Load(*path)
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, err)
		return ExitFailure
	}
	if *check {
		projects := "projects"
		if len(cfg.Projects) == 1 {
			projects = "project"
		}
		receiver := "no receiver"
		if cfg.Receiver.Listen != Off {
			receiver = "receiving on " + cfg.Receiver.Listen
		}
		_, _ = fmt.Fprintf(env.Stdout, "aries-relay: %s is good: %d %s, read every %s, to %s, %s\n",
			*path, len(cfg.Projects), projects, cfg.PollInterval, cfg.Adapter, receiver)
		return ExitOK
	}
	machine := "aries-relay"
	if env.Hostname != nil {
		if h, err := env.Hostname(); err == nil && h != "" {
			machine = h
		}
	}
	log := slog.New(slog.NewTextHandler(env.Stderr, nil))
	if err := Run(ctx, cfg, RunEnv{Version: env.Version, Getenv: env.Getenv, Machine: machine, Logger: log, Stdout: env.Stdout}); err != nil {
		_, _ = fmt.Fprintln(env.Stderr, err)
		return ExitFailure
	}
	return ExitOK
}
