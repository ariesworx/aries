# Packaging: an icon, and installers for macOS and Windows

**Design, 23 October 2026 (aries-j3x2mda6); decided 16 December 2026
(decision 106 in [aries.md](aries.md), ar-5oa7gobp).** Nothing in it is
built beyond the mark (decision 105), and everything it proposes for
the release workflow, signing or a certificate is the maintainer's to
add, review and merge (AGENTS.md, rules 3 and 4). §8 has the
maintainer's answers, and §6.1 the slices chosen, with their issues.

## 1. Why

The maintainer, 23 October 2026: "Can we build an icon for aries that
people can see or install via .dmg or .exe as well?"

Today each release carries `aries` for Linux, macOS and Windows and
`ariesd` for Linux, as `.tar.gz` and `.zip` archives, with
`checksums.txt` and its Ed25519 signature (`release.yml`,
[install.md](../install.md#download-by-hand)). `install.sh` installs
`aries` into `~/.local/bin` without sudo, and `aries upgrade` swaps the
running binary in place after checking the signature
(`internal/release/swap.go`). A Windows user downloads the zip and puts
`aries.exe` on `PATH` by hand. There is no icon, no `.dmg`, `.pkg`,
`.msi` or `.exe` installer, and no Apple or Authenticode signature.

Two things are being asked, and they are separable:

- **An icon**, so that Aries is recognizable where an icon is shown.
- **An installer a person double-clicks**, on macOS and on Windows,
  that puts `aries` on `PATH`.

The second is where the cost is: on both systems an installer that is
not signed by a certificate the system trusts is met with a warning
that most people read as "this is malware" (§3.1, §4.1). An unsigned
installer is worse than none, because the zip and `install.sh` raise
no such warning today on the paths people use (§3.1).

## 2. The icon

### 2.1 Where it would be seen

| Place | Shows an icon? | Needs |
|---|---|---|
| A `.dmg`'s volume and window | Yes: the mounted volume's icon (`.VolumeIcon.icns`) and a background image | `.icns`, a PNG background |
| A macOS `.pkg` | Only inside Installer's window, as a background or logo; the `.pkg` file itself shows Installer's generic icon once downloaded | a PNG |
| A Windows installer and Add/Remove Programs | Yes: the installer `.exe`'s own icon, and the entry in Settings, Apps (`ARPPRODUCTICON` in an `.msi`) | `.ico` |
| `aries.exe` in Explorer and the taskbar | Only if the icon is embedded as a Windows resource at build time (a `.syso` beside `cmd/aries`); a Go binary has none by default | `.ico`, and a tool to write the `.syso` (§5.2) |
| The Claude Desktop extension (identity.md §9, slice N7) | Yes: an MCP bundle's `manifest.json` names an icon | a PNG |
| The README, the docs, the GitHub repository's social preview | Yes | the SVG, a PNG |
| `aries` and `ariesd` on Linux, `aries` run in a terminal, `aries tui` | No. A terminal's title is text (OSC 0 and 2 set a string, not an image), and a CLI binary on macOS or Linux carries no icon a shell shows | nothing |

So the icon matters for exactly the installers asked about, the desktop
extension that identity.md already plans, and the project's pages. It
does nothing for `aries tui` or for people who install with
`install.sh`.

### 2.2 One source, the rest built from it

- **The source is one SVG**, `assets/icon/aries.svg`, drawn on a square
  canvas, legible at 16 px (a single bold mark with no text and no fine
  lines), with a variant for dark backgrounds only if the mark needs
  one. Text in an icon does not survive 16 px and would have to be
  translated.
- **PNGs at 16, 32, 48, 64, 128, 256, 512 and 1024 px are rendered from
  it and committed beside it.** Rasterizing SVG is not in Go's standard
  library, and an SVG renderer is a dependency we would rather not take
  into the release (rule 4). The person who changes the SVG renders the
  PNGs once with any tool (Inkscape, `rsvg-convert`) and commits them;
  a small-size PNG may be hand-tuned, which is the usual practice for
  16 and 32 px anyway.
- **`.ico` and `.icns` are packed from the PNGs by a tool in this
  repository**, `internal/tools/icons`, on the standard library alone:
  both formats are a short header and a table of entries, and both
  accept PNG data for each size (ICO since Windows Vista; ICNS's
  `ic07` to `ic10` types). No new dependency, and it runs on Linux, so
  the build job need not be on macOS for this. A test holds the
  committed `.ico` and `.icns` to what the tool makes of the PNGs, so
  they cannot drift; `iconutil` on macOS can check the `.icns` by hand.

### 2.3 Who draws it

A person, not an agent. The icon is the project's identity, it outlives
any one release, and it may be registered as a mark. The choices were
the maintainer's (§8, questions 1 and 2), and decision 105 made them:
the mark is the copyright holder's own, the Ariesworx ram, and its
files are in `assets/icon`.

Rule 1 applies to the artwork: the SVG names no person or host, and
carries no wordmark. The mark itself is the copyright holder's, the
Ariesworx ram (decision 105 in [aries.md](aries.md)), which rule 1
admits as the project's mark; its files name no other organization.
Its license was a question (§8, 2), answered there.

What decision 105 left of this section's plan: the `.ico` was packed by
a program that is not in the repository, and there is no `.icns`.
`internal/tools/icons`, its test and the `.icns` are what is left of
slice K1 (§6.1).

## 3. macOS

### 3.1 What Gatekeeper does today, and would do

Gatekeeper checks a file that carries the quarantine attribute
(`com.apple.quarantine`), which a browser, Mail, AirDrop and most
download tools set, and `curl` does not. So:

- **`install.sh` is not affected**: it fetches with `curl`, and the
  binary it installs carries no quarantine attribute. Neither is
  `aries upgrade`, which writes the file itself, nor `go install`.
- **A `.tar.gz` downloaded in a browser** is quarantined, and Archive
  Utility passes the attribute to `aries` when it unpacks it. Run from a
  terminal, an unsigned, un-notarized `aries` is refused. Go's linker
  signs every `darwin/arm64` binary ad hoc, because Apple silicon runs
  nothing unsigned, but an ad hoc signature is not a Developer ID and
  does not satisfy Gatekeeper. A person who knows to can run
  `xattr -d com.apple.quarantine aries`; most will not know to.
- **An unsigned `.pkg` or `.dmg` downloaded in a browser** is refused
  when opened. Since macOS 15 the Control-click, Open override is gone:
  the person opens System Settings, Privacy & Security, and chooses
  Open Anyway beside a notice that the file "was blocked to protect
  your Mac" (Apple's announcement and press coverage, Read; reports
  that 15.1 removed even that are **Not confirmed**).

So an unsigned installer is a regression: it adds a warning on the
very path, double-clicking a download, that it exists to make easy.
**An installer for macOS is worth building only signed and
notarized.**

### 3.2 What signing and notarization need

- **Membership of the Apple Developer Program**, as an organization:
  99 USD a year (Apple's fee, as known in 2026), a D-U-N-S number for
  the legal entity, and an Account Holder who is a person at it. The
  copyright holder already has one (§8, 4), so there is no enrollment
  step.
- **Two certificates** from that account: *Developer ID Application*,
  which signs `aries` itself (`codesign --options runtime --timestamp`;
  notarization requires the hardened runtime and a secure timestamp),
  and *Developer ID Installer*, which signs a `.pkg` (`productsign`, or
  `productbuild --sign`). Each is a private key and its certificate,
  exported as a `.p12` with a password.
- **Credentials for the notary service**: an App Store Connect API key
  (its issuer id, key id and `.p8` file) for `xcrun notarytool submit
  --wait`, preferred over an Apple ID with an app-specific password
  because it is not a person's login and can be revoked alone.
  `xcrun stapler staple` then attaches the ticket to a `.pkg` or
  `.dmg`, so it opens without a network; a bare Mach-O binary cannot be
  stapled, and Gatekeeper looks its ticket up online.
- **Where they live**: all three are new secrets of the gated `release`
  environment, created and stored by the maintainer, read only by the
  run the maintainer starts (rule 3; the same rule identity.md §9 gives
  the desktop extension's certificate). No agent creates, sees or
  handles them, and the steps that use them are the maintainer's to
  add.
- **Where the tools run**: `codesign`, `productbuild`, `notarytool`
  and `stapler` are Xcode's and run on a macOS runner (`macos-15`,
  with the Xcode version selected by path, not left to the image). The
  alternative is `rcodesign` (the `apple-codesign` project, MPL-2.0,
  Read), which signs and notarizes from Linux; it is one more tool to
  admit and pin, and keeps the job on Ubuntu (§5.2).

### 3.3 `.pkg` or `.dmg`

`aries` is a CLI. A `.dmg` is the convention for an *app*: a window
with the app and an alias to `/Applications` to drag it onto. There is
no drag target that puts a binary on `PATH`, so a `.dmg` of `aries`
would hold the binary and a README telling the person to copy it, which
is the zip with extra steps, or would hold a `.pkg`.

**A `.pkg` fits**: a flat package, built by `pkgbuild` and
`productbuild` with a distribution file, that installs
`/usr/local/bin/aries` (on the default `PATH` through `/etc/paths`, on
Intel and Apple silicon alike), with the license page, the icon as
Installer's background, and a universal binary (`lipo` of the `amd64`
and `arm64` builds) so one file serves both. It is also what an
organization's device management (Jamf, Intune, Kandji) deploys: they
take a signed `.pkg`, not a `.dmg`.

**The `.dmg` holds the `.pkg`**: a signed, notarized, stapled `.dmg`
with the icon as its volume icon. The maintainer chose to ship both
(§8, 4; slice K5). Making one needs `hdiutil`, which is macOS-only.

### 3.4 What a `.pkg` changes for `aries upgrade`

A `.pkg` installs as root: `/usr/local/bin/aries` is root's, and
`aries upgrade`, which writes the new binary beside the old
(`Swap.stage`, `keepPrevious`), fails for the person running it. And
the package database (`pkgutil --pkgs`) would go on naming the old
version. So `aries upgrade` should notice a binary it did not install
and say what to do, a refusal with a fix (rule 11): "installed by the
macOS package; download the new `.pkg`, or run `sudo aries upgrade`".
It can tell by the path, or by a receipt (`pkgutil --pkg-info`). That
is a client change with a test and a line in install.md; it needs no
protocol change.

## 4. Windows

### 4.1 What SmartScreen does without a signature

A file downloaded in a browser carries the Mark of the Web (a
`Zone.Identifier` stream). Opening an unsigned `.exe` or `.msi` that has
one shows SmartScreen's "Windows protected your PC", with the Run
anyway button hidden behind More info. Today's `aries.exe` from the zip
draws the same warning only when run from Explorer; run from a
terminal, the usual way for a CLI, it does not. So, as on macOS, **an
unsigned installer adds a warning to the path it is meant to ease.**

A signature does not end the warning at once. SmartScreen builds
reputation per publisher and per file over downloads; a new
certificate, and a new release's new hash, may still warn for a while.
Extended validation (EV) certificates used to carry reputation from
the first download; Microsoft is reported to have ended that in 2024
(vendor and forum reports, Read; no Microsoft policy page found, so
**Not confirmed**). Whatever the class, it helps to sign `aries.exe`
inside the zip too, so that Defender and SmartScreen see one publisher
on every file.

### 4.2 What Authenticode signing needs

- **A code-signing certificate for the legal entity.** Since 2023 the
  CA/Browser Forum requires its key to be on hardware (a token or an
  HSM), so a `.pfx` in a secret is no longer an option. Two ways fit
  a workflow, and the maintainer chose the first (§8, 5):
  - **Azure Artifact Signing** (formerly Trusted Signing): Microsoft
    holds the key and issues short-lived certificates after validating
    the organization; about 9.99 USD a month for the Basic tier
    (Microsoft Learn, Read; the product page says free for now, so the
    price is **Not confirmed**). Its eligibility rules for organizations
    (country, years of history) are to be checked on sign-up. It signs
    through `signtool` with its plugin, or Microsoft's Action
    (`azure/trusted-signing-action`), with an Entra application's
    credentials, which can be a federated credential bound to the
    `release` environment, so no long-lived secret is stored at all.
  - **An OV certificate from a CA with a cloud key** (DigiCert KeyLocker,
    SSL.com eSigner and others): a few hundred USD a year, signed
    through the CA's tool or `jsign`.
- **Where the tool runs**: `signtool` is the Windows SDK's and needs a
  Windows runner; `jsign` (Apache-2.0, Java) and `osslsigncode`
  (GPL-3.0) sign from Linux. Either is a tool to admit (§5.2).
- **Where the credential lives**: in the `release` environment, the
  maintainer's (rule 3). The same certificate can sign the desktop
  extension's MCP bundle (identity.md §9), which needs a code-signing
  certificate anyway; one purchase serves both.

### 4.3 Which installer

| | WiX (`.msi`) | Inno Setup (`.exe`) | NSIS (`.exe`) |
|---|---|---|---|
| Output | Windows Installer package | an installer program | an installer program |
| Builds on | Windows (`wix` as a .NET tool) | Windows | Linux or Windows (`makensis`) |
| Adds to `PATH` | Declaratively (`Environment` element), removed on uninstall | By a script in the installer | By a plug-in (EnVar) |
| Per user, no UAC | Yes (per-user package) | Yes | Yes |
| Device management (Intune, Group Policy, SCCM) | Native: silent install, upgrade codes, repair | Silent flags; wrapped as a Win32 app | Silent flags; wrapped as a Win32 app |
| License | MS-RL source; since v6 an Open Source Maintenance Fee is asked of organizations with over 10,000 USD of revenue that use its binaries (WiX's docs, Read) | Inno Setup's own permissive license | zlib |

**WiX's `.msi` fits the product's goal best**: an organization deploys
an `.msi` through its device management without wrapping it, and
Windows Installer removes the `PATH` entry it added. It is the costliest
to build (a Windows runner, the .NET SDK, and WiX's maintenance fee
if it applies; §8, 6). **NSIS is the
cheapest**: it builds on the Ubuntu runner the release already uses,
under zlib, but it is an `.exe`, and its `PATH` handling is a plug-in.
Inno Setup sits between and has no advantage here that WiX or NSIS
lacks. **The maintainer chose WiX's `.msi`**, on a Windows runner
(§8, 6).

A per-user install (`%LOCALAPPDATA%\Programs\Aries`, the user's
`PATH`) needs no administrator, and `aries upgrade` can still swap the
binary there (`swap.go` already renames the running `.exe` aside on
Windows). Windows Installer would then hold a stale version and may
"repair" the old file back; so, as on macOS, `aries upgrade` should
refuse on an install it did not make and name the new `.msi` (§3.4).

**As built (K2, December 2026).** `aries upgrade` and `--rollback`
refuse on macOS when `pkgutil --file-info` finds a receipt listing the
binary, whatever the package's id, unless run as root; and on Windows
when the binary is in `%LOCALAPPDATA%\Programs\Aries` or
`%ProgramFiles%\Aries` (or `%ProgramFiles(x86)%\Aries`), by path alone,
always (`internal/cli/upgrade_package.go`). K4's `.msi` installs into
one of those directories, or that list changes with it.

## 5. How it fits the release

### 5.1 The workflow

Today's order is: the `build` job (no secrets) builds the archives,
writes `checksums.txt` and attests their provenance; the maintainer
then starts `sign-and-publish`, which alone reads `ARIES_RELEASE_KEY`,
signs `checksums.txt` and publishes. Apple's and Microsoft's signatures
change the binaries' bytes, so they must come before `checksums.txt` is
written, and they need secrets, which the `build` job must not have.
So platform signing moves the archives' last step into the run the
maintainer starts:

1. `build` (unchanged in trust): builds every archive, unsigned, plus
   the icons and the unsigned `.pkg` and `.msi` inputs, and uploads them.
2. `sign-and-publish`, in the `release` environment, after its checks of
   who started it (the maintainer's choice over a third run, §8, 8): a
   macOS job signs `aries` for darwin with the Developer ID, builds and
   signs the `.pkg` and the `.dmg`, notarizes and staples them; a
   Windows job signs `aries.exe` through Azure Artifact Signing, builds
   and signs the `.msi`; then the darwin and
   windows archives are repacked with the signed binaries, and only then
   is `checksums.txt` written, attested and signed with the release key,
   as today.

The release key's step, `internal/release/keys.go` and
`internal/tools/releasekey` do not change (rule 3), and
`checksums.txt.sig` still covers every file, the installers included,
so `aries upgrade` and `install.sh` verify them as they verify the
archives. The provenance attestation moves to step 2, since it must
name the files that ship; step 2 then needs `id-token: write` and
`attestations: write`. The independent rebuild (supply-chain.md, SC4)
compares the binaries with their signatures removed
(`codesign --remove-signature`, `osslsigncode remove-signature`), or
the unsigned archives that step 1 keeps, which the release can publish
beside the signed ones.

`install.sh` and `aries upgrade` stay the main path, unchanged, and the
README's install section keeps them first; the installers are a
download for people who want one, listed in install.md under their
own heading.

### 5.2 What it would take in (rule 4)

An agent proposes these and adds none of them, nor their `deps.allow`
lines; each is pinned (an Action by commit, a tool by a version and a
checksum or a `go.sum`) and taken no sooner than 14 days after its
release (30 for a new major version):

| Need | Option | Kind | Scope |
|---|---|---|---|
| Pack `.ico` and `.icns` | `internal/tools/icons`, ours, standard library | none | |
| Embed the icon in `aries.exe` | write the `.syso` resource ourselves (the format is small), or `github.com/tc-hib/winres` | a module, if taken | tools |
| macOS signing and notarization | Xcode on a `macos-15` runner; or `rcodesign` from Linux | a runner image; or a tool | actions / tools |
| `.pkg` | `pkgbuild`, `productbuild` (Xcode) | runner | |
| `.dmg`, if wanted | `hdiutil` (macOS) | runner | |
| Windows signing | `azure/trusted-signing-action`; or `signtool`; or `jsign` | an Action; or a tool | actions / tools |
| Windows installer | WiX (`dotnet tool install wix --version …`); or NSIS (`makensis` from Ubuntu's archive) | a tool | tools |

`internal/depcheck` today holds Go modules, the tools module and every
workflow's `uses:`. A NuGet tool (WiX) or a Java one (`jsign`) is
outside what it reads, and `deps.allow`'s header says programs that
are not Go modules are not listed there. The slice that adds one
extends the file's rule and the test to it, so that nothing in the
release's path goes unlisted; that is part of its cost.

### 5.3 What stays out

- **`ariesd`** gets no installer: it runs on Linux, where
  `install-server.sh` and the archives serve.
- **Homebrew, winget and Scoop.** Not asked, and listed because they
  are the cheapest way to "install like an app": a Homebrew formula in
  a tap of the project's, a winget manifest pointing at the zip (winget
  installs a portable zip onto `PATH`), a Scoop manifest. None needs an
  installer, an icon or, for the formula and Scoop, a platform
  signature (Homebrew fetches with `curl`; winget's zip still meets
  SmartScreen only when run from Explorer). The maintainer wants a
  Homebrew tap and a winget manifest, as a design of their own (§8, 7;
  ar-xrvkoo6t), not as a slice of this one.

## 6. Options

| | Option | What people get | Cost | Maintainer's work |
|---|---|---|---|---|
| A | **Icon only** | The mark on the README, the repository and, later, the desktop extension | A designer's fee, or the maintainer's time | Choose the mark |
| B | **A, and package managers** (§5.3) | `brew install`, `winget install`; no warnings | None in fees | Own the tap; approve winget's pull requests |
| C | **A, a signed `.pkg`, and signed darwin binaries** | Double-click install on macOS, device management, no Gatekeeper warning on any download | 99 USD a year (an account already held) | Make the certificates and the API key, store them, review the signing steps |
| D | **C, and a signed Windows `.msi`** | The same on Windows, through Intune or by hand | C, and about 120 USD a year (Artifact Signing) or a few hundred (an OV certificate), and WiX's fee if it applies | C, and validate with Microsoft or a CA |
| E | Unsigned `.pkg` and installer | A warning on every download | None | Little |

**Decided (16 December 2026, decision 106): A, C and D now, with the
`.dmg` beside the `.pkg`; B as a design of its own; never E.** The
design had recommended A now, then C, then D only when an organization
asked to deploy on Windows, with B whenever wanted.

- **A is done** but for packing: decision 105 chose the mark and put
  its files in `assets/icon`; what is left is K1's tool and `.icns`.
- **C**, because the people Aries serves first (developers and their
  agents) are mostly on macOS and Linux, the copyright holder already
  has an Apple Developer account, and signed darwin binaries fix the
  browser-download case for the archives too, not only for the `.pkg`.
- **D now, not when asked**: the maintainer's call. Azure Artifact
  Signing holds the key, and its certificate can serve the desktop
  extension's bundle as well (identity.md §9).
- **B** as its own design (ar-xrvkoo6t).
- **E never** (§3.1, §4.1).

### 6.1 Slices, chosen

| Slice | Holds | Size | Issue |
|---|---|---|---|
| K1 | What decision 105 left: `internal/tools/icons` packing `aries.ico` and `aries.icns` from the committed PNGs, with its test, and the `.icns` committed (the SVG, its PNGs, the `.ico` and the icon in the README are in) | half a day | ar-kv4klh5h |
| K2 | `aries upgrade` refuses an install it did not make, with a fix (§3.4, §4.3) | 1 day | ar-cqr4bbig |
| K3 | The macOS job: universal binary, Developer ID signature, `.pkg`, notarization, stapling; the darwin archives repacked; the attestation moved into `sign-and-publish`; install.md | 2 days, and the maintainer's certificates and notary key | ar-fpltgdo5 |
| K4 | The Windows job: Authenticode on `aries.exe` through Azure Artifact Signing, WiX's `.msi` with its icon; install.md | 2 days, and the maintainer's validation with Microsoft | ar-sktyhudt |
| K5 | The `.dmg` holding the `.pkg`, with the `.icns` as its volume icon | half a day | ar-ljl66pg7 |

K2 lands before K3 or K4 ships, and both issues depend on it; K5 depends
on K3 and K1. K3, K4 and K5 change `release.yml`, and are the
maintainer's to review and merge (rule 3; the memory `merges`).

## 7. Costs

| Item | Cost | Recurs |
|---|---|---|
| Apple Developer Program, organization | 99 USD (Apple, as known in 2026); already held | yearly |
| D-U-N-S number | free from Dun & Bradstreet for Apple's enrollment; already held with the account | once |
| Azure Artifact Signing, Basic | about 9.99 USD a month (Microsoft Learn, Read; **Not confirmed**) | monthly |
| or an OV code-signing certificate with a cloud key | a few hundred USD (CAs' price lists vary; not read for this) | yearly |
| WiX's Open Source Maintenance Fee | a GitHub sponsorship, if WiX's terms apply | while used |
| A designer for the mark | the maintainer's to set | once |
| A macOS runner | billed by the minute on a private repository; free for a public one | per release |

## 8. The maintainer's answers

The maintainer answered these on 16 December 2026; decision 106 in
[aries.md](aries.md) records them. Each question is kept as it was
asked, with its answer.

1. **The mark.** Who draws it: the maintainer, a commissioned designer
   (rights assigned to the copyright holder), or an agent's placeholder
   until one is chosen?
   **Answered by decision 105**: the copyright holder's own mark, the
   Ariesworx ram, whose files are in `assets/icon`. Not reopened here.
2. **Its license.** The icon under AGPL-3.0-only with the code, or kept
   apart as a mark, with a line in the README saying forks use their
   own?
   **Kept apart.** The ram is Ariesworx LLC's brand mark (decision 105)
   and is not licensed under AGPL-3.0-only with the code; a fork uses
   its own mark. A line beside the README's license notice and one in
   `assets/icon/README.md` say so.
3. **The publisher's name.** An Apple Developer ID shows "Developer ID
   Application: *the legal entity* (TEAM)", an Authenticode certificate
   names the entity, and an `.msi`'s `Manufacturer` and a `.pkg`'s
   distribution file name a publisher in files in this repository.
   Rule 1 names Ariesworx LLC only where the project's legal standing is
   the subject (the license notice, the CLA, the decisions on them, a
   publisher of record) and in the repository's address. Do the
   installers' publisher fields count, or do they get a neutral "Aries"
   and leave the entity to the certificates, which are not in the
   repository?
   **They count.** The `.msi`'s `Manufacturer` and the `.pkg`'s
   distribution file name Ariesworx LLC, as the publisher of record this
   design names (rule 1's exception). Nothing else of the account goes
   into the repository: no team id, certificate subject or tenant id.
4. **macOS.** Enroll in the Apple Developer Program (option C)? A
   `.pkg` alone, or also a `.dmg` around it?
   **Option C, and both**: a `.pkg` and a `.dmg` holding it (K5 is in).
   The copyright holder already has an Apple Developer account, so
   there is no enrollment step. What is left is the maintainer's:
   making the Developer ID Application and Installer certificates and
   the notarization API key, and storing them in the `release`
   environment.
5. **Windows.** Option D now, later, or only when an organization asks?
   Azure Artifact Signing or a CA's OV certificate?
   **Option D now, with Azure Artifact Signing.** Its account and the
   validation of the organization are the maintainer's.
6. **Which Windows installer.** WiX's `.msi`, with its Windows runner
   and its maintenance fee if it applies, or NSIS's `.exe` from Ubuntu?
   **WiX's `.msi`, on a Windows runner.** Whether WiX's maintenance fee
   applies, and paying it, is the maintainer's to settle.
7. **Package managers.** A Homebrew tap and a winget manifest, as a
   separate design (option B)?
   **Yes, as a separate design** (ar-xrvkoo6t), not a slice here.
8. **Where platform signing runs.** In the `sign-and-publish` run, with
   the attestation moved there (§5.1), or a third run the maintainer
   starts between build and sign?
   **In the `sign-and-publish` run**, with the provenance attestation
   moved there (§5.1).
