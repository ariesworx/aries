# AppArmor profiles for ariesd

Optional hardening for an Aries server on Ubuntu, whose mandatory
access control is AppArmor. The server guide says how to install, use
and remove them:
[Confine ariesd with AppArmor](../../docs/server.md#confine-ariesd-with-apparmor).

| File | Installed as | Holds |
|---|---|---|
| `ariesd` | `/etc/apparmor.d/ariesd` | Two profiles: `ariesd-serve` and `ariesd-admin` |
| `ariesd-stdio` | `/etc/apparmor.d/ariesd-stdio`, only with SSH on | The bridge's profile, `ariesd-stdio` |
| `ariesd-default` | `/etc/apparmor.d/ariesd-default`, only with SSH off | The profile of the binary's path in the bridge's place, `ariesd-default`: the operator's rules |
| `abstractions/ariesd-admin` | `/etc/apparmor.d/abstractions/ariesd-admin` | The operator's rules, which `ariesd-admin` and `ariesd-default` both include |
| `tunables/ariesd` | `/etc/apparmor.d/tunables/ariesd` | The paths the profiles name, each in one place, for a server that moved one |

## Why these profiles

The one binary is the daemon, sshd's forced command and the operator's
tool, and AppArmor chooses a profile by a program's path, never by its
arguments.

| Profile | Chosen by | For |
|---|---|---|
| `ariesd-stdio` | The binary's path, `/opt/aries/bin/ariesd`, which `/usr/local/bin/ariesd` links to: AppArmor resolves the link | `ariesd stdio`, the bridge sshd runs for every connection, and `ariesd status`. Installed only with SSH on |
| `ariesd-default` | The binary's path, with SSH off, in the bridge's place | Whatever runs from the path with no profile asked for: `ariesd status` and the operator's commands run without `aa-exec`. It has the operator's rules, so those commands are confined either way. Installed only with SSH off |
| `ariesd-serve` | The unit's `AppArmorProfile=ariesd-serve` | `ariesd serve`, the daemon |
| `ariesd-admin` | The operator: `aa-exec -p ariesd-admin -- ariesd …` | `control init`, `import-bd`, `export-bd`, `export`, `upgrade`, `status --schema` |

- **The path carries the smallest profile**, because sshd runs the
  bridge with no way to ask for another, and outside the systemd unit:
  the unit's `ProtectSystem` and the rest do not reach it. The bridge
  may read the config file and connect to the daemon's socket.
- **With SSH off the path carries `ariesd-default`.** Nothing runs as
  sshd's forced command, so the bridge's profile, in a file of its own,
  is not installed (transport.md §11.1), and `install-server.sh
  --disable-ssh` unloads and removes it. The path would then carry no
  profile, and `ariesd status`, and an operator's command run without
  `aa-exec`, would run unconfined, the case that was open while HTTPS
  was the only transport; `ariesd-default` is the operator's rules
  attached to the path. AppArmor attaches one profile to a path, so the
  bridge's and this are never loaded together, and the installer swaps
  them. Both read `local/ariesd-admin` for the operator's own rules.
  Not run on an enforcing kernel here: CI parses the three files, and
  the P5 machine run (aries-4734lnht) is what loads them.
- **The daemon gets its own**, because it reaches Postgres and alone
  writes the keys file. With one profile for both, the bridge could do
  both.
  It is also what listens on the loopback port for metrics and health,
  posts metrics to a collector, and writes to systemd's notify socket
  ([Observability](../../docs/server.md#observability)).
- **`ariesd status` runs under the bridge's** with SSH on, by the path alone: it
  reads the config file and connects to the daemon's socket, which is
  all the bridge may do, so it needs no rule and no `aa-exec`. It is run
  as the `aries` user (`sudo -u aries -H ariesd status`). root
  cannot run it directly: the config file is the `aries` user's, mode
  0600, and the bridge's profile gives root no capability to read it.
  `ariesd status --schema` is the operator's: it reads the database,
  which the bridge's profile does not reach, so with SSH on it runs
  through `aa-exec -p ariesd-admin --`, as `upgrade` does. That has not
  been run on a confined server.
- **The operator's commands get the widest**, because `upgrade` reaches
  the network, replaces the binary and runs `sudo`, which nothing that
  listens should be able to do. With SSH on, a command run without
  `aa-exec` gets the bridge's profile and is refused; with SSH off it
  gets `ariesd-default`, the same rules.
- No profile may change to another, and neither the bridge nor the
  daemon may run a program.

Each profile ends with explicit `audit deny` rules for what ariesd
must never do: write its config file or `authorized_keys`, write its
binary (but for the operator's profile), read under `/home` or `/root`,
trace another process, or mount. The bridge and the daemon are denied
every capability, but the daemon's net_bind_service, for the HTTPS
listener's port; the operator's profile has one, so that root can read
the config file for `upgrade --check`. Unix permissions allow the first
three, since the `aries` user owns those files.

## How they were written and tested

On 12 October 2026, on Ubuntu 24.04.5 (kernel 6.8.0-142, AppArmor
4.0.1, systemd 255, OpenSSH 9.6p1), arm64, in a virtual machine set up
by following the server guide. amd64 was not tested.

1. **Stock state.** `aa-status` showed 117 profiles and none for sshd;
   sshd, its children and ariesd ran `unconfined`.
2. **Complain mode, empty profiles**, to see everything ariesd does,
   with the kernel log's rate limit off (`sysctl -w
   kernel.printk_ratelimit=0`; with the default, 135 lines of some
   15,000 were kept). The rules were then written by hand from that
   list and from the code.
3. **Complain mode, the written profiles.** Nothing was logged in
   correct use.
4. **Enforce mode.** 76 checks (issues, a second project, keys from the
   control database, a key removed, a principal disabled, the
   operator's commands, restarts) passed with no line in the kernel
   log, before and after a reboot.
5. **Negative tests**, each refused and logged as `DENIED`: a config
   file at another path; `/etc/shadow` as root; the keys file and the
   socket at other paths; appending to the config file and to
   `authorized_keys`, and running a program, from a shell inside each
   profile; the bridge reaching the database or the network; the daemon
   replacing the binary; the operator's profile writing into `.ssh` or
   outside the top of the home directory; one profile changing to
   another.

What complain mode taught:

- **`attach_disconnected` is required.** The daemon binds its socket
  inside the mount namespace systemd gives the unit, so to the bridge
  the socket's path does not start at the root. AppArmor refuses such a
  path even in complain mode (`Failed name lookup - disconnected path`),
  and every `aries` command answered `ariesd is not running on the
  server`.
- **Go reads the cgroup's CPU limit** at start (`/proc/PID/cgroup`,
  `/proc/PID/mountinfo`, `cpu.max` under `/sys/fs/cgroup`).
- **A unix socket with a path is a file to AppArmor here.** The bridge
  and the daemon needed `rw` on the socket and no rule naming each
  other.
- **Files a shell opens are not checked again.** A terminal, a pipe or
  a redirection opened by the operator's unconfined shell works under
  any profile, so the profiles need no rule for terminals.
- **`upgrade` looks at every directory above the binary** to resolve
  links, which is why the tunables name them.
- **sudo cannot run inside a profile** without that profile holding
  root's capabilities, so the operator's profile runs it unconfined
  (`Ux`): what it may then do is what sudoers allows the `aries`
  user, in the guide one `systemctl restart`.

## What the telemetry needed

Slice O1 of the observability work was run on the same machine on 12
October 2026, with the three profiles enforced, the unit of the guide
(`Type=notify`, `WatchdogSec=120`), a listener on `127.0.0.1:9464` and
a throwaway OTLP receiver (Python's `http.server`) on the machine.

| What ariesd does | Needs |
|---|---|
| Tells systemd it is ready, stopping and alive | **A new rule**, `@{run}/systemd/notify w,` in `ariesd-serve`. Without it the daemon serves, logs `could not tell systemd the daemon is ready … permission denied`, and the unit stays `activating` until `TimeoutStartSec`, when systemd stops it and starts it again. The kernel log has `operation="sendmsg" … name="/run/systemd/notify"` |
| Listens on a loopback TCP port | Nothing new: `network inet stream` already covered it |
| Posts metrics to a collector at an address, or at a name `/etc/hosts` holds | Nothing new |
| Posts metrics to a collector whose name needs DNS | Then, the two UDP lines in `local/ariesd-serve`; since Postgres, the profile has them ([below](#what-postgres-needed)). Without them the export fails (`lookup … dial udp 127.0.0.53:53: socket: permission denied`), is logged once, and nothing else is affected |
| Posts metrics over HTTPS | Then, `include <abstractions/ssl_certs>` in `local/ariesd-serve`, so that it can read the machine's certificate authorities; since Postgres, the profile has it. Without it the export fails (`x509: failed to load system roots and no roots provided; open /etc/ssl/certs/ca-certificates.crt: permission denied`), and the kernel log has the denied read |
| `ariesd status` | Nothing new, under the bridge's profile |

The 76 checks of the run above passed again with all of this on, across
a cold boot, with no line in the kernel log; the two refusals that are
logged are root, and another user with a config file of her own, running
`ariesd status`.

So metrics sent **straight to a hosted backend** then needed three
lines the profile left out, since the daemon otherwise spoke to no
machine by name and read no certificate:

```text
# /etc/apparmor.d/local/ariesd-serve
network inet dgram,
network inet6 dgram,
include <abstractions/ssl_certs>
```

then `apparmor_parser -r /etc/apparmor.d/ariesd` and a restart. A
collector on the machine, which the guide gives first, needs none of
them. The profile has all three since Postgres
([below](#what-postgres-needed)); the lines may stay in `local/`. HTTPS was run against a receiver on the machine with a
certificate from a private authority added to the machine's trust
store, not against a real backend.

## What traces need

Slice O2 of the observability work has the daemon export traces to the
same collector, and name people on them by a stand-in made with a key
it keeps in a file ([Traces](../../docs/server.md#traces)). It was run
on the same machine on 12 October 2026, with the three profiles
enforced, the guide's unit and its drop-in for the key's directory, and
a throwaway OTLP receiver (Python's `http.server`) on the machine.

| What ariesd does | Needs |
|---|---|
| Posts traces to a collector | Nothing new: the rules that carry metrics carry them. A hosted backend needs the same three lines in `local/ariesd-serve` as for metrics; that was not run again for traces |
| Makes the stand-in key once, and reads it at each start | **A new rule**, `owner @{ariesd_principals_key} rw,` in `ariesd-serve`, and the tunable it names, `/var/lib/aries/telemetry/principals.key`. The rule names the one file, not its directory, which the guide's step 5 and the installer make. Since v0.11.0 the daemon makes the key at start whether it exports traces or not, since its journal names principals by the same stand-ins; the rule is unchanged. Without it the daemon runs as before, its journal writes `unavailable` for every principal and its traces say nothing about who: its log has `telemetry: spans say nothing about who …` with `cause: it cannot be made: permission denied`, its status report says the same, and the kernel log has `operation="mknod" … name="/var/lib/aries/telemetry/principals.key" … requested_mask="c"` |

With the rule loaded, by `apparmor_parser -r` and with no restart, the
daemon made the key at its next look, half a minute later, with mode
0600, and its spans carried stand-ins from then on. In an earlier run
of the same day it read the key again at a restart and made a new one
after the file was deleted. The 76 checks of the runs above passed with
traces on, and nothing was denied.

The bridge's and the operator's profiles had no rule for the file, so
neither could read it: the operator's allows the top of the home
directory, and the key is one level down. Both were tried as the
`aries` user, who owns the file, and both were refused and logged as
`DENIED`. The bridge's profile still has none.

Since v0.12.0 the operator's commands read the key too: control init,
invite and new-epoch, and import-bd, record the operator's machine by
its stand-in under `record_machine: hash`, and a command that migrates
a schema hashes the machine names stored before `record_machine`. So
`abstractions/ariesd-admin` has `owner @{ariesd_principals_key} r,`,
read only; the daemon alone makes the file. v0.12.0 shipped without the
rule: p5-machine on 2 January 2027 found three
`operation="open" profile="ariesd-admin" name="/var/lib/aries/telemetry/principals.key" … requested_mask="r"`
denials on each runner, two from `control init` and one from
`upgrade --check`. Refused, the read is quiet: those events record the
machine as `unknown`, and such a migration refuses. The commands now
read the key only when they first hash a machine, so only a command
that migrates or writes events opens it: a read-only one, such as
`upgrade --check`, does not. With the rule, p5-machine passed on
2 January 2027 on Ubuntu 24.04, amd64 and arm64: the installer's
`control init` and then `upgrade --check` under `ariesd-admin`, with no
denial of an ariesd profile.

## On Ubuntu 26.04

Run on 14 October 2026 on Ubuntu 26.04.1 (kernel 7.0.0-34, AppArmor
5.0.2, systemd 259, OpenSSH 10.2p1, sudo-rs as `sudo`), arm64, in a
fresh virtual machine set up by `install-server.sh --apparmor`. The
profiles parse under AppArmor 5 with their `abi <abi/4.0>`. Two things
differ from 24.04, and the profiles changed for both:

| What differs | What it did | The change |
|---|---|---|
| `kernel.apparmor_restrict_unprivileged_unconfined` is 1 (0 on 24.04). A process that is not root and changes to a profile gets the profile stacked on `unconfined` | The daemon runs as `ariesd-serve//&unconfined (enforce)` (systemd changes profile after `User=aries`), and the operator's commands as `ariesd-admin//&unconfined` (`aa-exec` as `aries`). As root, `aa-exec` still gives a plain label, and with the sysctl at 0 so do both; `no_new_privs` and sudo-rs played no part. `abstractions/base` lets a profile signal `@{profile_name}`, which the stacked label is not, so the kernel refused the Go runtime's `SIGURG` to its own threads: `operation="signal" … signal=urg peer="ariesd-serve//&unconfined"`, three times in the daemon's first half minute | `signal peer=@{profile_name}//&unconfined,` in `ariesd-serve` and `ariesd-admin`. A throwaway pair of profiles entered as another user, alike but for that rule, showed it needed and enough: without it a signal to the process's own label was refused and logged, with it allowed |
| `sudo` is sudo-rs: `/usr/bin/sudo` leads to `/usr/lib/cargo/bin/sudo`, or to `/usr/bin/sudo.ws` where the machine chose the original | `upgrade --rollback --restart` under `ariesd-admin` restored the binary and could not restart the unit: `exec` of `/usr/lib/cargo/bin/sudo` denied, since AppArmor names the file a link leads to | `/usr/bin/sudo.ws rUx,` and `/usr/lib/cargo/bin/sudo rUx,` beside `/usr/bin/sudo rUx,`. Then the same command restarted the unit and found it healthy with either `sudo` |

The bridge, attached by its path, is a plain `ariesd (enforce)`: the
stack comes only from a change of profile. A stack allows only what
each of its profiles allows, and under `ariesd-admin//&unconfined` a
write into `.ssh` was still refused. With the changed profiles, the
installer's checks, 300 requests from three clients at a time, the
operator's commands and two cold boots that were checked logged
nothing of ariesd's. The same profiles were run on a fresh 24.04
machine the same day: plain labels, the same checks, no denial.

Ubuntu 26.04 also ships profiles for many of its own programs, which
log refusals of their own (`who` and `systemd-detect-virt` at boot, on
this machine); look for ariesd's with
`journalctl -k -g 'apparmor="DENIED".*profile="ariesd'`.

## What is not covered

- **A real upgrade.** A build from source refuses to upgrade itself, so
  the download, the signature check and the swap to a new binary did
  not run. `upgrade --check` and `--rollback` did, and so did each file
  operation of the swap by itself: creating the staged files, and
  running a staged binary for its version.
- **The keys file.** The daemon must write the file sshd reads keys
  from, and sshd accepts any line in it, so these profiles do not keep
  a daemon that has been taken over from letting a key in.
- **Addresses.** `ariesd-serve` may open TCP connections to any
  address. `apparmor_parser` accepted a rule naming an address and a
  port; whether the kernel enforces it was not tested, and the profiles
  do not rely on it. `IPAddressDeny=any` with `IPAddressAllow=localhost`
  in the unit was run and holds the daemon to loopback.
- **sshd**, which Ubuntu does not confine.
- **Postgres**, which runs as its own user, `postgres`, under its own
  unit, and which Ubuntu and the PostgreSQL project ship no profile
  for. None was written here.
- **The rules for Postgres under an enforcing kernel**
  ([below](#what-postgres-needed)).

## What Postgres needed

Aries moved its data to Postgres (design decision 79). On 15 October
2026 the profiles changed for it, and were checked with
`apparmor_parser -Q -K` under Ubuntu 24.04's parser (AppArmor 4.0.1)
and 26.04's (5.0.2), in containers. They were not loaded into an
enforcing kernel: Docker Desktop's has no AppArmor, and no virtual
machine was run for this change. Load them in complain mode first
(`apparmor_parser -r -C /etc/apparmor.d/ariesd`) and look for what they
would refuse, as the server guide says, before you enforce them.

| What ariesd does | The rule, in `ariesd-serve` and `ariesd-admin` |
|---|---|
| Reaches Postgres on the machine by its unix socket, `/var/run/postgresql/.s.PGSQL.5432`, as the guide's DSN names it | `@{ariesd_pg_socket}/.s.PGSQL.* rw,`, with the tunable at `/run/postgresql`, where `/var/run` leads. A socket with a path is a file to AppArmor, as the daemon's own is to the bridge |
| Reads the password file and the certificate authority a DSN names (`passfile=`, `sslrootcert=`), for a Postgres on another machine | `@{ariesd_db_files}/ r,` and `@{ariesd_db_files}/** r,`, with the tunable at `/etc/aries/postgres`. The bridge has no rule for them, though it reads the config file, so it has no way to the database |
| Reaches a Postgres on another machine, by name and over TLS | TCP was there (`network inet stream`). DNS (`network inet dgram`, `network inet6 dgram`) and the certificate authorities (`abstractions/ssl_certs`), which a managed Postgres's name and `sslmode=verify-full` need, are now in `ariesd-serve` always, as decision 85 chose for sign-in; `ariesd-admin` had them |
| Reads the database's figures for the status report | Nothing more: they come over the same connections |

What changed besides: the comments no longer name the database ariesd
used before, and the bridge's comment says what its config file may
hold, a DSN with a password, which it has no way to use.

## What the HTTPS listener needed

HTTPS became the transport a fresh server serves (design decision 86,
slice T1 of [transport.md](../../docs/design/transport.md)). On 16
October 2026 the profiles changed for it; how they were checked is in
the release notes of T1, and as for Postgres they were not loaded into
an enforcing kernel.

| What ariesd does | The rule |
|---|---|
| Listens on TCP, on port 443 by default | Nothing new for the listening: `network inet stream` was there. `ariesd-serve` gains `capability net_bind_service`, which the unit's drop-in (`AmbientCapabilities`) gives it for a port below 1024. Its blanket `audit deny capability` would win over that allow, so it now names the capabilities it denies with an audit line; any other is refused as before, since no rule allows it |
| Reads its certificate and key, `tls: mode: files` | `@{ariesd_tls}/ r,` and `@{ariesd_tls}/** r,`, with the tunable at `/etc/aries/tls` |
| Keeps ACME's account key and certificates, `tls: mode: acme` | `owner @{ariesd_acme}/ rw,` and `owner @{ariesd_acme}/** rw,`, with the tunable at `/var/lib/aries/acme`. Reaching the ACME server is `network inet stream`, DNS and `abstractions/ssl_certs`, all there since Postgres |
| Removes the keys file with SSH off | Nothing new: the rule that writes it lets it be removed |
| Signs people in at providers, `login: providers:` (slice T2) | `@{ariesd_login}/ r,` and `@{ariesd_login}/** r,` in `ariesd-serve`, with the tunable at `/etc/aries/login`, for each provider's `client_secret_file`, `ca_file` and `jwks_file`, which the guide puts there. Reaching a provider is `network inet stream`, DNS and `abstractions/ssl_certs`, there since Postgres |
| `control init` reads the first admin's key from `/etc/aries/admin.keys` with SSH off | `@{ariesd_admin_keys} r,` in `ariesd-admin` |
| Exports events, `events:` (event-export.md, slice E1) | `@{ariesd_events}/ r,` and `@{ariesd_events}/** r,` in `ariesd-serve`, with the tunable at `/etc/aries/events`, for `header_file` and `ca_file`. POSTing to the target is `network inet stream`, DNS and `abstractions/ssl_certs`, there since Postgres. Not loaded into an enforcing kernel for this change |

The bridge's profile, `ariesd`, is unchanged; with SSH off nothing runs
under it but `ariesd status`.

## What the dump before migrations needed

On 28 October 2026 `ariesd upgrade` began to take a dump of the
database before a release that migrates it (docs/server.md, Upgrades).
`ariesd-admin` changed for it; CI checks the rules' syntax with
`apparmor_parser -Q -K`, and they have not been loaded into an
enforcing kernel.

| What ariesd does | The rule, in `ariesd-admin` |
|---|---|
| Runs the staged release's `ariesd migrations` | Nothing new: it runs `version` there already (`.ariesd.new-*`, `ix`) |
| Runs `pg_dump` and `pg_restore --list` of the server's major version | `/usr/lib/postgresql/*/bin/pg_dump mrix,` and the same for `pg_restore`, under this profile, which reaches Postgres as the daemon does. `/usr/bin/pg_dump` is Ubuntu's `pg_wrapper`, a Perl script, which upgrade does not run |
| Writes the dump | `owner @{ariesd_dumps}/ rw,` and `owner @{ariesd_dumps}/* rw,`, with the tunable at `/var/lib/aries/upgrade-dumps`. With `upgrade_dumps:` set elsewhere, change the tunable |
| `ariesd export -o FILE` runs the same two and writes its dump | Nothing new where FILE is in the top of the home directory (`owner @{ariesd_home}/* rw,`) or in that directory; anywhere else needs a rule in `local/ariesd-admin` |
| Reads a dump given with `--dump FILE` | Nothing new where it is in that directory or the top of the home directory; anywhere else needs a rule in `local/ariesd-admin` |
| Restores a dump given with `--rollback --restore-dump FILE`: `pg_restore --file=-` into `psql --single-transaction`, and `sudo -n systemctl stop` first | `/usr/lib/postgresql/*/bin/psql mrix,`; the dump is read where `--dump`'s is; the stop is sudo's, as the restart is. Not run on a confined server |

## The bridge's profile, with SSH alone

On 16 October 2026 (slice S1 of
[transport.md](../../docs/design/transport.md)) the bridge's profile
moved to a file of its own, `ariesd-stdio`, and was renamed
`ariesd-stdio`, with its rules unchanged: a server with SSH off installs
no profile for sshd's forced command (transport.md §11.1), and
`install-server.sh --disable-ssh` unloads and removes it. Its local
file is `local/ariesd-stdio`; rules of your own in `local/ariesd` for
the bridge move there. The two files were parsed as CI parses them;
neither was loaded into an enforcing kernel for this change.

## Checking a change

```sh
apparmor_parser -Q -K -I deploy/apparmor deploy/apparmor/ariesd deploy/apparmor/ariesd-stdio
```

checks the syntax without loading anything, and needs no root; CI runs
it on an Ubuntu 24.04 runner (AppArmor 4) and an Ubuntu 26.04 runner
(AppArmor 5). It does not say whether ariesd still works
under the profiles. A change to what ariesd reads, writes, connects
to or runs needs the profiles changed with it, and a run on a machine
with AppArmor.
