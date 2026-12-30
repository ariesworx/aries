# Upgrading the server

`ariesd upgrade` downloads a release, checks its signature and
checksum, checks the clock against the server's history, asks the
release which migrations it would run and, if any, dumps the database
first, refusing without a dump, swaps the binary, restarts the unit
through its sudo rule and checks the new daemon answers, putting the
old one back if it does not (docs/server.md#upgrades). That dump, whose
path it prints on a `dump:` line, is the way back from a migration. It runs as the `aries` user, never as root
(except `--check`). An upgrade is destructive in SKILL.md's sense: the
operator names the version in their reply.

## 1. Look (read-only)

- The running version and the target: `sudo -n -u aries -H ariesd
  status`, and the target release's notes, which say whether it changes
  the protocol or the database.
- Confined or not: `test -f /etc/systemd/system/ariesd.service.d/apparmor.conf`.
  If it is, every `ariesd` command below runs through `aa-exec -p
  ariesd-admin --` (docs/server.md#confine-ariesd-with-apparmor).
- `systemd_unit:` is set (the installer sets it):
  `sudo -n grep -vi dsn /etc/aries/ariesd.yaml`.
- The check, which changes nothing:

  ```sh
  ssh -o BatchMode=yes HOST -- "sudo -n -u aries -H sh -c 'cd /var/lib/aries && ariesd upgrade --check'"
  ```

  Its `clock:` line must not say the restarted daemon would refuse to
  start (docs/server.md#when-the-clock-is-behind-the-servers-history).
  Its `migrations:` line says whether the upgrade will dump the database
  first, and lists the migrations by schema. Its `clients:` line says
  which protocols the release accepts and lists the sessions seen in
  the last 7 days that it would refuse, by project, principal and
  client version: those clients need `aries upgrade` (docs/server.md#upgrades,
  step 3).

## 2. Before

- **Across a protocol change**, tell everyone first: once the server is
  upgraded, every older `aries` may be refused until it is upgraded, and
  every agent restarted (docs/server.md#upgrades, the table of what each
  side sees).
- **The dump** is upgrade's own when the release migrates the database
  (docs/server.md#upgrades, step 3): it writes it to
  `/var/lib/aries/upgrade-dumps` as the `aries` user and refuses to go
  on if it cannot. Where `pg_dump` cannot reach the database as that
  role, take one as references/backup.md says, copy it there, readable
  by `aries`, and give it with `--dump FILE` within the hour. The old
  binary refuses a migrated schema: this dump is the only way back.
- **Postgres itself** is upgraded apart from Aries
  (references/database.md, "Postgres's own upgrades").

## 3. Upgrade

Name the release; never an older one, which `ariesd upgrade` refuses
since migrations only go forward:

```sh
ssh -o BatchMode=yes HOST -- "sudo -n -u aries -H sh -c 'cd /var/lib/aries && ariesd upgrade --to vX.Y.Z'"
```

The `cd` is inside `sh -c`, as `aries`: the operator's SSH user cannot
enter `/var/lib/aries`, mode 0750 (docs/server.md#upgrades). Where
confined, `aa-exec -p ariesd-admin --` goes before `ariesd`, inside the
single quotes.

From a mirror or a directory on a server with no way out, follow
docs/server.md#upgrades ("Where the release is read from", "A server
with no way out"), with `ARIES_RELEASES=…` before `ariesd`, inside the
single quotes.

## 4. Verify

Upgrade's own `migrations applied:` line, after the restart, lists by
schema the migrations each schema's table records as run, and any the
release carries that did not run (`not run:`), for which upgrade exits
1 though the daemon answers: a failure to report, with nothing rolled
back (docs/server.md#upgrades, step 5). Then read the schemas
yourself, which also works with the daemon stopped:

```sh
ssh -o BatchMode=yes HOST -- "sudo -n -u aries -H sh -c 'cd /var/lib/aries && ariesd status --schema'"
```

Each schema's last migration should be the release's, and once the
unit has restarted no line should end `at its start`, which names
migrations still to run (docs/server.md#ariesd-status). Where confined, `aa-exec -p
ariesd-admin --` goes before `ariesd`, inside the single quotes: the
bridge's profile, which plain `ariesd status` runs under, reaches no
database.

`sudo -n -u aries -H ariesd status` (the new version, every project
`active`), `systemctl is-active ariesd`, `journalctl -u ariesd -n 20
--no-pager`, and `aries -C REPO admin status` from the workstation, which
also tests the operator's `aries` against the new server.

## 5. The clients

Each person runs `aries upgrade` on their own machine, and restarts their
agents, whose `aries mcp` stays the old binary until the harness starts it
again (docs/install.md#upgrade-and-roll-back). You may run it on the
operator's workstation with their yes.

## If it fails

- **The health check failed:** upgrade put the old binary back. Its
  `migrations applied:` line says which schemas the new release
  migrated, which the old binary refuses. Read
  `journalctl -u ariesd -n 50 --no-pager` and the guide's
  troubleshooting table (references/troubleshoot.md). Do not retry
  blindly.
- **To go back by hand:** `ariesd upgrade --rollback --restart`,
  through `aa-exec` where confined, restores the binary the last upgrade
  replaced. The old binary refuses a schema the new one migrated: going
  back all the way is `ariesd upgrade --rollback --restore-dump FILE`,
  FILE the dump upgrade named on its `dump:` line, which stops ariesd,
  restores the dump, puts the old binary back, renews each restored
  project's log epoch with that binary's `ariesd control new-epoch`,
  and restarts it (docs/server.md#upgrades). If the renewal fails,
  ariesd stays stopped: run `ariesd control new-epoch` as ariesd's user,
  then start it. It loses what was written since the dump:
  a destructive step the operator names.
- **`sudo … a password is required`** from the restart: the sudo rule
  must name `ariesd.service` exactly as `systemd_unit` does
  (docs/server.md#5-run-ariesd-under-systemd).
