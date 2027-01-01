package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/release"
	"github.com/ariesworx/aries/internal/server"
	"github.com/ariesworx/aries/internal/version"
)

// releasesURL lists the releases, for fix lines.
const releasesURL = "https://github.com/" + release.Repo + "/releases"

// upgradeDeps is everything `ariesd upgrade` reaches outside the
// process, so tests can replace each piece.
type upgradeDeps struct {
	// current is the running version.
	current string
	// goos and goarch are the platform whose build is fetched.
	goos, goarch string
	// euid is the effective user id; upgrade refuses root.
	euid func() int
	// releases finds, downloads and verifies releases. Nil reads the
	// source that $ARIES_RELEASES or the releases setting names, which
	// is release.DefaultSource when neither is set, verifying with
	// verifier.
	releases *release.Client
	// verifier checks a release's signature when releases is nil.
	verifier release.Verifier
	// exe is the binary to replace; "" means this executable.
	exe string
	// check runs the staged binary and wants it to report tag.
	check func(ctx context.Context, path, tag string) error
	// clock says, with a *server.ClockBehindError, that the clock is
	// behind the server's history, so that serve may refuse to start.
	// Nil skips the question.
	clock func(ctx context.Context, env adminEnv, fl server.Settings, cfgPath string) error
	// migrations runs a staged release's `ariesd migrations`.
	migrations func(ctx context.Context, path string) (migrationSet, error)
	// schemas reads how far each schema the restarted daemon would
	// migrate has run.
	schemas func(ctx context.Context, env adminEnv, fl server.Settings, cfgPath string) ([]schemaAt, error)
	// reread reads again, after the restart, the schemas that schemas
	// read before it, for the migrations the restarted daemon ran.
	reread func(ctx context.Context, env adminEnv, fl server.Settings, cfgPath string, before []schemaAt) ([]schemaAt, error)
	// protocols runs a staged release's `ariesd protocols`, and clients
	// reads each project's registry for the sessions seen within window
	// that a server accepting r would refuse. A nil protocols skips the
	// question.
	protocols func(ctx context.Context, path string) (protoRange, error)
	clients   func(ctx context.Context, env adminEnv, fl server.Settings, cfgPath string, r protoRange, window time.Duration) ([]clientsAt, error)
	// dump writes a dump of the database to file, which exists, empty.
	dump func(ctx context.Context, s server.Settings, f *os.File) error
	// now is the time a dump is named by and a --dump is judged fresh by.
	now func() time.Time
	// restart restarts the systemd unit, and stop stops it.
	restart, stop func(ctx context.Context, unit string) error
	// readTOC reads what a dump given to --restore-dump holds, and
	// restore replaces the schemas of a plan with it, in one transaction.
	readTOC func(ctx context.Context, s server.Settings, f *os.File) (dumpTOC, error)
	restore func(ctx context.Context, s server.Settings, f *os.File, plan []restoreSchema) error
	// newEpoch runs the binary at path's `ariesd control new-epoch` with
	// flags, upgrade's own as newEpochFlags gives them, its lines to
	// stdout: the restored binary's, so that it writes to schemas at its
	// own migrations.
	newEpoch func(ctx context.Context, path string, flags []string, stdout io.Writer) error
	// probe handshakes with the daemon and returns its version.
	probe func(ctx context.Context, socket, project string) (string, error)
	// healthWait is how long to keep probing after a restart, and
	// healthEvery the pause between probes.
	healthWait, healthEvery time.Duration
}

// osUpgradeDeps are the real upgradeDeps: this build's version and
// platform, releases from the configured source checked against the
// built-in keys, systemctl, and the daemon's socket.
func osUpgradeDeps() upgradeDeps {
	return upgradeDeps{
		current: version.Version, goos: runtime.GOOS, goarch: runtime.GOARCH, euid: os.Geteuid,
		verifier: release.Ed25519{},
		check: func(ctx context.Context, path, tag string) error {
			return release.VersionCheck(tag)(ctx, path)
		},
		clock:      clockPreflight,
		migrations: runMigrations,
		schemas:    readSchemas,
		reread:     rereadSchemas,
		protocols:  runProtocols,
		clients:    readClients,
		dump:       pgDump,
		now:        time.Now,
		restart:    systemctlRestart,
		stop:       systemctlStop,
		readTOC:    pgTOC,
		restore:    pgRestore,
		newEpoch:   runNewEpoch,
		probe: func(ctx context.Context, socket, project string) (string, error) {
			return server.Probe(ctx, socket, project, version.Version)
		},
		healthWait: 30 * time.Second, healthEvery: 500 * time.Millisecond,
	}
}

// upgradeCmd runs `ariesd upgrade [--check [--since D]] [--to vX.Y.Z]
// [--rollback [--restore-dump FILE]] [--restart] [--dump FILE]`.
func upgradeCmd(ctx context.Context, env adminEnv, d upgradeDeps, args []string) error {
	var fl server.Settings
	var cfgPath, to, dumpFile, restoreFile, sinceFlag string
	var check, rollback, restart bool
	fs, err := adminFlags("upgrade", args, &fl, &cfgPath, func(fs *flag.FlagSet) {
		fs.StringVar(&fl.Socket, "socket", "", "unix socket path")
		fs.BoolVar(&check, "check", false, "print whether an upgrade is available; change nothing")
		fs.StringVar(&to, "to", "", "upgrade to this release instead of the latest")
		fs.BoolVar(&rollback, "rollback", false, "restore the binary the last upgrade replaced")
		fs.BoolVar(&restart, "restart", false, "restart the systemd unit (systemd_unit, default ariesd) and health-check it")
		fs.StringVar(&dumpFile, "dump", "", "a dump taken in the last hour, which upgrade checks instead of taking its own before migrations")
		fs.StringVar(&restoreFile, "restore-dump", "", "with --rollback, stop ariesd and restore this dump, taken before the upgrade, first")
		fs.StringVar(&sinceFlag, "since", "", "with --check, the window of sessions to name those the release would refuse (default 7d)")
	})
	if err != nil {
		return err
	}
	since := defaultClientsSince
	if sinceFlag != "" {
		if !check {
			return usageError("--since is for --check")
		}
		if since, err = proto.ParseDuration(sinceFlag); err != nil {
			return usageError(fmt.Sprintf("--since %q is %v", sinceFlag, err))
		}
	}
	switch {
	case fs.NArg() > 0:
		return usageError("upgrade takes no arguments; use --to vX.Y.Z")
	case rollback && (check || to != ""):
		return usageError("--rollback cannot be combined with --check or --to")
	case dumpFile != "" && (check || rollback):
		return usageError("--dump is for an upgrade; --check and --rollback take no dump (--rollback restores one with --restore-dump)")
	case restoreFile != "" && !rollback:
		return usageError("--restore-dump is for --rollback")
	case to != "" && !release.TagPattern.MatchString(to):
		return usageError(fmt.Sprintf("--to %q is not a release version (vMAJOR.MINOR.PATCH)", to))
	}
	if d.goos != "linux" {
		return errors.New("ariesd upgrade runs on the Linux server only; fix: run it there, as the user ariesd runs as")
	}
	// A rollback reads the config file leniently on what this release
	// refuses without crypto: legacy_signing: allow (ACME, a legacy type
	// in keys: accept:): the file is the older release's, and refusing
	// it would leave no way back.
	fl.LenientLegacy = rollback
	s, err := server.ResolveSettings(fl, cfgPath, env.getenv)
	if err != nil {
		return err
	}
	unit := s.SystemdUnit
	// A restore stops the daemon and starts it again: it restarts.
	if (restart || restoreFile != "") && unit == "" {
		unit = "ariesd"
	}
	if !check && d.euid() == 0 {
		return errors.New("ariesd upgrade refuses to run as root: the new binary would be root's, and the health check " +
			"must connect as the daemon's user; fix: run it as that user (sudo -u USER ariesd upgrade)")
	}
	exe := d.exe
	if exe == "" && !check {
		if exe, err = release.Executable(); err != nil {
			return fmt.Errorf("%w; fix: run the installed ariesd, not a temporary build", err)
		}
	}
	if rollback && restoreFile != "" {
		return rollbackRestore(ctx, env, d, fl, cfgPath, s, unit, exe, restoreFile)
	}
	if rollback {
		return upgradeRollback(ctx, env, d, s, unit, exe)
	}

	rels, err := upgradeSource(env, d, s)
	if err != nil {
		return err
	}
	cur := d.current
	var rel *release.Release
	if to != "" {
		rel, err = rels.ByTag(ctx, to)
	} else {
		rel, err = rels.Latest(ctx)
	}
	if err != nil {
		if errors.Is(err, release.ErrNotFound) && to != "" {
			return fmt.Errorf("no release %s: %w; fix: pick a version that %s holds", to, err, rels.Location())
		}
		return fmt.Errorf("read the release: %w; fix: check the server can reach %s (HTTPS_PROXY is honored)", err, rels.Location())
	}
	cmp, ok := proto.CompareVersions(cur, rel.Tag)
	ok = ok && release.TagPattern.MatchString(cur)
	if check {
		state := "up to date"
		switch {
		case !ok:
			state = "dev build; install a release to upgrade"
		case cmp < 0:
			state = "run ariesd upgrade"
		}
		_, _ = fmt.Fprintf(env.stdout, "ariesd %s, %s %s: %s\n", cur, targetWord(to), rel.Tag, state)
		if d.clock != nil {
			// What the next start would find, upgraded or not.
			err := d.clock(ctx, env, fl, cfgPath)
			behind, isBehind := errors.AsType[*server.ClockBehindError](err)
			switch {
			case isBehind && s.ClockBehind == server.ClockStop:
				_, _ = fmt.Fprintf(env.stdout, "clock: ARIESD WILL NOT START AGAIN as things are: %v\n", behind)
			case isBehind:
				_, _ = fmt.Fprintf(env.stdout, "clock: ariesd will start with a warning (clock_behind: warn): %v\n", behind)
			case err != nil:
				_, _ = fmt.Fprintf(env.stdout, "clock: not checked against the server's history: %v\n", err)
			default:
				_, _ = fmt.Fprintln(env.stdout, "clock: not behind the server's history")
			}
		}
		if ok && cmp < 0 {
			checkRelease(ctx, env, d, fl, cfgPath, rels, rel, since)
		}
		return nil
	}
	switch {
	case !ok:
		return fmt.Errorf("this ariesd is a development build (%s), which never upgrades itself; fix: install a release from %s", cur, releasesURL)
	case cmp == 0:
		_, _ = fmt.Fprintf(env.stdout, "ariesd %s is up to date\n", cur)
		return nil
	case cmp > 0 && to == "":
		_, _ = fmt.Fprintf(env.stdout, "ariesd %s is up to date (newer than the latest release, %s)\n", cur, rel.Tag)
		return nil
	case cmp > 0:
		return fmt.Errorf("%s is older than the running %s, and migrations only go forward; fix: use --rollback to return to the binary the last upgrade replaced", to, cur)
	}

	bin, err := rels.Fetch(ctx, rel, "ariesd", d.goos, d.goarch)
	if err != nil {
		return fetchFailure(rel.Tag, err)
	}
	if d.clock != nil {
		err := d.clock(ctx, env, fl, cfgPath)
		behind, isBehind := errors.AsType[*server.ClockBehindError](err)
		switch {
		case isBehind && s.ClockBehind == server.ClockStop:
			// The restarted daemon would refuse to start, and the health
			// check would then blame the release and put the old binary
			// back.
			return fmt.Errorf("nothing was changed: ariesd would not start again after this upgrade, whatever its version: %w", behind)
		case isBehind:
			_, _ = fmt.Fprintf(env.stderr, "ariesd: warning: %v\n", behind)
		case err != nil:
			return fmt.Errorf("check the clock against the server's history before upgrading: %w; fix: nothing was changed; make sure Postgres is running and retry", err)
		}
	}
	var dumped string
	var plan migrationPlan
	swap := release.Swap{Exe: exe, GOOS: d.goos, Check: func(ctx context.Context, p string) error {
		if err := d.check(ctx, p, rel.Tag); err != nil {
			return err
		}
		// The release is verified and staged, and nothing is installed:
		// ask it what it migrates, and dump first if anything.
		var err error
		plan, err = planMigrations(ctx, env, d, fl, cfgPath, p)
		if err != nil {
			return dumpRefusal{fmt.Errorf("read how far the database has migrated: %w; fix: nothing was changed; make sure Postgres is running and retry", err)}
		}
		if !plan.needsDump() {
			return nil
		}
		plan.print(env.stdout, rel.Tag)
		if dumped, err = dumpBeforeMigrations(ctx, env, d, s, dumpFile, cur, rel.Tag); err != nil {
			return dumpRefusal{err}
		}
		_, _ = fmt.Fprintf(env.stdout, "dump: %s (%s), from which to restore the database if you leave %s\n", dumped, statDump(dumped), rel.Tag)
		return nil
	}}
	if err := swap.Install(ctx, bin); err != nil {
		if dr, ok := errors.AsType[dumpRefusal](err); ok {
			return dr.error
		}
		return swapFailure(exe, err)
	}
	if unit == "" {
		_, _ = fmt.Fprintf(env.stdout, "installed ariesd %s (was %s); restart it to run the new version: sudo systemctl restart ariesd\n",
			rel.Tag, cur)
		if plan.needsDump() {
			_, _ = fmt.Fprintln(env.stdout, "migrations: they run when ariesd starts again; then read them with ariesd status --schema")
		}
		return nil
	}
	// What the restarted daemon migrated, read from the schemas
	// themselves, whether or not it then answered: a release that failed
	// its health check may have migrated what the old binary refuses.
	// It returns how many migrations the release carries have not run.
	applied := func() int {
		after, err := d.reread(ctx, env, fl, cfgPath, plan.schemas)
		if err != nil {
			_, _ = fmt.Fprintf(env.stdout, "migrations applied: not read: %v; fix: read them with ariesd status --schema\n", err)
			return 0
		}
		return printApplied(env.stdout, plan, plan.schemas, after)
	}
	herr := restartHealthy(ctx, d, s, unit, rel.Tag)
	if herr == nil {
		_, _ = fmt.Fprintf(env.stdout, "ariesd upgraded %s -> %s (%s restarted and healthy)\n", cur, rel.Tag, unit)
		if n := applied(); n > 0 {
			// The daemon answers, yet a schema does not record what the
			// release migrates: the upgrade is not what it claims.
			return fmt.Errorf("ariesd %s is running, but %d of its migrations did not run, as the lines above name; fix: nothing was rolled back; "+
				"check `journalctl -u %s` and `ariesd status --schema`, then restart %s to run them", rel.Tag, n, unit, unit)
		}
		return nil
	}
	applied()
	// Put the old binary back and restart it, then say what happened.
	if err := swap.Rollback(); err != nil {
		return fmt.Errorf("ariesd %s is unhealthy (%w), and restoring %s failed: %w; fix: copy %s over %s by hand, then restart %s",
			rel.Tag, herr, cur, err, swap.Prev(), exe, unit)
	}
	if err := restartHealthy(ctx, d, s, unit, cur); err != nil {
		backup := "the backup taken before the upgrade"
		if dumped != "" {
			backup = dumped
		}
		return fmt.Errorf("ariesd %s is unhealthy (%w); restored %s, which is not healthy either (%w); fix: check `journalctl -u %s`; the old binary refuses a schema the new one migrated, so restore that from %s (docs/server.md, Restore)",
			rel.Tag, herr, cur, err, unit, backup)
	}
	return fmt.Errorf("ariesd %s is unhealthy (%w); restored %s, which is running; fix: check `journalctl -u %s` and report it at %s",
		rel.Tag, herr, cur, unit, releasesURL)
}

// checkRelease fetches rel, stages it beside the binary as an upgrade
// would, asks it what it migrates and which protocols it accepts, and
// removes it: what `upgrade --check` reports on its migrations and
// clients lines. A release it cannot stage is reported on both.
func checkRelease(ctx context.Context, env adminEnv, d upgradeDeps, fl server.Settings, cfgPath string, rels *release.Client, rel *release.Release, since time.Duration) {
	p, err := stageRelease(ctx, d, rels, rel)
	if err != nil {
		_, _ = fmt.Fprintf(env.stdout, "migrations: not checked: %v\n", err)
		if d.protocols != nil {
			_, _ = fmt.Fprintf(env.stdout, "clients: not checked: %v\n", err)
		}
		return
	}
	defer func() { _ = os.Remove(p) }()
	if plan, err := planMigrations(ctx, env, d, fl, cfgPath, p); err != nil {
		_, _ = fmt.Fprintf(env.stdout, "migrations: not checked: %v\n", err)
	} else {
		plan.print(env.stdout, rel.Tag)
	}
	if d.protocols != nil {
		checkClients(ctx, env.stdout, env, d, fl, cfgPath, p, rel.Tag, since)
	}
}

// stageRelease fetches rel and stages it beside the binary, returning
// the staged file's path, which the caller removes.
func stageRelease(ctx context.Context, d upgradeDeps, rels *release.Client, rel *release.Release) (string, error) {
	exe := d.exe
	if exe == "" {
		var err error
		if exe, err = release.Executable(); err != nil {
			return "", err
		}
	}
	bin, err := rels.Fetch(ctx, rel, "ariesd", d.goos, d.goarch)
	if err != nil {
		return "", fetchFailure(rel.Tag, err)
	}
	return release.Swap{Exe: exe, GOOS: d.goos}.Stage(bin)
}

// upgradeSource returns d.releases, or the client for the source that
// $ARIES_RELEASES names, then the releases setting, then
// release.DefaultSource. The variable is the one aries and install.sh read.
func upgradeSource(env adminEnv, d upgradeDeps, s server.Settings) (*release.Client, error) {
	if d.releases != nil {
		return d.releases, nil
	}
	location, from := env.getenv(release.EnvReleases), "$"+release.EnvReleases
	if location == "" {
		location, from = s.Releases, "releases: in the config file"
	}
	c, err := release.Open(location, d.verifier)
	if err != nil {
		return nil, fmt.Errorf("%s: %w; fix: nothing was changed; remove it to read releases from the default, or set it to where your mirror is (docs/server.md, Upgrades)", from, err)
	}
	return c, nil
}

// targetWord names the release --check compares with: the --to target, or
// the latest.
func targetWord(to string) string {
	if to != "" {
		return "target"
	}
	return "latest"
}

// upgradeRollback restores the binary the last upgrade replaced, then
// restarts and health-checks unit when there is one.
func upgradeRollback(ctx context.Context, env adminEnv, d upgradeDeps, s server.Settings, unit, exe string) error {
	swap := release.Swap{Exe: exe, GOOS: d.goos}
	if err := swap.Rollback(); err != nil {
		if errors.Is(err, release.ErrNoPrevious) {
			return fmt.Errorf("%w; fix: nothing to roll back (already rolled back, or never upgraded); install the release you want with --to", err)
		}
		return swapFailure(exe, err)
	}
	if unit == "" {
		_, _ = fmt.Fprintf(env.stdout, "restored the previous ariesd at %s; restart it to run it: sudo systemctl restart ariesd\n", exe)
		return nil
	}
	if err := restartHealthy(ctx, d, s, unit, ""); err != nil {
		return fmt.Errorf("restored the previous ariesd, but it is not healthy: %w; fix: check `journalctl -u %s`", err, unit)
	}
	_, _ = fmt.Fprintf(env.stdout, "restored the previous ariesd; %s restarted and healthy\n", unit)
	return nil
}

// restartHealthy restarts unit and probes the daemon until it answers as
// want ("" accepts any version) or healthWait passes.
//
// A server of one project answers once it has opened and migrated its
// store. A server of many (control_schema) opens every active project's
// database before it listens, and refuses the probe while any of them
// has failed to open; it answers for the server, whatever project the
// probe names, so the config file's project need not be active, or set.
func restartHealthy(ctx context.Context, d upgradeDeps, s server.Settings, unit, want string) error {
	if s.Project == "" && s.ControlSchema == "" {
		return errors.New("no project configured, so the daemon cannot be health-checked; fix: set project: in the config file")
	}
	if err := d.restart(ctx, unit); err != nil {
		return err
	}
	deadline := time.Now().Add(d.healthWait)
	for {
		v, err := d.probe(ctx, s.Socket, s.Project)
		switch {
		case err == nil && (want == "" || v == want):
			return nil
		case err == nil:
			err = fmt.Errorf("the daemon reports %s, want %s", v, want)
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("health check: %w", err)
		}
		t := time.NewTimer(d.healthEvery)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// systemctlRestart restarts unit. The admin runs upgrade as the daemon's
// user, so the restart goes through sudo -n, which fails rather than
// prompting when no sudoers rule allows it.
func systemctlRestart(ctx context.Context, unit string) error {
	err := systemctl(ctx, "restart", unit)
	if err != nil && server.UnitPattern.MatchString(unit) {
		return fmt.Errorf("%w; fix: allow it in sudoers (USER ALL=(root) NOPASSWD: /usr/bin/systemctl restart %s)", err, unit)
	}
	return err
}

// systemctl runs `sudo -n systemctl VERB UNIT`, verb being restart or
// stop, and gives it two minutes.
func systemctl(ctx context.Context, verb, unit string) error {
	if !server.UnitPattern.MatchString(unit) {
		return fmt.Errorf("%q is not a systemd unit name", unit)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "sudo", "-n", "systemctl", verb, unit).CombinedOutput() //nolint:gosec // verb is ours, unit matches UnitPattern
	if err != nil {
		return fmt.Errorf("sudo -n systemctl %s %s: %w: %s", verb, unit, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// fetchFailure explains a failed fetch of release tag, with a fix for each
// kind of failure. Nothing has changed yet when it is called.
func fetchFailure(tag string, err error) error {
	switch {
	case errors.Is(err, release.ErrNoKey):
		return fmt.Errorf("cannot verify ariesd %s: %w; fix: nothing was changed; this build cannot verify releases, so install one by hand (README, Install)", tag, err)
	case errors.Is(err, release.ErrSignature), errors.Is(err, release.ErrMismatch):
		return fmt.Errorf("ariesd %s failed verification: %w; fix: nothing was changed; do not install it by hand, and report it at %s", tag, err, releasesURL)
	case errors.Is(err, release.ErrNotFound):
		return fmt.Errorf("ariesd %s: %w; fix: nothing was changed; pick a release with a linux build, or build from source", tag, err)
	}
	return fmt.Errorf("download ariesd %s: %w; fix: nothing was changed; check the network (HTTPS_PROXY is honored) and retry", tag, err)
}

// swapFailure explains a failed install or rollback of exe.
func swapFailure(exe string, err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("cannot replace %s: %w; fix: run as the user who owns %s (the user ariesd runs as)", exe, err, filepath.Dir(exe))
	}
	return fmt.Errorf("replace %s: %w; fix: retry; if it persists, reinstall from %s", exe, err, releasesURL)
}
