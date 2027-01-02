# Upgrading to 0.13

> **Draft.** v0.13.0 is not released, and this guide is kept current
> until it is.

From v0.12.0 to v0.13.0, for an operator who runs a server and the
people and agents who use it. [The release notes](releases/v0.13.0.md)
say what changed and why.

v0.13.0 upgrades in place, with `ariesd upgrade` and `aries upgrade`,
but it refuses by default what v0.12.0 took: Ed25519 and P-256 keys and
signatures, ES256, ACME's certificates, and TLS without a post-quantum
hybrid key exchange. So take the inventory below before you install it,
then either move off each now, or set the two opt-outs for now, which a
release by **31 March 2027** removes. Do the steps in order; each ends
with a way to check it.

## Contents

- [1. Before](#1-before)
- [2. Decide](#2-decide)
- [3. Upgrade](#3-upgrade)
- [4. Containers and Postgres](#4-containers-and-postgres)
- [5. After](#5-after)
- [6. Rolling back](#6-rolling-back)

## 1. Before

1. **Read [the release notes](releases/v0.13.0.md)**, Upgrading and
   Breaking changes above all.
2. **A dump.** `ariesd upgrade` takes one before it installs, since
   project migration 0013 runs at the new binary's start. Check where
   it goes and that there is room:

   ```sh
   sudo -u aries -H sh -c 'cd /var/lib/aries && ariesd upgrade --check'
   ```

   It shows the migrations it would run. Keep your own backup as well
   ([Backups and restore](server.md#backups-and-restore)).
3. **Principals' user keys.** As an admin, for each principal:

   ```sh
   aries admin key list NAME   # its TYPE column: ssh-ed25519, ecdsa-sha2-nistp256, ...
   ```

   On a server of many projects, the keys file ariesd writes for sshd
   names every stored key's type too. `aries admin status`'s `keys by
   type` line, which counts them, comes with v0.13.0 and shows only
   after the upgrade. Every `ssh-ed25519` and `ecdsa-sha2-nistp256` key is refused by
   default, people's, agents' (`ARIES_PRIVATE_KEY`, a key file) and
   services' alike. Security keys (`sk-…`) are taken until 31 December
   2027. On a server of one project, read the types in the
   hand-maintained `authorized_keys` file.
4. **The SSH host key**, with SSH on. Which keys sshd serves, and which
   each `.aries.yaml` pins:

   ```sh
   ls /etc/ssh/ssh_host_*_key.pub
   grep -A3 host_keys .aries.yaml
   ```

   `aries` v0.13.0 refuses a server whose host key is Ed25519 or P-256,
   pinned or not.
5. **TLS.** Which mode ariesd serves (`https: tls: mode:`), and, in
   files mode, the certificate's key:

   ```sh
   grep -A4 'tls:' /etc/aries/ariesd.yaml
   openssl x509 -in /etc/aries/tls/cert.pem -noout -text | grep -A2 'Public Key Algorithm'
   ```

   ACME is refused by default, since its certificates are P-256, and
   stops the start. A P-256 or Ed25519 certificate in files mode is
   served, with a warning at start. And a `min_version`:

   ```sh
   grep -n min_version /etc/aries/ariesd.yaml
   ```

   `min_version: "1.2"`, which v0.12.0's reference config shows, stops
   the start under the default `key_exchange: hybrid`, which needs TLS
   1.3 (not in mode `proxy`): remove it, set `"1.3"`, or set
   `key_exchange: any` ([Decide](#2-decide)).
6. **Login providers' token algorithms.** v0.12.0 logs nothing for it:
   read each `login: providers:` entry's discovery document, its
   `id_token_signing_alg_values_supported` and its keys, where a key
   with `"crv": "P-256"` signs ES256, which is refused by default.
   RS256 and ES384 are taken.
7. **Workload providers** (`workload: providers:`): the same for each
   platform's tokens. GitHub Actions, Google Cloud and Azure sign
   RS256; check a `gitlab` or `oidc` provider's keys.
8. **TLS peers that must negotiate `X25519MLKEM768` with TLS 1.3**:
   a proxy in front of ariesd (OpenSSL 3.5 or later), every client that
   is not `aries` (Go 1.24 or later), browsers in the sign-in flow, each
   identity provider ariesd calls, and the event sink, if `events:` is
   set. ariesd's own OTLP telemetry push is not held to this. From a
   machine with OpenSSL 3.5:

   ```sh
   openssl s_client -connect idp.example.com:443 -tls1_3 -groups X25519MLKEM768 </dev/null
   ```

   A handshake that completes says it can; one refused says it cannot.

## 2. Decide

For each thing the inventory found, either:

- **Move now**: P-384 keys (`ssh-keygen -t ecdsa -b 384`) added beside
  the old ones, a P-384 host key pinned beside Ed25519
  ([Adding a P-384 host key](server.md#adding-a-p-384-host-key)), files
  mode with a P-384 or ML-DSA certificate ([Moving off
  ACME](server.md#moving-off-acme)), providers signing RS256 or ES384,
  and TLS peers with the hybrid. [Before
  upgrading](server.md#before-upgrading) has each step. Then nothing
  below needs an opt-out.
- **Or set the opt-outs for now**: `crypto: legacy_signing: allow`
  keeps Ed25519 and P-256 keys, ES256 and ACME; `key_exchange: any`
  (under `https: tls:`, and `login:` and `events:` as needed) keeps a
  classical key exchange and TLS 1.2. Each warns at start and in `aries
  admin status` (v0.13.0's) or `ariesd status`. **Both are removed in a release by 31 March 2027**,
  so move off what they keep before then.

The opt-outs can be set only after the new binary is installed: v0.12.0
reads its config strictly and knows neither, so a config holding them
stops v0.12.0 at its next start or upgrade. Step 3 gives the order.

## 3. Upgrade

1. **ariesd.** As the `aries` user, on the server.
   - **With no opt-out needed**:

     ```sh
     sudo -u aries -H sh -c 'cd /var/lib/aries && ariesd upgrade'
     ```

   - **With an opt-out, or a config to change**: `ariesd upgrade`
     restarts the new binary at once when `systemd_unit:` is set, and
     the new binary refuses to start on a config of ACME without
     `crypto: legacy_signing: allow`, or of `min_version: "1.2"` under
     the default key exchange, so:
     1. Comment out `systemd_unit:` in `/etc/aries/ariesd.yaml`, and
        run `ariesd upgrade`: it takes the dump and installs the new
        binary, with no restart.
     2. Add what you decided (and remove a `min_version: "1.2"`, or
        keep it beside `key_exchange: any`), and put `systemd_unit:`
        back:

        ```yaml
        crypto:
          legacy_signing: allow
        https:
          tls:
            key_exchange: any      # only where a peer lacks the hybrid
        ```

     3. `sudo systemctl restart ariesd`.

   Check on the server, where the clients are still v0.12.0's and would
   not show the new lines (only ariesd's user reaches its socket):
   `sudo -u aries -H ariesd status` names
   v0.13.0, its `transports:` line ends with the listener's
   `key_exchange` and its classical handshakes, and with the opt-out a
   line says `crypto.legacy_signing` is on.
2. **The unit's reload** (optional). Add `ExecReload=+/bin/kill -HUP
   $MAINPID` under `[Service]` in ariesd's unit, then `sudo systemctl
   daemon-reload`, so that `systemctl reload ariesd` rereads the login
   providers' files ([Sign-in](server.md#sign-in)). Check: `sudo
   systemctl reload ariesd`, then `journalctl -u ariesd -g
   'daemon\.reload'`.
3. **`--rollback --restore-dump`** (optional). It stops the unit with
   `sudo -n systemctl stop UNIT`, which the guide's sudoers rule does
   not grant; add that line beside the restart's if you want the
   one-command rollback of [6](#6-rolling-back).
4. **AppArmor**, where the profiles are installed: copy the release's
   `deploy/apparmor/ariesd`, `deploy/apparmor/tunables/ariesd` and
   `deploy/apparmor/abstractions/ariesd-admin` over their copies under
   `/etc/apparmor.d/`, carrying over any path you changed in the
   tunables. (A rerun of `install-server.sh --apparmor` does this, and
   stops at each file that differs, but needs the first run's flags,
   `--admin`, `--admin-key` and the rest, and this installer refuses
   an Ed25519 or P-256 `--admin-key` and `--tls acme` without
   `--legacy-signing`.) Reload the profiles: `sudo
   apparmor_parser -r /etc/apparmor.d/ariesd`,
   `/etc/apparmor.d/ariesd-stdio` with SSH on, and
   `/etc/apparmor.d/ariesd-default` where installed. The new
   `ariesd-admin` reads the stand-ins' key, which v0.12.0's denied
   (PR 665), so
   `control init`, `control invite`, `control new-epoch` and `import-bd`
   record the machine's stand-in rather than `unknown`; it also runs
   `psql` and ariesd's own binary for `--restore-dump`, and
   `ariesd-serve` reads event export's files under `/etc/aries/events`.
   Check: `sudo aa-status | grep ariesd`.
5. **The installer**, for a new server or a rerun (with the first
   run's flags): it serves files mode
   by default and needs `--cert` and `--key`; `--tls acme`, an Ed25519
   or P-256 `--admin-key` and `--host-key ed25519` need
   `--legacy-signing`, which writes `crypto: legacy_signing: allow`. On
   a new SSH server it serves a P-384 host key beside Ed25519, with
   `--host-key` for one set up before ([With the
   installer](server.md#with-the-installer)).
6. **Clients.** On each machine, `aries upgrade`; a `.pkg` or `.msi`
   install takes the new package instead. Where the server's host key is
   still Ed25519, or a person keeps an Ed25519 or P-256 key meanwhile,
   add to `.aries.yaml` (v0.12.0's `aries` ignores it, warning, so it
   may go in first):

   ```yaml
   crypto:
     legacy_signing: allow
   ```

   Each person who signs in at a provider runs `aries login` again: a
   sign-in from v0.12.0 holds a P-256 key, refused before anything is
   sent. Check: `aries doctor` passes; its `credential` step warns when
   every key offered is Ed25519 or P-256.
7. **Agents.** Restart every agent session (an `aries mcp` keeps the
   binary it started with), and in each repository run `aries setup
   AGENT --write` for the guard's new coarse denies. Give each agent a
   P-384 key if its key is Ed25519 or P-256. Check: `aries setup AGENT
   --check` reports nothing to write.
8. **The dispatcher.** Stop `aries dispatch run` and start it again. A
   coordinator that starts workers may add `aries dispatch slot --hook`
   as a PreToolUse hook on `create_session`
   ([The dispatcher](cli.md#the-dispatcher-experimental)).
9. **The Docker test server and its Keycloak**, for those who run
   `deploy/docker`: its sshd now serves a P-384 host key, made on first
   start of a volume from before (pin the fingerprint it prints), and
   `identity.sh` moves an existing realm's clients from ES256 ID tokens
   to ES384 ([Docker test server](deploy/docker.md)).

## 4. Containers and Postgres

- **The image.** A release publishes `ghcr.io/ariesworx/ariesd`, for
  `linux/amd64` and `linux/arm64`; pin the digest the signing run
  prints, never a tag ([Production ariesd
  image](deploy/ariesd-image.md)).
- **The Helm chart**, a preview, from the repository at the v0.13.0
  tag: `helm upgrade` with the new `image.digest` runs the chart's
  dump before the migration ([Upgrades](deploy/kubernetes.md#upgrades)).
  A release of the chart's first part needs the values its refusal
  names. Behind a proxy, the proxy must offer `X25519MLKEM768` with TLS
  1.3.
- **Postgres's keepalives, for any deployment** where ariesd reaches
  Postgres over TCP, not only Kubernetes. ariesd holds its writer's
  lock on a connection a lost machine cannot close, and Postgres ends it
  only when TCP's keepalives find the peer gone, over two hours with
  Linux's defaults. In `postgresql.conf`, or a managed service's
  parameters:

  ```
  tcp_keepalives_idle = 60
  tcp_keepalives_interval = 10
  tcp_keepalives_count = 6
  ```

  Check, over TCP as ariesd connects: `psql "$DSN" -c 'SHOW
  tcp_keepalives_idle'` (over a unix socket Postgres reports 0
  whatever is set). If a stale session holds the lock, so that a new
  ariesd is refused as served by another, recover as
  [Postgres](deploy/kubernetes.md#postgres) says: stop ariesd, wait
  until none runs, end every `ariesd writer locks` session, start it
  again.
- **Over the network, `sslmode=verify-full`.** ariesd now warns at
  start (`database.tls_unverified`) of a DSN that reaches Postgres over
  the network without it ([Managed services](server.md#managed-services)).

## 5. After

On a client:

```sh
aries doctor
```

Every step passes; `reach` names the TLS group (a hybrid, such as
`X25519MLKEM768`), and over SSH `access` names the key exchange,
warning if it is classical.

On the server:

```sh
aries admin status
journalctl -u ariesd -b -g 'crypto\.legacy_signing_allowed|tls\.cert_legacy_key|tls\.key_exchange_any|signin\.legacy_alg|database\.tls_unverified'
```

`aries admin status` (or `ariesd status`) shows the keys by type, the
classical handshakes, and whether `crypto.legacy_signing` is on. The
journal's lines say what each opt-out still keeps: remove an opt-out
once nothing it keeps is logged or counted.

From a machine with OpenSSL 3.5 or later, the listener negotiates the
hybrid, and refuses a classical hello unless `key_exchange: any`:

```sh
openssl s_client -connect aries.example.com:443 -tls1_3 -groups X25519MLKEM768 </dev/null
openssl s_client -connect aries.example.com:443 -tls1_3 -groups X25519 </dev/null   # refused under hybrid
```

Where SSH is on, whether sshd offers the hybrid:

```sh
sudo sshd -T | grep -i kexalgorithms
```

`mlkem768x25519-sha256` in the list means yes; Ubuntu 24.04's OpenSSH
9.6 has none, and `aries` warns of the classical exchange until the
release that refuses it.

## 6. Rolling back

With the dump `ariesd upgrade` took, whose path it printed on a line
starting `dump:`:

1. **Remove every key v0.12.0 does not know** from
   `/etc/aries/ariesd.yaml`, which v0.12.0 reads strictly and refuses
   at start: `keys:` (with `accept:`), `events:`, `crypto:` (with
   `legacy_signing` and `profile`) and every `key_exchange:`. Remove
   `min_version: "1.2"` too (v0.12.0's default is 1.2 anyway):
   `--rollback` reads the config itself, leniently only on ACME and
   `keys: accept:`, and refuses `min_version: "1.2"` once
   `key_exchange: any` is gone.
2. **Roll back with the restore**:

   ```sh
   sudo -u aries -H sh -c 'cd /var/lib/aries && ariesd upgrade --rollback --restore-dump /var/lib/aries/upgrade-dumps/ariesd-TIME-FROM-to-TO.dump'
   ```

   It checks first, changing nothing, that the previous binary is there
   and the dump holds every schema ariesd serves; then stops the unit,
   restores the dump in one transaction, puts v0.12.0 back and restarts
   it. v0.12.0 has no log epoch, so that step is skipped, saying so.
   Without the sudoers line for the stop it is refused before anything
   changes, naming the line; restore by hand then
   ([Restore](server.md#restore)) and run `ariesd upgrade --rollback`.
   What was written since the dump is lost. If the restore itself
   fails, it changes nothing and restarts v0.13.0 on the config you
   just edited, which may refuse to start (ACME without
   `legacy_signing`, or `min_version: "1.2"` without `key_exchange:
   any`). To recover, put back `crypto: legacy_signing: allow` (and
   `key_exchange: any` where `min_version: "1.2"` stays), then `sudo
   systemctl restart ariesd`.
3. **Clients**: `aries upgrade --rollback` on each machine that took
   v0.13.0, since its `aries` is refused by a v0.12.0 server.
   v0.12.0's `aries` ignores `.aries.yaml`'s `crypto:` and
   `key_exchange:`, warning of each unknown key, so remove them to
   quiet it.

Check: `aries admin status` names v0.12.0.
