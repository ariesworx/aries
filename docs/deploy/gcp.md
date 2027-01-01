# Google Cloud: one VM serving HTTPS

**For** a team that runs its server on Google Cloud with the installer's
default profile: HTTPS on port 443 with a certificate from Let's
Encrypt, no SSH for Aries, and people signing in at the company's
identity provider. The operator reaches the machine over SSH through
IAP; everyone else reaches Aries over HTTPS.

**Costs** about $19 a month, as the [Team](team.md#costs) example's
e2-small with a static address, plus a few cents for Secret Manager
([Costs](#costs)).

```text
laptops, cloud agents, CI ──HTTPS :443──▶ aries.example.com ──▶ ariesd ─▶ Postgres
                                          (static address)
operator ──ssh, ProxyCommand──▶ Google Cloud IAP ──▶ sshd :22 (the operator's account only)
Let's Encrypt ──TLS-ALPN-01 on :443──▶ ariesd
ariesd's login secrets ◀── a oneshot unit before each start of ariesd ◀── Secret Manager
```

This guide gathers what a first deployment learned. The Aries side of
each step is [Running a server](../server.md)'s and the installer's,
cited by section. The `gcloud` commands follow Google's documentation
and that deployment; no test of this repository runs them.

## Choices this example makes

| Choice | This example | Why |
|---|---|---|
| Profile | `install-server.sh`'s default, `internet`: `transports: [https]`, `--tls acme` on `:443` ([Profiles](../server.md#profiles)) | No SSH path into Aries; one port for clients and for the certificate |
| Certificate | ACME's TLS-ALPN-01, answered by ariesd on 443 ([Certificates](../server.md#certificates)) | Port 80 stays closed: nothing else listens |
| Server | An e2-small (2 shared vCPUs, 2 GB) with Ubuntu 24.04 LTS and a 20 GB balanced disk | Enough for a few projects ([What a server needs](../server.md#what-a-server-needs)) |
| Address | A static external IPv4 address, and `aries.example.com` pointing at it | Clients and Let's Encrypt reach 443. The address also gives the VM its way out, so it needs no Cloud NAT |
| Operator access | SSH through IAP, with a `ProxyCommand` and a pinned host key; port 22 admits IAP's range alone | sshd is not on the internet, and no `gcloud compute ssh` adds keys behind your back |
| Sign-in | `login:` providers, their client secrets in Secret Manager, written to `/etc/aries/login/` before ariesd starts ([Sign-in](../server.md#sign-in)) | No secret in the image, the config file or your infrastructure code |
| Confinement | The installer's `--apparmor` ([Confine ariesd with AppArmor](../server.md#confine-ariesd-with-apparmor)) | With SSH off the operator's commands need no `aa-exec` |

## Build it

With example names: the project `example-project`, the zone
`us-central1-a`, the instance `aries`, and its service account
`aries-vm@example-project.iam.gserviceaccount.com`.

1. **The project and the VM's account.** On a fresh project, turn on
   the APIs, and make the VM's own service account. It must not be the
   default compute account, and it gets no role on the project: its one
   role is Secret Manager's accessor on each secret it reads
   ([Secrets from Secret Manager](#secrets-from-secret-manager)). The
   VM runs with the `cloud-platform` scope, so IAM is the only limit on
   what its token can do, and any process on the VM, ariesd included,
   can get that token from the metadata server. You attach the account
   to the VM, so you need the Service Account User role on it:

   ```sh
   gcloud services enable compute.googleapis.com iap.googleapis.com secretmanager.googleapis.com --project example-project
   gcloud iam service-accounts create aries-vm --project example-project --display-name "aries VM"
   gcloud iam service-accounts add-iam-policy-binding aries-vm@example-project.iam.gserviceaccount.com --project example-project --member user:alice@example.com --role roles/iam.serviceAccountUser
   ```

2. **The address and the firewall.** Reserve the address, admit 443
   from anywhere and 22 from IAP's range alone, which is where
   [IAP's TCP forwarding](https://cloud.google.com/iap/docs/using-tcp-forwarding)
   connects from:

   ```sh
   gcloud compute addresses create aries --region us-central1
   gcloud compute firewall-rules create aries-https --network default --allow tcp:443 --source-ranges 0.0.0.0/0 --target-tags aries
   gcloud compute firewall-rules create aries-iap-ssh --network default --allow tcp:22 --source-ranges 35.235.240.0/20 --target-tags aries
   ```

   The default network's `default-allow-ssh` admits 22 from anywhere, to
   every instance of the network. Delete it, or narrow its source to
   IAP's range, once nothing else needs it. Port 80 needs no rule.

3. **The VM.** Give it the account of step 1, the scope Secret Manager
   needs (the default scopes leave it out), guest attributes on so that
   the guest agent publishes its host keys, and the address:

   ```sh
   gcloud compute instances create aries --zone us-central1-a --machine-type e2-small --image-family ubuntu-2404-lts-amd64 --image-project ubuntu-os-cloud --boot-disk-size 20GB --boot-disk-type pd-balanced --address aries --tags aries --shielded-secure-boot --service-account aries-vm@example-project.iam.gserviceaccount.com --scopes cloud-platform --metadata enable-guest-attributes=TRUE
   ```

   Add a snapshot schedule as the [Team](team.md#build-it) example does.

4. **The operator's SSH.** Never run `gcloud compute ssh` on a project
   with OS Login off: it makes `~/.ssh/google_compute_engine` on your
   machine and pushes its public half into the project's or the
   instance's `ssh-keys` metadata, a second key for you that nothing
   else manages. Put your own key in the instance's metadata
   (`ssh-keys`, `alice:ssh-ed25519 AAAA… alice`) from your
   infrastructure code instead, or turn OS Login on and add the key to
   your account; either way connect with plain `ssh`.

   Read the host key the guest agent published, right after the VM is
   created, and pin it:

   ```sh
   gcloud compute instances get-guest-attributes aries --zone us-central1-a --query-path hostkeys/ --format 'table(key,value)'
   ```

   Any process on the VM can write its guest attributes, so the value is
   only as good as the moment it is read: read it once, before anything
   but the image's own programs has run there, and keep what you read.
   Check the value's form: `known_hosts` wants the key's type, then its
   base64, so if the value is the base64 alone, put `ssh-ed25519` before
   it. Add the line `aries-vm ssh-ed25519 KEY` to `~/.ssh/known_hosts`,
   and this to `~/.ssh/config`:

   ```text
   Host aries-vm
     HostName aries
     User alice
     IdentitiesOnly yes
     IdentityFile ~/.ssh/id_ed25519
     HostKeyAlias aries-vm
     StrictHostKeyChecking yes
     ProxyCommand gcloud compute start-iap-tunnel %h 22 --listen-on-stdin --project example-project --zone us-central1-a --verbosity warning
   ```

   `%h` is the `HostName`, the instance's name. `ssh aries-vm` then goes
   through IAP and refuses a host key other than the pinned one. You
   need the IAP-secured Tunnel User role on the instance, as the
   [Enterprise](enterprise.md#build-it) example grants it, and the
   right to look the instance up.

5. **DNS.** Point `aries.example.com` at the address. ariesd asks for
   the certificate at the first TLS handshake for that name, not when it
   starts, and Let's Encrypt checks the name from the internet. If the
   name had another record before, look the name up from a machine
   outside your network (`dig +short aries.example.com`), and wait out
   the old record's TTL before the first request. A check sent to the
   old address fails, and Let's Encrypt limits how often a name may fail.

6. **The server.** Copy the first admin's public key to the machine and
   run the installer as [With the installer](../server.md#with-the-installer)
   says, first with `--plan` and `--dry-run`:

   ```sh
   sudo sh install-server.sh --admin alice --admin-key alice.pub --host aries.example.com --tls acme --legacy-signing --acme-email ops@example.com --apparmor
   ```

   ACME's certificates are P-256, which ariesd refuses by default, so
   `--tls acme` needs `--legacy-signing`, which a release by 31 March
   2027 removes. Before then, move to files mode with a P-384
   certificate ([Moving off ACME](../server.md#moving-off-acme)), or
   give it from the start with `--cert` and `--key` in place of both.

   `--host` is needed: `hostname -f` on the VM is its internal name. The
   installer leaves the firewall beyond an active `ufw` to you, and
   Google's firewall is step 2. It writes the `.aries.yaml` to commit to
   `/etc/aries/first-project.aries.yaml`; read it with `sudo cat`, not
   from the serial console. Then add the daily dump of
   [Backups and restore](../server.md#backups-and-restore).

7. **Sign-in and its secrets.** Below, in
   [Secrets from Secret Manager](#secrets-from-secret-manager).

8. **Connect the repositories.** Commit the `.aries.yaml` of step 6;
   people run `aries login` ([Sign in](../cli.md#sign-in)), and a CI job
   signs in as a service principal ([Service principals](../server.md#service-principals)).

## Secrets from Secret Manager

A `login:` provider's `client_secret_file` is read when ariesd starts,
from `/etc/aries/login/`, the one directory its AppArmor profile reads
a provider's files from ([Sign-in](../server.md#sign-in)). A oneshot unit
writes the file from Secret Manager before ariesd starts.

1. **Store the secret, and let the VM read it.** Put the value in on
   stdin, never on a command line nor in a file left on your machine,
   and grant the VM's service account
   `roles/secretmanager.secretAccessor` on that secret alone:

   ```sh
   gcloud secrets create aries-login-corp --project example-project --replication-policy automatic --data-file -
   gcloud secrets add-iam-policy-binding aries-login-corp --project example-project --member serviceAccount:aries-vm@example-project.iam.gserviceaccount.com --role roles/secretmanager.secretAccessor
   ```

   `--data-file -` reads the secret from stdin: pipe it from your
   password manager's command, or paste it and end with Ctrl-D. ariesd
   reads the file's first line, trimmed.

2. **The directory**, root's and group `aries`, mode 0750:

   ```sh
   install -d -o root -g aries -m 0750 /etc/aries/login
   ```

3. **The script**, `/usr/local/sbin/aries-login-secrets`, mode 0755,
   root's. It writes each provider's file whole, mode 0600, owned by
   `aries`, and keeps the file there was when Secret Manager does not
   answer:

   ```sh
   #!/bin/sh
   # Write ariesd's login secrets from Secret Manager (docs/deploy/gcp.md).
   set -u
   umask 077
   PATH=/snap/bin:/usr/sbin:/usr/bin:/sbin:/bin
   status=0
   tmp=
   trap 'rm -f "$tmp"' EXIT
   trap 'exit 1' HUP INT TERM
   for name in corp; do
   	tmp=$(mktemp /etc/aries/login/.secret.XXXXXX) || exit 1
   	if gcloud secrets versions access latest --secret "aries-login-$name" --project example-project >"$tmp" && [ -s "$tmp" ] &&
   		chown aries:aries "$tmp" && mv -f "$tmp" "/etc/aries/login/$name-secret"; then
   		echo "wrote /etc/aries/login/$name-secret"
   	else
   		rm -f "$tmp"
   		echo "could not read aries-login-$name; kept the file there was" >&2
   		status=1
   	fi
   done
   exit "$status"
   ```

   The secret goes from `gcloud`'s output to the file, never through a
   command line or the journal. The traps remove the temporary file
   when the run is stopped part way. Ubuntu's Google Cloud images carry
   `gcloud` as a snap, in `/snap/bin`; check with `command -v gcloud`.

4. **The unit**, `/etc/systemd/system/aries-login-secrets.service`:

   ```ini
   [Unit]
   Description=Write ariesd's login secrets from Secret Manager
   Wants=network-online.target
   After=network-online.target
   Before=ariesd.service

   [Service]
   Type=oneshot
   ExecStart=/usr/local/sbin/aries-login-secrets
   TimeoutStartSec=60
   StateDirectory=aries-login-secrets
   Environment=CLOUDSDK_CONFIG=/var/lib/aries-login-secrets

   [Install]
   WantedBy=ariesd.service
   ```

   ```sh
   systemctl daemon-reload
   systemctl enable --now aries-login-secrets.service
   ls -l /etc/aries/login
   ```

   `WantedBy=ariesd.service` makes ariesd want the unit, not require it,
   so the unit runs before every start of ariesd, at boot and at each
   `systemctl restart ariesd`, an upgrade's included. When Secret
   Manager does not answer, the unit fails, the journal says so, and
   ariesd starts all the same with the file the last run wrote. On a
   machine where no run has written it yet, ariesd refuses to start,
   naming `client_secret_file`, as it does for any missing file.
   `CLOUDSDK_CONFIG` gives `gcloud`, run as root, a configuration
   directory of its own, so that nothing in root's home changes what it
   does.

   To confine the unit further, add `ProtectSystem=strict`,
   `ReadWritePaths=/etc/aries/login` and `PrivateTmp=yes` under
   `[Service]` (`StateDirectory` is writable already). That was not run
   with the snap's `gcloud`: start the unit once and read its journal
   before you rely on it.

5. **Name the file** in the provider, as [Sign-in](../server.md#sign-in)
   shows: `client_secret_file: /etc/aries/login/corp-secret`, then
   `systemctl restart ariesd`.

**Rotating a secret** takes no restart. Add the new version in Secret
Manager, run the unit again to write it, then reload ariesd, which
reads the file again ([Sign-in](../server.md#sign-in), Replacing a
provider's files):

```sh
systemctl start aries-login-secrets.service
systemctl reload ariesd
journalctl -u ariesd -g signin.provider_reload --since -1min
```

`signin.provider_reloaded` names each provider that took its files;
`signin.provider_reload_failed` names one that kept the ones it had,
and why. `systemctl reload` needs the unit's `ExecReload=` line
([step 5](../server.md#5-run-ariesd-under-systemd)) and an ariesd that
handles `SIGHUP`: one from before v0.13.0 ends at the signal, and
systemd, which counts that as a clean stop, does not start it again
under `Restart=on-failure`, so on such a server restart ariesd instead
(`systemctl restart ariesd`, which runs the unit first).

Once ariesd signs people in with the new secret, revoke the old one at
the identity provider and disable its version in Secret Manager.

## Config as code

What the installer and ariesd do today with `/etc/aries/ariesd.yaml`,
so that infrastructure code can own it without drifting from them:

- **The installer writes the file once**, when there is none, from its
  options (step 5 of [With the installer](../server.md#with-the-installer)).
  It has no option that takes a file of your own; that is not supported
  yet.
- **On every later run it only reads it**, and stops, changing nothing,
  unless `dsn` is the one it would write for these options, and
  `control_schema` is `aries_control`, and `admins` names `--admin`,
  and `prefix`, when given, is the file's. It sets the file's owner and
  mode to `aries:aries` 0600 when they differ. When `transports` differs
  from what the options serve, it says what to set, and leaves it
  ([SSH on and off](../server.md#ssh-on-and-off)).
- **Everything else is yours**: `login:`, `workload:`, other admins,
  `https:`, `telemetry:`, `limits:` and the rest of
  [Settings](../server.md#settings). So run the installer first, then
  have your configuration management own the whole file from what it
  wrote, keeping those four keys as the installer wrote them, with
  `--admin` among the admins.
- **ariesd reads the file only when it starts,** and refuses at start a
  key it does not know, with the line, so a typo stops the restart
  rather than going unseen. Deploy the file, then `systemctl restart
  ariesd`, and look at `journalctl -u ariesd -n 3`.
- **A setting can also come from the environment** (`ARIESD_ADMINS`
  and the others [Settings](../server.md#settings) lists), which wins
  over the file. A second source of the same setting is a second place
  to drift: keep each in one.

## Operating it

- **Upgrades.** `ariesd upgrade` downloads the release over the VM's
  own address ([Upgrades](../server.md#upgrades)), as the `aries` user:

  ```sh
  sudo -u aries -H sh -c 'cd /var/lib/aries && ariesd upgrade --check'
  ```

- **When to put `aa-exec -p ariesd-admin --` before `ariesd`.** Only
  where the profiles are installed and SSH is on. With SSH off, as here,
  the binary's path carries `ariesd-default`, which holds the operator's
  rules, and `aa-exec` changes nothing
  ([Confine ariesd with AppArmor](../server.md#confine-ariesd-with-apparmor)).
  To tell which you have:

  ```sh
  sudo aa-status | grep ariesd
  sudo cat /proc/"$(systemctl show ariesd -p MainPID --value)"/attr/current
  ```

  No line from the first means no profile is loaded, and nothing needs
  `aa-exec`. `ariesd-default` among them means SSH is off;
  `ariesd-stdio` means SSH is on, and the operator's commands need
  `aa-exec`. The second prints `ariesd-serve (enforce)`, or on 26.04
  `ariesd-serve//&unconfined (enforce)`, when the daemon is confined,
  and `unconfined` when it is not.
- **Secret scanners and the installer.** `install-server.sh` holds the
  text `PRIVATE KEY` in its own checks, which refuse a private key given
  as `--admin-key` or `--cert`. It holds no key. A scanner that matches
  the bare text flags a copy of the installer vendored into your
  repository; allow that file by its path and checksum rather than
  turning the rule off.

## Costs

The [Team](team.md#costs) example's figures hold for the VM, its disk,
its address and its snapshots: about $19 a month, Google Cloud list
prices in us-central1, read on 7 October 2026. Secret Manager charges
for each active secret version and for access operations; a few secrets
read at each start of ariesd cost a few cents a month. No Cloud NAT, and IAP TCP
forwarding is free.

Sources: [Secret Manager](https://cloud.google.com/secret-manager/pricing),
and the Team example's.

## What this setup does not give you

- **High availability.** It is one server; snapshots and dumps bound
  what an outage loses, not how long it lasts.
- **A private network path.** Port 443 is open to the internet, as the
  `internet` profile needs. For a server with no public address, see the
  [Enterprise](enterprise.md) example.
