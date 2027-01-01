# Installing Aries

Aries has two binaries. Everyone who uses Aries installs `aries`; only a
server needs `ariesd`.

| Binary | Runs on | Installed by |
|---|---|---|
| `aries` | Linux, macOS and Windows, on amd64 and arm64 | each person, on each machine where they or their agents work |
| `ariesd` | Linux, on amd64 and arm64 | the server's admin ([Running a server](server.md#3-install-ariesd)), or the server installer, below |

## Install aries

On Linux or macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh
```

The script installs the latest `aries` into `~/.local/bin` and prints the
line to add if that directory is not on your `PATH`. It never uses sudo or
edits your shell files. Before it installs anything, it checks:

- the release's Ed25519 signature, with OpenSSL 3 (without it, the script
  warns and checks only the sha256);
- the archive's sha256.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/install-checks-dark.svg">
  <img src="../assets/diagrams/install-checks.svg" alt="install.sh reads releases from where ARIES_RELEASES names, or else from GitHub, picks the release (--version, or else the latest), and downloads checksums.txt, checksums.txt.sig and the archive to a temporary directory. It checks the Ed25519 signature on checksums.txt against the key written in the script, then the archive's sha256 against checksums.txt; if either fails, nothing is installed. Otherwise it unpacks aries beside the target and renames it over ~/.local/bin/aries; without OpenSSL 3 it warns and checks the sha256 alone, and with --require-signature it refuses instead.">
</picture>

Where the install must be repeatable, as in a cloud environment's setup
script or CI, pin it: fetch the script at a release's tag, not from
`main`, and name the same release:

```sh
curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/vX.Y.Z/install.sh -o aries-install.sh
sh aries-install.sh --version vX.Y.Z --require-signature
```

The release key the signature is checked with is written in the
script, so pinning the script pins the key; `--version` pins the
binaries, and `--require-signature` fails rather than installing
unchecked. On a network with an allowlist, the install needs
`raw.githubusercontent.com`, `github.com` and the host GitHub redirects
a release's downloads to, `release-assets.githubusercontent.com` today.

Options go after `sh -s --`, for example
`curl -fsSL … | sh -s -- --version v0.2.0`:

| Option | Variable | Does |
|---|---|---|
| `--version vX.Y.Z` | `ARIES_VERSION` | Install that release instead of the latest |
| `--dir DIR` | `ARIES_DIR` | Install into DIR instead of `~/.local/bin` |
| `--server` | | Install `ariesd` instead (Linux only) |
| `--require-signature` | | Fail, rather than warn, when OpenSSL cannot check the signature |
| | `ARIES_RELEASES` | Read releases from a mirror instead of the default ([below](#where-releases-are-read-from)) |

On Windows, download the zip from the
[releases page](https://github.com/ariesworx/aries/releases) and put
`aries.exe` on your `PATH`, or run the script inside WSL.

**First run.** `aries` needs no configuration of its own beyond the
repository's `.aries.yaml`, which names the server by its URL
(`server.url`, HTTPS), and where the server's certificate is from a
company's or a site's own CA, that CA (`server.ca`); or, for a server
that serves SSH, by its host and host key
([Connect a repository](cli.md#connect-a-repository)). Either way it
signs in with the SSH key `ssh` would
use: a default file in `~/.ssh` (`%USERPROFILE%\.ssh` on Windows), such
as `id_ecdsa`, and then the keys in ssh-agent. The server refuses
Ed25519 and P-256 keys by default, so make a P-384 key if you have
none, `ssh-keygen -t ecdsa -b 384`
([Moving off Ed25519 and P-256](server.md#moving-off-ed25519-and-p-256)).
Send the admin that key's `.pub`, then run `aries whoami` in the repository: it prints your
principal and which key signed in. To sign in with another key, set
`ARIES_KEY_FILE` to the file's path
([Your key is your identity](cli.md#your-key-is-your-identity)).

## Install a server

On a fresh Ubuntu 24.04 LTS or 26.04 LTS machine, `install-server.sh` sets up the
whole server, `ariesd` included, as root:

```sh
curl -fsSLO https://raw.githubusercontent.com/ariesworx/aries/main/install-server.sh
sudo sh install-server.sh --admin alice --admin-key alice.pub --host aries.example.com --cert cert.pem --key key.pem --dry-run
```

It installs `ariesd` and `aries` with `install.sh`, so they are checked
the same way, and reads `ARIES_RELEASES` or `--releases` for a mirror.
By default the server serves HTTPS alone, with a certificate of yours
whose key is P-384 or ML-DSA (`--cert`, `--key`; [Moving off
ACME](server.md#moving-off-acme)), and no SSH; `--profile` chooses another
setup (a company's or a site's CA, a proxy, a site with no route out,
or SSH alone), `--enable-ssh` adds SSH, and `--plan` prints what a
choice serves and writes ([Profiles](server.md#profiles)).
Drop `--dry-run` to set the server up.
[With the installer](server.md#with-the-installer) has its options, its
steps and what it leaves to you.

To have Claude Code do this from your workstation, and run the server
afterwards, with every change shown to you before it runs, install the
`aries-ops` plugin from this repository
([Operate a server with Claude Code](server.md#operate-a-server-with-claude-code)).

## Download by hand

Each [release](https://github.com/ariesworx/aries/releases) carries:

- `aries` for Linux, macOS and Windows, and `ariesd` for Linux, on amd64
  and arm64, as `<binary>_<version>_<os>_<arch>.tar.gz` (`.zip` on
  Windows);
- `checksums.txt`, the sha256 of every archive;
- `checksums.txt.sig`, the Ed25519 signature of `checksums.txt`.

Unpack the binary onto your `PATH`, after you
[verify](#verify-a-download-by-hand) the download.

## Where releases are read from

`install.sh`, `aries upgrade` and `ariesd upgrade` read releases from
GitHub unless told otherwise. One environment variable,
`ARIES_RELEASES`, tells all three:

| `ARIES_RELEASES` | Reads |
|---|---|
| unset | The default built into the binary or the script: GitHub today |
| `github` | GitHub |
| `https://releases.example.com/aries` | A static tree on a host that serves files over HTTPS |
| `/srv/aries-releases`, or `file:///srv/aries-releases` | The same tree in a directory: an absolute path |

A static tree is a file `index.json` and one directory for each release,
named by its tag, holding the files listed under
[Download by hand](#download-by-hand)
([RELEASING.md](../RELEASING.md#publishing-to-a-static-host) has the
layout). On a server, the config file's `releases:` does the same for
`ariesd upgrade` ([Upgrades](server.md#upgrades)).

**A mirror is not trusted, and needs no key.** Whatever the source, a
release is installed only when the signature on its `checksums.txt`
verifies against the release key built into the binary or the script,
and the archive's sha256 is in that file. A mirror that serves anything
else is refused. Over HTTP the address must be `https://`; plain `http://`
is accepted only to `127.0.0.1` or `[::1]`. No redirect is followed, and
the address may hold no user name, password or query.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/install-sources-dark.svg">
  <img src="../assets/diagrams/install-sources.svg" alt="ARIES_RELEASES names one source: GitHub, a static tree served over HTTPS, or the same tree in a directory. The source only carries checksums.txt, checksums.txt.sig and the archive: install.sh, aries upgrade and ariesd upgrade each install a release only when the signature on checksums.txt verifies against the release key built into the reader and the archive's sha256 is listed there, and refuse any other file. A source can still withhold a newer release, but aries never installs an older one.">
</picture>

What a mirror, like any source, can do is withhold: one that goes on
serving an old `index.json` keeps `aries upgrade` saying `up to date`.
`aries` never installs a release older than the one it is. `install.sh`
has nothing to compare with and installs the newest release the index
lists, so pass `--version` when you know which you want.

**Without a network.** Carry a release's files in on any medium: the
archives you need, `checksums.txt` and `checksums.txt.sig`. Put them in
a directory named by the tag, and name its parent:

```sh
mkdir -p /srv/aries-releases/v0.6.0
cp aries_0.6.0_linux_amd64.tar.gz checksums.txt checksums.txt.sig /srv/aries-releases/v0.6.0/
ARIES_RELEASES=/srv/aries-releases sh install.sh --version v0.6.0
```

A release named by `--version` needs no `index.json`. `aries upgrade`
looks for the latest release and so needs one; from a checkout,
`go run ./internal/tools/releaseindex v0.6.0 DIR /srv/aries-releases`
copies the release's files from DIR and writes it. To serve one mirror
to many machines, put the directory behind any HTTPS file server and
set `ARIES_RELEASES` to its URL.

## Build from source

```sh
go install github.com/ariesworx/aries/cmd/aries@latest
go install github.com/ariesworx/aries/cmd/ariesd@latest
```

Each builds the same code, unsigned, into `$(go env GOBIN)` or
`$(go env GOPATH)/bin`. Under a version manager such as mise, that is the
manager's own directory, which changes with the Go version. Prefer the
script. On a server, put `ariesd` where
[step 3](server.md#3-install-ariesd) installs it.

### A dev build beside a release

A build without a release's version, from `go build`, `go install` or a
checkout, reports `dev` and speaks the protocol of the commit it was
built from. On `main` that is often a protocol no release speaks yet,
and a server on the last release refuses it at the handshake with exit
code 3. `aries version` says so before you try:

```console
$ aries version
aries dev (protocol 15, a dev build)
aries: note: a dev build speaks the protocol of the commit it was built from, …
```

To work on Aries and still reach a server that runs a release, keep the
release's `aries` on `PATH` and the dev build under another directory,
called by its path:

```sh
curl -fsSL https://raw.githubusercontent.com/ariesworx/aries/main/install.sh | sh -s -- --version v0.10.0
go build -o ~/aries-dev/aries ./cmd/aries
~/aries-dev/aries version
```

Or the other way round: install the release into a directory of its
own with `--dir`, as in `sh -s -- --version v0.10.0 --dir ~/aries-release`,
and call it by that path. Install the release the server runs: the
dev build's refusal names the server's version. `aries upgrade`
replaces only the binary it is run as.

## Verify a download by hand

Work from a checkout of the release's tag, so the public key comes from the
repository rather than from the download. For release v0.2.0 on Linux:

```sh
git clone --branch v0.2.0 https://github.com/ariesworx/aries
cd aries
gh release download v0.2.0 -p checksums.txt -p checksums.txt.sig -p 'aries_0.2.0_linux_amd64.tar.gz'
go run ./internal/tools/releasekey verify checksums.txt
sha256sum --ignore-missing -c checksums.txt
gh attestation verify aries_0.2.0_linux_amd64.tar.gz --repo ariesworx/aries
```

| Command | Checks |
|---|---|
| `releasekey verify` | The signature on `checksums.txt`, against the keys in `internal/release/keys.go` |
| `sha256sum -c` | The archive against `checksums.txt` (on macOS, `shasum -a 256 -c`) |
| `gh attestation verify` | GitHub's build provenance: the archive was built by this repository's release workflow |

Releases are signed in CI with a key that only the maintainer's approved
release runs can use. [RELEASING.md](../RELEASING.md) has the details and
the trade-offs.

## Upgrade and roll back

| Command | Does |
|---|---|
| `aries upgrade --check` | Print one line: your version, the latest, and whether to upgrade. Changes nothing |
| `aries upgrade` | Replace `aries` with the latest release, after checking its signature and checksum |
| `aries upgrade --rollback` | Restore the binary the last upgrade replaced |

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/diagrams/install-upgrade-dark.svg">
  <img src="../assets/diagrams/install-upgrade.svg" alt="aries upgrade reads the latest release from the source and stops if it is not newer, and refuses with a fix if a package installed aries. Otherwise it fetches the release, checking its signature and sha256, stages the new binary beside aries and runs it to check that its version is the tag, copies aries to aries.prev and renames the new binary over aries. aries upgrade --rollback moves aries.prev back over aries, once; ariesd upgrade swaps its binary the same way, with more checks and a restart.">
</picture>

`aries upgrade` never runs by itself. When the server runs a newer version
than your `aries`, each command prints a one-line notice, and `prime`, which
starts an agent's session, includes it. To upgrade the server, see
[Upgrades](server.md#upgrades).

`aries upgrade` reads the release from GitHub, or from the mirror
`ARIES_RELEASES` names ([Where releases are read
from](#where-releases-are-read-from)), and asks your Aries server
nothing, so it works when the server refuses your `aries` as too old.

**Installed by a package.** `aries upgrade` and `--rollback` refuse to
replace an `aries` that a package installed, and say what to do: on
macOS, one that a package's receipt lists (`pkgutil --file-info`), unless
run as root (`sudo aries upgrade`); on Windows, one in
`%LOCALAPPDATA%\Programs\Aries` or `%ProgramFiles%\Aries`, where the
`.msi` installs it. Releases do not carry a `.pkg` or an `.msi` yet: if
a package from elsewhere installed `aries`, install the new version the
same way, so the package's records name the version you run.
`--check` still answers.

**When the server is newer, or older.** A release that changes the
protocol keeps accepting the one before it, so the server is upgraded
first and each `aries` after, at its own pace. An `aries` the server no
longer accepts, or one newer than the server, is refused at the
handshake with exit code 3 and a `fix:` line naming which side to
upgrade. Run `aries upgrade` on each machine, then restart your agents:
the MCP server an agent's harness started is the old `aries` until the
harness starts it again. If your `aries` is the newer one,
`aries upgrade --rollback` puts your previous `aries` back until the
server is upgraded.

**Coming from v0.4.x or earlier.** An upgrade in place is not possible.
A v0.4.x `aries` looks for releases under the project's former names
and trusts only the former release key, so `aries upgrade` finds
nothing it would install, and a v0.5.0 server refuses it anyway.
Install `aries` again with the script above, and follow
[Upgrading to 0.5](upgrade-to-0.5.md).

## Uninstall

1. In each repository you set up, run `aries setup --all --remove`. Add
   `--global` if you set agents up for every repository, and run
   `aries setup claude-desktop --remove` if you registered Claude Desktop.
2. Delete `aries`, and the `aries.prev` that an upgrade leaves beside it, from
   `~/.local/bin` or wherever you installed it.
