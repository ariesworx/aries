# Quickstart: try Aries in Docker

This page gets an Aries server running on your own computer in a few
minutes, so you can try Aries and decide whether it suits you. You need
Docker and a terminal. You don't need to know Go, run an installer, or
make keys or certificates: the first start does that for you.

**This is for evaluation, not production.** Everything runs on your
computer, answers on `127.0.0.1` only, and keeps its data in Docker
volumes. To run Aries for real, see [Running a server](server.md) and
the [deployment examples](deploy/README.md).

> **Before the first release.** The quickstart runs the `ariesd` image
> that a release publishes, and no release has published one yet. It
> will be available from the release after v0.12.0, once that release's
> image is public. Until then, `docker compose up` stops and asks for
> `QUICKSTART_ARIESD`: see [Before the first release](#before-the-first-release).

## What you need

- **Docker**, with Compose 2.24 or later: Docker Desktop on macOS or
  Windows, or Docker Engine on Linux. `docker compose version` tells you
  which Compose you have.
- **A terminal**: Terminal on macOS, any shell on Linux. On Windows, use
  a WSL terminal (Ubuntu, for example) with Docker Desktop's WSL
  integration turned on, and make the folder in your WSL home (`cd ~`
  first), not under `/mnt/c`: a Windows folder cannot keep your key
  private to you, and `aries` refuses a key others can read.
- Ports **8443** free on your computer (and 8180 or 3000 for the
  optional extras below). [Settings](#settings) says how to use others.

## Start it

Make a new, empty folder, download the compose file into it, and start
it. Paste these three lines:

```sh
mkdir aries-eval && cd aries-eval
curl -fsSLO https://raw.githubusercontent.com/ariesworx/aries/main/deploy/quickstart/compose.yaml
docker compose up -d --wait && cat aries-quickstart/next.txt
```

The first start downloads the images and takes a minute or two. Then it
prints what to do next, which is also kept in `aries-quickstart/next.txt`.

The link follows the `main` branch until a release attaches the
compose file to its downloads; then this page will name that link.

## What the first start made

In your `aries-eval` folder:

| File | What it is |
|---|---|
| `compose.yaml` | The file you downloaded |
| `.aries.yaml` | Tells `aries` which server and project to use, and where your key and the server's certificate are. It works in this folder and the folders inside it |
| `aries-quickstart/alice.key` | Your key: it is who you are to the server. Only you can read it. Don't share it |
| `aries-quickstart/ca.pem` | The certificate of the server's own certificate authority, so `aries` can trust the server. Public |
| `aries-quickstart/next.txt` | What to run next |

Inside Docker, the first start also made:

- a certificate authority and a certificate for `localhost`, so the
  server speaks HTTPS, with TLS 1.3 only;
- a database (Postgres) with a password of its own;
- the server's control store, and a first project, `quickstart`;
- you, the principal `alice`, as the server's admin.

Every key is P-384, as [Post-quantum cryptography](design/pqc.md) asks
of new keys, and TLS 1.3 lets your `aries` and the server agree on a
post-quantum hybrid key exchange. The passwords and private keys inside
Docker stay on its volumes, readable only by the services that use
them, and are never printed.

## Use it

`next.txt` gives you these lines. Paste them in the same folder:

```sh
curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh
aries doctor --step clock
aries create "Try aries" -t task
aries ready
```

The first line installs `aries` into `~/.local/bin` and checks its
signature ([Installing Aries](install.md)). If it says that directory is
not on your `PATH`, run the line it prints, then the rest. `aries
doctor --step clock` checks that `aries` reaches the server, trusts its
certificate and signs in with your key, `aries create` files your
first issue, and `aries ready` lists what is ready to work on.

Plain `aries doctor` also checks an agent's setup, so it reports a
failure until one is set up. If you use an agent, `next.txt` has a
second block for it, which sets Claude Code up in this folder and then
checks everything:

```sh
aries setup claude-code --write
aries doctor
```

For another agent, use its name (`aries setup codex --write`, for
example), or `aries setup --all --write` for every agent `aries` knows
([Agents](agents.md#set-up-an-agent)).

From here:

- [How Aries works](concepts.md): issues, claims, handoffs and memories.
- [The `aries` command](cli.md), and [working on an issue](cli.md#work-on-an-issue).
- [Agents](agents.md): what an agent does with Aries once it is set up.
- Admin commands work too, since you are the server's admin:
  `aries admin project add NAME` makes another project, and `aries
  admin principal add NAME --pubkey FILE` adds a person
  ([Running a server](server.md#principals)).

## Try signing in

People can sign in at an identity provider instead of using a key. The
`identity` profile adds Keycloak, a local identity provider with two
test people, `alice` and `bob`:

```sh
docker compose --profile identity up -d --wait && cat aries-quickstart/next.txt
```

`next.txt` then has a section for it: invite bob, read his test
password from Keycloak, and run `aries login` as him, in a data folder
of his own so that you stay `alice`. A browser opens at Keycloak's
sign-in page; sign in as `bob` with that password. Keycloak's own
console is at <http://keycloak.localhost:8180/admin/>, as the user
`admin`, with the password Keycloak's first start generated:

```sh
docker compose --profile identity exec keycloak cat /opt/keycloak/data/aries/admin.pass; echo
```

## See what the server is doing

The `observe` profile adds Grafana with Aries's dashboards, and the
Collector, Prometheus, Tempo and Loki behind them. It needs
`QUICKSTART_OBSERVE=1` as well, which turns the server's telemetry on:

```sh
QUICKSTART_OBSERVE=1 docker compose --profile observe up -d --wait
```

Open <http://127.0.0.1:3000>. The Aries server dashboard opens first;
the others are under Dashboards. Grafana lets anyone who can reach it in
as an admin, which is why it answers on `127.0.0.1` only. Use the same
variable and profile on every start you want it on.

## Stop, restart and start over

| To | Run, in `aries-eval` |
|---|---|
| Stop it, keeping your data | `docker compose down` |
| Start it again | `docker compose up -d --wait` |
| See the server's log | `docker compose logs aries` |
| Start over, deleting everything | `docker compose down -v`, then delete `.aries.yaml` and `aries-quickstart/` |

Add `--profile identity` or `--profile observe` to `down` when you
started with them. A restart keeps your project, your issues and your
key.

## Settings

Set these in front of the first `docker compose up`, as in
`QUICKSTART_PORT=9443 docker compose up -d --wait`:

| Variable | What it changes | Default |
|---|---|---|
| `QUICKSTART_USER` | Your principal's name. Set it before the first start: a later start refuses another name | `alice` |
| `QUICKSTART_PORT` | The server's HTTPS port on `127.0.0.1` | `8443` |
| `QUICKSTART_IDENTITY_PORT` | Keycloak's port, with the `identity` profile | `8180` |
| `QUICKSTART_GRAFANA_PORT` | Grafana's port, with the `observe` profile | `3000` |
| `QUICKSTART_OBSERVE` | `1` turns the server's telemetry on, for the `observe` profile | off |
| `QUICKSTART_ARIESD` | The `ariesd` image to run, to try another build | the release's |

A port is set on every start, so give the same value each time.

## If something goes wrong

| What you see | What to do |
|---|---|
| `required variable QUICKSTART_ARIESD is missing a value` | No release has published the image yet: [Before the first release](#before-the-first-release) |
| `port is already allocated` | Something else uses that port: pick another with `QUICKSTART_PORT` (or the profile's variable) |
| `QUICKSTART_USER is '…', and this quickstart was started as '…'` | Start with the first name, or start over (below) to use another |
| `.aries.yaml is not the quickstart's` in `docker compose logs setup` | The folder already had a `.aries.yaml`: start the quickstart in a new, empty folder |
| `docker compose up --wait` fails | `docker compose logs setup init aries` shows what the start did; each error ends with a `fix:` line |
| `aries doctor` reports `FAIL mcp` and you use no agent | Expected: plain `doctor` checks an agent's setup too. `aries doctor --step clock` checks `aries` alone |
| `aries doctor` fails otherwise | It prints a fix for each failure ([When something fails](setup.md#when-something-fails)) |
| `aries` is not found after the install | Run the `export PATH=…` line the installer printed, or open a new terminal |

## Before the first release

Until a release publishes the `ariesd` image, build it from a clone of
the repository with Docker, and name it when you start:

```sh
git clone https://github.com/ariesworx/aries && cd aries
docker build -f deploy/docker/ariesd.Dockerfile -t ariesd-quickstart:local .
cd /path/to/aries-eval && QUICKSTART_ARIESD=ariesd-quickstart:local docker compose up -d --wait
```

Give `QUICKSTART_ARIESD` on every start. Once a release publishes the
image, the compose file pins it by digest, and the variable is only for
trying another build.

## How it is built

For the curious, and for anyone changing it:

- **Released images only**, each pinned by digest once released: the release's
  `ariesd` ([Production ariesd image](deploy/ariesd-image.md)) and the
  official Postgres image, and with the profiles Keycloak and
  `grafana/otel-lgtm`, the same images the
  [Docker test server](deploy/docker.md) pins.
- **The first start** is three short steps before the server:
  `postgres` makes ariesd's role and database; `setup`, a one-shot on
  the Postgres image for its shell and `openssl`, makes the CA, the
  certificate, your key and the config
  (`deploy/quickstart/setup.sh`); and `init` runs `ariesd control init`
  from the `ariesd` image, which has no shell. Then `aries` runs
  `ariesd serve`.
- **One file.** A compose file you download alone cannot mount files
  beside it, so the scripts and dashboards it needs are written into it
  as configs. It is generated from `deploy/quickstart/compose.in.yaml`
  and the repository's own files (the Docker test server's Postgres and
  Keycloak scripts, `deploy/observability`'s dashboards), and
  `scripts/quickstart_test.go` fails if the two differ:
  `go test ./scripts/ -run TestQuickstartCompose -update` writes it.
- **Checked every night**: `.github/workflows/quickstart.yml` runs
  `deploy/quickstart/check.sh`, which starts the compose file alone in
  an empty folder, runs what `next.txt` prints, and removes everything,
  in each mode.
