// Command aries-relay carries Aries's events to a bus
// (docs/relay.md, docs/design/event-export.md §4): each project's event
// log, read durably by seq from one ariesd through the op `events`, and
// the events ariesd's sink POSTs to it. It is a binary of its own: aries
// and ariesd link none of it.
//
// It exits 0 when stopped by an interrupt or SIGTERM, 1 on a failure and
// 2 on a mistake on the command line. The work is all in
// [relay.Command]; main only hands it the process's streams,
// environment and version, and a context that ends on a signal.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/ariesworx/aries/internal/relay"
	"github.com/ariesworx/aries/internal/version"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := relay.Command(ctx, os.Args[1:], relay.CommandEnv{
		Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv, Hostname: os.Hostname, Version: version.Version,
	})
	stop() // not deferred: os.Exit skips deferred calls
	os.Exit(code)
}
