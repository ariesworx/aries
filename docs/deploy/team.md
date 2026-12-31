# Team: laptops, cloud agents and CI on one server

**For** a small team whose agents run in several places at once: on
laptops, in cloud sandboxes and in CI. Everyone shares one backlog, sees
who is working on what, and hands work between people and agents.

**Costs** about $19 a month on Google Cloud, or about $12 on a 2 GB
DigitalOcean droplet ([Costs](#costs)).

```text
laptops: people and their agents ──┐
cloud sandboxes: agents ───────────┼──SSH, host key pinned──▶ aries.example.com:22
CI runners: ci-bot ────────────────┘                          sshd ─▶ ariesd ─▶ Postgres
```

## Choices this example makes

| Choice | This example | Why |
|---|---|---|
| Server | One e2-small VM (2 shared vCPUs, 2 GB) with Ubuntu 24.04 LTS, a supported platform, and a 20 GB balanced disk | Room to spare for a team ([What a server needs](../server.md#what-a-server-needs)) |
| Address | A static public IPv4 address and a DNS name, `aries.example.com` | Cloud sandboxes and CI runners cannot easily join a private network |
| Port | 22, open to the internet, keys only, rate-limited | sshd refuses everything but the listed keys |
| Identity | One principal per person, and one per automated agent (`ci-bot`, `cloud-agent`) | A leaked CI key is revoked without touching anyone else |
| Admins | Two people | Someone can always override a stuck claim |
| Backups | The daily dump from [Running a server](../server.md#backups-and-restore), and daily disk snapshots kept a week | The snapshots carry the dumps off the machine. Restore from a dump: a snapshot taken while Postgres runs holds its files as a crash would leave them, which Postgres recovers from, and was not tried here |

## Build it

1. **Create the VM.** Any provider works. On Google Cloud, with example
   names:

   ```sh
   gcloud compute addresses create aries --region us-central1
   gcloud compute instances create aries --zone us-central1-a --machine-type e2-small --image-family ubuntu-2404-lts-amd64 --image-project ubuntu-os-cloud --boot-disk-size 20GB --boot-disk-type pd-balanced --address aries
   gcloud compute resource-policies create snapshot-schedule aries-daily --region us-central1 --daily-schedule --start-time 04:00 --max-retention-days 7
   gcloud compute disks add-resource-policies aries --zone us-central1-a --resource-policies aries-daily
   ```

   In a project with the default network, its `default-allow-ssh` rule
   already admits port 22. Point `aries.example.com` at the address.

2. **Set the server up** with [Running a server](../server.md#set-up-a-server),
   steps 1 to 6. List both admins in step 4, as `admins: [alice, bob]`.
   Because the port is public, turn on the firewall's rate limit too:

   ```sh
   ufw limit 22/tcp
   ufw --force enable
   ```

   Then add the daily dump from
   [Backups and restore](../server.md#backups-and-restore). It runs at
   03:15 on the VM's clock, which is UTC by default, before the 04:00 UTC
   snapshot that carries it off the machine.

3. **Add a principal per person.** Each person sends their public key, and
   you add one line for each ([Principals](../server.md#principals)).

4. **Give automated agents their own keys.** Make a key for CI on your own
   machine, and keep the private half only in the CI's secret store:

   ```sh
   ssh-keygen -t ecdsa -b 384 -N '' -C ci-bot -f ci-bot
   ```

   Add `ci-bot.pub` on the server under the principal `ci-bot`, store the
   contents of `ci-bot` as the repository secret `ARIES_CI_PRIVATE_KEY`,
   then delete both files. Do the same for a cloud agent's sandbox, with
   its own name. The secret's name is yours to choose, with one
   exception: do not call it `ARIES_KEY_FILE`, which `aries` reads as the
   *path* of a key file and never as the key
   ([Your key is your identity](../cli.md#your-key-is-your-identity)).

5. **Connect the repositories.** Commit a `.aries.yaml` to each:

   ```yaml
   project: 6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f
   server:
     host: aries.example.com
     host_key: SHA256:…
   ```

   Then run `aries setup --all --write` and commit what it writes
   ([agent guide](../agents.md)).

6. **Give CI the key as a file.** In GitHub Actions, one step installs
   `aries`, writes the secret to a file only the job's user can read, and
   sets `ARIES_KEY_FILE` to that file's path for the steps after it,
   whether they run `aries` or an agent. A last step deletes the file:

   ```yaml
   - name: Connect to aries
     env:
       ARIES_CI_PRIVATE_KEY: ${{ secrets.ARIES_CI_PRIVATE_KEY }}
     run: |
       curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh
       echo "$HOME/.local/bin" >> "$GITHUB_PATH"
       umask 077
       key="$RUNNER_TEMP/aries-ci-key"
       printf '%s\n' "$ARIES_CI_PRIVATE_KEY" > "$key"
       echo "ARIES_KEY_FILE=$key" >> "$GITHUB_ENV"

   # … the steps that run aries or an agent …

   - name: Remove the aries key
     if: always()
     run: rm -f "$ARIES_KEY_FILE"
   ```

   `umask 077` comes before the file is written, so it is never readable
   by another user, even for a moment. `printf` is the shell's own, so the
   key is in no command line; nothing prints it, and only the path goes
   into `GITHUB_ENV`. The secret itself is in the environment of that one
   step alone.

   With `ARIES_KEY_FILE` set, `aries` offers that key and no other, so
   the job is `ci-bot` and nothing else, whatever other keys a runner or
   a later step has loaded. A key loaded into ssh-agent with nothing
   naming it is one key among those the agent holds, and the server takes
   the first it knows.

   **When a step runs code that must not read the key**, such as an agent
   working on a pull request, keep the private key out of the file
   system: load it into an ssh-agent, and give `ARIES_KEY_FILE` the
   *public* key's path. `aries` then has the agent sign with that one key
   and still offers no other. The steps after can use the key, and cannot
   copy it:

   ```yaml
   - name: Connect to aries
     env:
       ARIES_CI_PRIVATE_KEY: ${{ secrets.ARIES_CI_PRIVATE_KEY }}
     run: |
       curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh
       echo "$HOME/.local/bin" >> "$GITHUB_PATH"
       eval "$(ssh-agent -s)" > /dev/null
       printf '%s\n' "$ARIES_CI_PRIVATE_KEY" | ssh-add -q -
       ssh-add -L > "$RUNNER_TEMP/aries-ci-key.pub"
       echo "SSH_AUTH_SOCK=$SSH_AUTH_SOCK" >> "$GITHUB_ENV"
       echo "ARIES_KEY_FILE=$RUNNER_TEMP/aries-ci-key.pub" >> "$GITHUB_ENV"
   ```

   Either way, check with `aries whoami` as the next step: it prints the
   principal, and the key's fingerprint and file, and never the key.

   A cloud sandbox does the same in its setup script: the key from its
   own secret store, written under `umask 077` to a file outside the
   checkout, and `ARIES_KEY_FILE` set to that path for the agent.

## Day to day

- **Who is doing what.** `aries who` lists every session at work, with its
  principal, machine and agent, and the issues it holds.
- **Hand work across.** `aries handoff ID NOTE --to ci-bot --release` passes
  an issue to another principal's inbox, with what is done and what is
  next ([Handoffs](../concepts.md#handoffs)).
- **Get noticed.** `@bob` in a comment puts a mention in bob's inbox. An
  agent hears about new items on its next tool call.
- **Standups write themselves.** `aries digest --since 7d` gives the week's
  closed, started, stalled and blocked work as data, for a person or an
  agent to summarize.
- **Keep an eye on it.** The provider's console shows the VM's CPU,
  memory and disk, and `journalctl -u ariesd` shows refusals and errors
  ([Logs](../server.md#logs)). If the server holds several projects,
  `aries admin status` shows each one's connections and writes
  ([Watching a server](../server.md#watching-a-server)), with Postgres's
  connections and the size of each project's schema. A project in use
  costs Postgres a few MiB of memory
  ([Sizing Postgres](../server.md#sizing-postgres)), so a second project
  fits on the same 2 GB.
- **Upgrades:** the server first, then each person runs `aries upgrade`
  ([Upgrades](../server.md#upgrades)).

## Costs

Google Cloud list prices, us-central1, on demand, read on 7 October 2026:

| Item | A month |
|---|---|
| e2-small VM | $12.23 |
| 20 GB balanced persistent disk ($0.10 per GB) | $2.00 |
| Static external IPv4 address, in use ($0.005 an hour) | $3.65 |
| Daily snapshots kept a week ($0.05 per GB stored; they are incremental) | under $1.00 |
| Internet egress (first 1 GB free; Aries sends little) | about $0 |
| **Total** | **about $19** |

- **Commit to save.** A 1-year commitment takes 37% off the VM, and 3
  years 55%.
- **The free tier fits a trial.** One e2-micro (1 GB) a month is free in
  us-central1, us-west1 or us-east1, with 30 GB of standard disk, but its
  IPv4 address still costs $3.65. Each connection costs about 5 MiB,
  mostly outside ariesd, so give a busy team of agents 2 GB.
- **Elsewhere:** a 2 GB DigitalOcean droplet is $12 a month, plus backups
  if you turn them on.

Sources: [VM pricing](https://cloud.google.com/products/compute/pricing/general-purpose),
[disks and snapshots](https://cloud.google.com/compute/disks-image-pricing),
[IP addresses and egress](https://cloud.google.com/vpc/network-pricing),
[free tier](https://docs.cloud.google.com/free/docs/free-cloud-features),
[DigitalOcean](https://www.digitalocean.com/pricing/droplets).

## When to move up

When the tracker must not be reachable from the internet, network access
must follow your company's accounts, or backups must survive a compromised
machine, see the [Enterprise](enterprise.md) example.
