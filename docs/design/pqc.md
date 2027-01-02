# Post-quantum cryptography: the inventory and the plan

Research and design, 31 December 2026 (ar-orx3dsav); the parameters
and the schedule decided by the maintainer the same day. It reads the
US Government's follow-up joint statement on post-quantum cryptography
of 30 December 2026, surveys every place Aries uses or accepts
public-key cryptography, a key exchange or a hash, and sets out stages
that do what the statement asks ahead of its timeline, all by 31 March
2027. It changes no code; the decisions, all made by the maintainer
on 31 December 2026, are in §6.
Nothing in it is built. (2 January 2027: P0 and P1, and P2's and P3's
R1 and R2, shipped together in v0.13.0, as the As built notes below
say; R3 and P4 are open, by 31 March 2027.)

Every fact about the statement is quoted from its text (§1, with the
source of the text). Every fact about Go, `golang.org/x/crypto` and
pgx is read from their source at the versions this repository pins
(`go.mod`: `toolchain go1.27.5`, `golang.org/x/crypto v0.61.0`,
`github.com/jackc/pgx/v5 v5.13.0`), with the file and line. Where a
fact belongs to software Aries does not build (OpenSSH on the server,
Postgres's OpenSSL, an identity provider, a CA), it is marked **not
checked here**, and the stage that depends on it says how to check it.

## Contents

1. [The statement](#1-the-statement)
2. [What it asks of Aries](#2-what-it-asks-of-aries)
3. [The inventory](#3-the-inventory)
4. [What the dependencies offer](#4-what-the-dependencies-offer)
5. [The plan](#5-the-plan)
6. [Decisions for the maintainer](#6-decisions-for-the-maintainer)
7. [What this does not cover](#7-what-this-does-not-cover)

## 1. The statement

**Source.** "USG Follow-Up Joint Statement on Post-Quantum
Cryptography", a press release of 30 December 2026 from ODNI, ONCD,
NSA, CISA and NIST, published on nsa.gov (article 4687735). nsa.gov
refuses cloud sessions, so the text was pasted by the maintainer onto
ar-orx3dsav on 31 December 2026; the quotations below are from that
paste. The documents it cites, and what this research could read of
them, are listed at the end of this section.

**Why.** "the US Government has determined that mathematical discoveries
by US frontier SI labs have revealed novel findings that pose a risk to
some traditional public key cryptography", and "this call for
accelerated Post-Quantum Cryptographic (PQC) migration should be treated
with an increased sense of urgency and prioritization". It follows a
joint statement of 2 December 2026, and cites Executive Order 14412,
"Securing the Nation Against Advanced Cryptographic Attacks", signed in
June 2026.

**What is to be migrated.** "the following cryptographic algorithms
should be migrated to PQC on an accelerated timeline":

| Named by the statement | Its words |
|---|---|
| DSA | "DSA (Digital Signature Algorithm)" |
| Deprecated Diffie-Hellman groups | "Deprecated Diffie-Hellman groups (such as IKE groups 22, 23 and 24)" |
| Pairings | "Elliptic Curve Pairing-based cryptography" |
| Prime-field curves other than P-384 and P-521 | "Cryptography based on Prime Field Elliptic Curves other than P-384 or P-521 (such as EC DH P-256, EC DSA P-256, or Ed25519)" |

**What it approves.** Migration "to NIST's PQC standards when securing
sensitive information or systems". "Where needed as an interim step,
industry should migrate to algorithms that remain approved in NIST's
revised cryptographic algorithm guidelines" (csrc.nist.gov's
crypto-transitions project). National security systems migrate to CNSA
2.0, "or CNSA 1.0 until the 2.0 algorithm implementations are possible".
P-384 and P-521 are excluded from the list above, which is to say the
statement does not ask for their migration on the accelerated timeline.

**The timeline.** The statement gives no dates. It gives two speeds:

- "DSA, the deprecated Diffie-Hellman groups, and pairing-based
  cryptography are the most vulnerable and should be mitigated
  immediately by configuring or updating to approved cryptography,
  implementing other compensating controls which eliminate exposure to
  adversary attack, and/or adding layers of protection until full
  configuration or updates can be implemented."
- "Elliptic curve cryptography should be quickly transitioned in
  accordance with NSA's CSA and guidance from NIST and CISA."

**Priorities.** "High-value assets and related systems should be
prioritized over other assets, assuming algorithms and exposure are the
same", and "prioritization should account for confidentiality risks to
long-term sensitive data, keys underpinning trust infrastructure and
authentication, exposure to adversarial attack (e.g., internet-facing
versus internal system), and time to transition."

**Hybrid or pure.** The statement says nothing of hybrid against pure
post-quantum algorithms. Its interim step is to algorithms "that remain
approved" in NIST's guidelines, and its target is "NIST's PQC
standards". This plan uses hybrids (a classical exchange and ML-KEM
together) as the first step because both are then needed to break a
session, and because they are what the libraries Aries uses offer by
default (§4); whether a hybrid counts as the end state is decision PQ-1.

**What it does not name.** The statement as quoted does not name RSA,
finite-field Diffie-Hellman groups other than "deprecated" ones, hash
functions, or symmetric ciphers. This plan does not read more into it.

**Cited documents, and what was read of them.**

| Document | Read here? |
|---|---|
| The 30 December 2026 statement | Yes, from the maintainer's paste on the issue |
| The 2 December 2026 joint statement | No: only as the statement cites it |
| Executive Order 14412 (June 2026) | No: only as the statement cites it |
| NSA's CSA, "Immediate Actions Push Toward PQC" (media.defense.gov; its URL dates it 1 December 2026) | **Not yet**: media.defense.gov refuses cloud sessions. Its facts are **to cite**; nothing in this document comes from it |
| NIST's crypto-transitions timelines (csrc.nist.gov/projects/crypto-transitions/timelines, "Last Updated: December 30, 2026") | Yes, its text quoted on ar-orx3dsav (csrc.nist.gov refuses this session). §1.1 |
| NSA's "CNSA Suite 2.0 and Quantum Computing FAQ", Ver. 2.2, October 2026 (U/OO/6072712-26, PP-26-3194) | Yes, its text quoted on ar-orx3dsav from the maintainer's copy. §1.2 |
| NIST SP 800-186 (February 2023) | Its Tables 1 and 2, quoted on ar-orx3dsav. §1.1 |
| NIST IR 8547, SP 800-131A | Not read: the timelines page says "The statuses and dates on this page supersede the transition guidelines in SP 800-131A and NIST IR 8547" |

### 1.1 NIST's timelines: the dates that bind Aries

The statement defers to "NIST's revised cryptographic algorithm
guidelines". NIST's timelines page gives four milestones:

> Now: elliptic-curve cryptography on curves smaller than 384 bits, including P-256 and Ed25519, is deprecated. NIST recommends migrating off these curves now. Finite-field Diffie-Hellman and MQV with FIPS 186-type parameters are disallowed.
> After December 31, 2027: those elliptic curves are disallowed. The only exception is legacy use: verifying signatures and recomputing keys for information that is already protected.
> After December 31, 2028: other quantum-vulnerable public-key algorithms, such as RSA and elliptic-curve cryptography on P-384 and larger curves, are deprecated.
> After December 31, 2032: quantum-vulnerable public-key algorithms are planned to be generally disallowed.

And, from its tables, as quoted on the issue:

| Algorithm | Status |
|---|---|
| ECDSA on P-224/P-256; EdDSA on Ed25519 | Signing deprecated through 2027, disallowed from 2028. Verifying is legacy use, for signatures made while acceptable or deprecated; after that, one component of a dual signature "as long as at least one other component algorithm is approved for signature generation" |
| ECDH/ECMQV on P-224/P-256 | New key establishment deprecated, disallowed from 2028. "After initiation is disallowed, the scheme can still be one input to an approved composite (hybrid) key-establishment technique, such as one that combines it with ML-KEM, as long as another input comes from an approved key-establishment scheme." |
| ECDSA, ECDH on P-384/P-521 | Acceptable through 2028, deprecated from 2029, disallowed from 2033 |
| RSA ≥ 2048, signatures and key establishment | Acceptable through 2028, then deprecated, disallowed from 2033 |
| ML-KEM (FIPS 203) | Acceptable for all uses; ML-KEM-768 the recommended default |
| ML-DSA (FIPS 204) | Acceptable; ML-DSA-65 the recommended default; TLS signature schemes 0x0904 to 0x0906 and JOSE identifiers ML-DSA-44/65/87 listed |
| SLH-DSA (FIPS 205), LMS and XMSS | Listed (their rows not quoted here) |
| SHA-224 and other 112-bit hashes | Deprecated, then disallowed for new protection |
| AES, all key lengths | Acceptable |

**X25519** is not in the timelines' rows. NIST SP 800-186 (February
2023) places Curve25519 at 128-bit security, beside P-256 (Table 1:
"128 | P-256, W-25519, Curve25519, Edwards25519, K-283, B-283"), and
does not list it for EC key establishment: Table 2, "Allowed Usage of
the Specified Curves", gives "P-224 P-256 P-384 P-521 | ECDSA, EC key
establishment (see [SP_800-56A])" and "Edwards25519 Edwards448 |
EdDSA", and of "Curve25519, W-25519 / Curve448, E448, W-448":
"Alternative representations included for implementation flexibility.
Not to be used for ECDSA or EdDSA directly." So X25519 alone is a
curve "smaller than 384 bits" in the timelines' words, and this plan
treats it as no better than P-256: no new key establishment with it
alone after 31 December 2027. `X25519MLKEM768` and `SecP256r1MLKEM768`
rest on the timelines' hybrid note, with ML-KEM-768 as the approved
input. The statement names Ed25519 but not X25519.

**NIST's deadline is 31 December 2027**; the maintainer set Aries's
nine months earlier, at 31 March 2027 (§5). After NIST's, nothing
Aries makes may sign with Ed25519 or P-256, nor establish a key with
X25519 or P-256 alone. P-384 and RSA buy time to the end of 2028
(deprecated after it) and 2032 (disallowed after it), and are interim
choices only.

### 1.2 CNSA 2.0: the stricter reference

CNSA 2.0 binds national security systems, which Aries is not; this
plan uses it as the stricter option an operator can choose (§5.0). The
FAQ's algorithms: AES-256; ML-KEM-1024 for key establishment; ML-DSA-87
"in any use case, including signing firmware and software"; SHA-384 or
SHA-512; LMS and XMSS (SP 800-208) for signing firmware and software,
"LMS SHA-256/192 is recommended", without the multi-tree HSS and
XMSS^MT. Its dates:

> Starting on January 1, 2027, NSA expects new deployments to be compliant with CNSA 2.0, unless otherwise explicitly noted in profiles.
> By December 31, 2030, all NSS equipment and services that cannot support CNSA 2.0 must be phased out unless otherwise granted an exception.
> By December 31, 2031, CNSA 2.0 algorithms are mandated for use, unless otherwise noted, to achieve full QR for NSS.

Of EO 14412: "The EO requires that directed FCEB systems use
post-quantum confidentiality (i.e., key establishment) by the end of
2030 and full QR (i.e., including digital signatures for
authentication) by the end of 2031." Of hybrids: "NSA has confidence
in CNSA 2.0 algorithms and will not require NSS developers to use
hybrid certified products for security purposes. However, product
availability and interoperability requirements may lead to adopting
hybrid solutions in specific cases." And: "All appropriate system
components should be configured to prefer CNSA 2.0 algorithms. As
products mature, those components should be configured to accept only
CNSA 2.0 algorithms." This plan takes that shape for every stage:
prefer the stronger algorithm by default first, then a setting that
accepts only it, then that setting as the default.

### 1.3 The parameters differ by source

| | Key establishment | Signatures | Hash |
|---|---|---|---|
| NIST's recommended defaults | ML-KEM-768 | ML-DSA-65 | not quoted |
| CNSA 2.0 | ML-KEM-1024 | ML-DSA-87; LMS/XMSS for software | SHA-384/512 |
| Go 1.27.5's TLS default | `X25519MLKEM768` first; `SecP384r1MLKEM1024` offered | ML-DSA-44/65/87 advertised | — |

Which Aries defaults to is decision PQ-0, decided 31 December 2026
(§5.0, §6).

## 2. What it asks of Aries

Read against §3's inventory:

| The statement's item | In Aries |
|---|---|
| DSA | **Not accepted by Aries.** No Aries package imports `crypto/dsa` (x/crypto/ssh itself does); `x/crypto/ssh` v0.61.0 marks `ssh-dss` "no longer supported" (`ssh/keys.go:41-44`) and its parser has no case for it (`ssh/keys.go:80-110`), so neither the control store, the keys file, the key proof nor the SSH client can read a DSA key. sshd itself, which also reads the hand-maintained `authorized_keys`, is the operator's: Ubuntu 24.04's OpenSSH 9.6p1 still lists `ssh-dss` in `ssh -Q key` but leaves it out of its default `pubkeyacceptedalgorithms` (`ssh -G`, run in this session) |
| Deprecated DH groups | **Offered by the SSH client, never chosen against a current server.** The client sets no `KeyExchanges`, so it offers `x/crypto/ssh`'s defaults, which end with `diffie-hellman-group14-sha256` and `diffie-hellman-group14-sha1`, finite-field groups (`ssh/common.go:98-106`, `ssh/kex.go:430-444`). These are not the IKE groups 22 to 24 the statement names; they are offered after `mlkem768x25519-sha256` and three elliptic-curve exchanges, so a server reaches them only if it offers nothing better. A downgrade to them is prevented by SSH's signed exchange hash, not by Aries. TLS offers no finite-field group in Go 1.27.5 (`crypto/tls/defaults.go:27-50`) |
| Pairings | **None.** No pairing-friendly curve is linked |
| Curves other than P-384/P-521 | **Throughout**: X25519 in every key exchange (alone or in a hybrid), Ed25519 SSH host and user keys, Ed25519 release signatures, P-256 in DPoP, the key proof (for P-256 keys), OIDC's ES256, ACME's account and certificate keys. §3 lists each |

So the "immediately" items reduce to one: stop the SSH client offering
finite-field groups (stage P0). NIST's page also disallows now
"Finite-field Diffie-Hellman and MQV with FIPS 186-type parameters";
x/crypto's group 14 is the Oakley group of its `oakleyGroup14`
constant (`ssh/kex.go:430`), and whether that counts as FIPS 186-type
is not settled here. P0 drops it either way.

The "quickly" items are most of the inventory, and NIST's page puts a
date on them: by 31 December 2027, nothing Aries makes may sign with
Ed25519 or P-256 or establish a key with them alone (§1.1). That is
stages P1 to P4, which the maintainer's schedule finishes by 31 March
2027 (§5).

## 3. The inventory

**Threat.** *Now* means a quantum attacker who records traffic today
can read it later (harvest now, decrypt later): key exchange and
anything a key exchange protects. *Later* means the attacker must break
the key while it is still trusted: signatures and authentication. A
hybrid exchange (classical and ML-KEM) is *now: safe* if ML-KEM holds.
**Listed** says whether the statement (§1) names the algorithm.

**Who chooses** is who decides the algorithm on the wire: Aries's code,
a library's default that Aries leaves alone, a setting the operator
writes, or a peer Aries does not build.

### 3.1 SSH

SSH is off by default (`transports:`, decision 86); where an operator
turns it on, the server end is the system's OpenSSH `sshd`, which runs
`ariesd stdio` as a forced command. Aries writes only what sshd reads
as keys (`internal/server/keys.go`) and, with the installer, a drop-in
(`install-server.sh:750-764`), which sets no algorithm.

| What | Where | Algorithm | Who chooses | Threat | Listed |
|---|---|---|---|---|---|
| Client key exchange | `internal/client/conn.go:168-174` (`keyExchanges`), set at `conn.go:248` | As built by P0: `mlkem768x25519-sha256`, `curve25519-sha256`, `ecdh-sha2-nistp384`, `-nistp521`, `-nistp256`, no finite-field group; before P0, x/crypto's default, with `diffie-hellman-group14-sha256` and `diffie-hellman-group14-sha1` last (`ssh/common.go:98-106`) | Aries's list; the server's sshd picks from it | Now, unless the hybrid is negotiated | X25519, P-256, DH groups |
| Server key exchange | the operator's sshd | sshd's `KexAlgorithms`. **Ubuntu 24.04 LTS, which the installer supports, ships OpenSSH 9.6p1** (Launchpad, noble, `1:9.6p1-3ubuntu13.21`); its `ssh -Q kex`, run in this session on 24.04.5, lists no `mlkem768x25519-sha256`, and its only post-quantum exchange is `sntrup761x25519-sha512@openssh.com`, which x/crypto v0.61.0 does not implement. Against a 24.04 sshd, Aries's client therefore negotiates `curve25519-sha256`, classical. Ubuntu 26.04's OpenSSH 10.2 offers `mlkem768x25519-sha256` first by default (from its source's `myproposal.h`, P0) | Operator; the installer adds `^mlkem768x25519-sha256` only where `sshd -T` lacks it and sshd takes it (P1, as built) | **Now**, on every 24.04 server with SSH on | X25519 |
| Host key accepted by the client | `internal/client/conn.go:220` | `ssh-ed25519` only, pinned by SHA-256 fingerprint (`server.host_keys`, `conn.go:221-233`) | Aries | Later (an impersonated server) | Ed25519 |
| Host key the installer requires | `install-server.sh:864-865`, fingerprint read at `:1699` | sshd's Ed25519 host key | Aries's installer | Later | Ed25519 |
| User keys the client offers | `internal/client/conn.go:1097`, `:1221`, `:1287` (`ssh.ParsePrivateKey`), and ssh-agent's | Whatever the person has: RSA, ECDSA, Ed25519, and their security-key forms; the docs' examples are Ed25519 (`internal/server/errors.go:165`) | Person | Later (impersonation) | Ed25519, P-256 |
| User keys the server stores | `internal/store/control_keys.go:146-165`, `internal/cli/admin_key.go:93`, `cmd/ariesd/control.go:127` | Any type `ssh.ParseAuthorizedKey` reads, certificates refused; no type or size floor of Aries's own | Admin, by the key they add | Later | Ed25519, P-256 |
| Keys file sshd reads | `internal/server/keys.go:263` | The stored keys, written out as `authorized_keys` lines | Aries, from the store | Later | as above |
| Hand-maintained `authorized_keys` | `internal/server/keys.go:438` (read only) | Whatever the operator wrote; sshd reads it directly as well (`install-server.sh:759`) | Operator | Later | as above |
| What sshd accepts at login | sshd's `PubkeyAcceptedAlgorithms` | On Ubuntu 24.04's OpenSSH 9.6p1, by `ssh -G`'s client default (sshd's was not run here): Ed25519, ECDSA P-256/384/521, the two security-key types `sk-ssh-ed25519@openssh.com` and `sk-ecdsa-sha2-nistp256@openssh.com`, RSA-SHA2, and their certificates; no ML-DSA | Operator | Later | Ed25519, P-256 |
| In-process SSH server | `internal/e2e` only | Tests | — | None in production | — |
| Ciphers and MACs | x/crypto defaults (`ssh/common.go:116-159`) | AES-GCM, ChaCha20-Poly1305, AES-CTR; HMAC-SHA-2, HMAC-SHA-1 and `hmac-sha1-96` offered | Library default | Not named by the statement; symmetric | No |

### 3.2 TLS

No `tls.Config` in the module sets `CurvePreferences` or
`CipherSuites`, so every TLS connection Aries makes or accepts uses Go
1.27.5's defaults: the hybrids `X25519MLKEM768`, `SecP256r1MLKEM768`
and `SecP384r1MLKEM1024`, then P-384, P-521, X25519 and P-256
(`crypto/tls/defaults.go:27-50`; the documentation at
`crypto/tls/common.go:807-828`). The hybrids exist only in TLS 1.3
(`common.go:161-168`). A TLS 1.3 client's first key shares are
`X25519MLKEM768` and P-384 (`common.go:824-826`). `GODEBUG=tlsmlkem=0`
or `tlssecpmlkem=0` turns the hybrids off, and `tlskex=no256ecc` or
`tlskex=pq` restricts what any `Config` may negotiate, set when the
process starts (`crypto/tls/policy.go:19-66`;
`internal/godebugs/table.go:65-69` has `tlskex` immutable). Aries sets
none of them, and `go.mod` has no `godebug` line.

| What | Where | Algorithm | Who chooses | Threat | Listed |
|---|---|---|---|---|---|
| HTTPS listener | `internal/server/tls.go:39-69`; `https: tls: min_version` (`internal/server/settings.go:328-331`, `:440-445`) | TLS 1.2 or 1.3 (default 1.2); Go's default groups; a client that offers no hybrid gets P-384, P-521, X25519 or P-256 | Go default; operator for the floor | Now for a client without the hybrid (any TLS 1.2 client) | X25519, P-256 |
| Listener certificate, files mode | `tls.go:46-52`, `:162` | Whatever the operator's CA issued | Operator, CA | Later (impersonation) | P-256 or Ed25519 if so issued |
| Listener certificate, ACME | `tls.go:53-64`; `x/crypto/acme/autocert/autocert.go:636-638`, `:940` | ECDSA P-256 certificate key, RSA 2048 for a client without ECDSA, not configurable; ACME account key P-256 by default, configurable through `Manager.Client.Key` (`autocert.go:146`, `:987-989`), which Aries does not set | Library for the certificate key; Aries could choose the account key | Later | P-256 |
| ACME's challenge | `autocert.go:227-236`; `tls.go:58-62` wires no HTTP-01 handler | tls-alpn-01 alone: the CA's validator connects to the listener over TLS with ALPN `acme-tls/1` | The CA's validator, whose TLS is **not checked here** | — | — |
| Behind a proxy | `tls.go:65-66` | The proxy's | Operator | Now, by the proxy's settings | depends |
| `aries` to the server | `internal/client/https.go:181`, `internal/wsconn/wsconn.go:237` | TLS 1.2 at least; Go's default groups; `server.ca` or the system roots (`internal/client/transport.go:100`) | Go default | Now if the server does not offer a hybrid | X25519, P-256 |
| Through an HTTP proxy | `internal/httpproxy` | `CONNECT`, then the same TLS end to end | Go default | As above: the proxy sees ciphertext only | as above |
| `aries login`, workload sign-in | `internal/client/login.go:85`, `internal/client/workload.go:313` | As above | Go default | Now | as above |
| `aries doctor`'s `reach` | `internal/doctor/chain.go:385`, `:429` | As above | Go default | Now (it sends nothing secret) | as above |
| OIDC discovery and keys | `internal/oidc/verify.go:435-444` | As above, to the identity provider | Go default; the provider's server | Now, for the code exchange | as above |
| Event sink | `internal/eventbus/cesink/cesink.go:232` | As above, to the operator's endpoint | Go default | Now | as above |
| aries-relay's receiver | `internal/relay/run.go:240` | TLS 1.2 at least, the operator's certificate | Go default, operator | Now | as above |
| Sextant, aries-relay as clients | through `internal/client` | As `aries` | Go default | Now | as above |
| Release download | `internal/release/release.go:127-129`, `:192` | An `http.Client` with Go's default TLS, to GitHub's API or a static tree; the download is trusted by its signature alone (§3.4) | Go default | Now, but nothing secret is fetched | X25519, P-256 |
| OTLP exporters | `internal/telemetry` (e.g. `relay.go:156-158`) | The OpenTelemetry SDK's HTTP exporters, Go's default TLS to the operator's collector | Go default, operator | Now (telemetry carries no text, rule 2) | X25519, P-256 |
| Browsers in the sign-in flow | `internal/server/signin.go:99-103` | The person's browser against the listener; its hybrid support is **not checked here** | Browser | Now | X25519, P-256 |
| IAP tunnel | `gcloud` | Google's | Not Aries | Not Aries's | — |

### 3.3 Signed tokens and proofs

| What | Where | Algorithm | Who chooses | Threat | Listed |
|---|---|---|---|---|---|
| JWS verification | `internal/jose/jose.go` (`ecAlgs`, `Verify`, `PublicKey`); RSA floor 2048 | RS256, ES256, ES384 (P3 R1, below); each EC key only under its own curve's algorithm | Aries (the only three it reads) | Later | P-256 if ES256 (RSA not listed) |
| ID tokens of `login: providers` | `internal/oidc/verify.go` (`Verify`, which records `Claims.Alg`), `internal/oidc/provider.go` (`Identity.Alg`) | RS256, ES256 or ES384, as the provider signs; an ES256 one is logged as `signin.legacy_alg`, and from R2 refused unless `crypto: legacy_signing: allow` (`legacyToken`) | Identity provider | Later | P-256 if ES256 |
| Workload tokens (GitHub Actions, Google Cloud, Azure) | `internal/oidc/workload.go` | As the platform signs, within RS256, ES256 and ES384; ES256 logged and refused as above | Platform | Later | as above |
| DPoP proofs | `internal/dpop/dpop.go` (`NewKey`, `NewKeyFor`, `Proof`, `Check`); advertised as `dpop.Algs(legacy)`, ES384 alone from R2 and ES256 after it under allow, in `/.well-known/aries`'s `dpop_algs`, `internal/server/signin.go`'s metadata and `internal/server/https.go`'s `WWW-Authenticate` | ES384 with P-384 by an R1 `aries`; ES256 with P-256 by an older one or at an older server, logged as `signin.legacy_alg`, and from R2 refused by `dpop.Accepted` unless `crypto: legacy_signing: allow` | Aries, both ends | Later (a stolen token used with a forged proof) | P-256 while ES256 is accepted |
| DPoP key on disk | `internal/client/signin.go`, read by `dpop.ParseKey` | The P-384 private key (P-256 for a sign-in made before R1, or at an older server), 0600 in a 0700 directory | Aries | Later | P-256 for those |
| Key proof over HTTPS | `internal/keyproof/keyproof.go` (`Sign`, `SignV2`, `verify`); checked at `internal/server/https.go` | The SSH key's own signature (Ed25519, ECDSA, ML-DSA, RSA with SHA-256 or SHA-512; P-384, ML-DSA-65 and ML-DSA-87 held by `TestSignVerify` and `TestSignVerifyV2`) over a v2 transcript bound to the TLS exporter; a v1 proof, from protocol 8's aries, binds no TLS session and is accepted unless `https: refuse_key_proof_v1` is set | The person's key type | Later | Ed25519, P-256 |

**As built, 31 Dec 2026 (P3, R1, part A, PR 647).** The rows above
were surveyed at ES256 alone; they now say what PR 647 built: ES384 in
`internal/jose` and DPoP, P-384 DPoP keys chosen by `dpop_algs`, the
`signin.legacy_alg` event for every ES256 signature accepted (PQ-5),
and the key proof held to P-384 and ML-DSA by test, with no change to
its code. The line numbers the survey cited elsewhere in §3 are as of
its writing.
| Server's access tokens | `internal/server/signin.go:510-514`; `internal/store/control_signin.go:56-58`, `:86-101` | Opaque random tokens, kept as SHA-256; bound to the DPoP key's thumbprint | Aries | Not affected (no public key; a 256-bit hash) | No |
| PKCE | `internal/server/signin.go:382`, `:579`; `internal/client/login.go:174` | S256 | Aries | Not affected | No |

### 3.4 Releases (rule 3: read only)

| What | Where | Algorithm | Who chooses | Threat | Listed |
|---|---|---|---|---|---|
| Release signature | `internal/release/verify.go:27-62`, keys in `internal/release/keys.go`; signed by `internal/tools/releasekey` (`main.go:94`) in `.github/workflows/release.yml:256` | Ed25519 over `checksums.txt`; any one of the listed keys verifies | Maintainer | Later, and long-lived: a forged release signed by a broken key installs on every machine that trusts it. The statement's "keys underpinning trust infrastructure" | Ed25519 |
| Installer's check | `install.sh:210-234` | Ed25519 through `openssl pkeyutl`; a warning, not a failure, without OpenSSL 3 unless `--require-signature` | Maintainer; the machine's OpenSSL | Later | Ed25519 |
| Checksums | `internal/release/release.go:302`, `:339-349`; `install.sh:149-154` | SHA-256 | Maintainer | Not affected | No |
| Build provenance | `release.yml:130`, `:307` | GitHub's attestations | GitHub | Not Aries's | — |

### 3.5 Databases, buses and what is stored

| What | Where | Algorithm | Who chooses | Threat | Listed |
|---|---|---|---|---|---|
| ariesd to Postgres | `internal/store/dsn.go:22` (the DSN's TLS settings are pgx's); pgx's TLS at `pgconn/config.go:945` sets no curves | Unix socket by the installer's default (`install-server.sh:832-834`), no network; over TCP, Go's default TLS groups against the server's OpenSSL, whose support of hybrids is **not checked here**; SCRAM-SHA-256 (`pgconn/auth_scram.go`) | Operator (`sslmode`), Go default, Postgres | Now over TCP: a DSN without `sslmode` gets pgx's default `prefer` (`pgconn/config.go:938-940`, matching libpq), which falls back to no TLS at all if the server offers none, and otherwise a classical group unless a hybrid is negotiated. The database's contents are the long-lived data | X25519, P-256 |
| `pg_dump` in `ariesd upgrade` and `ariesd export` | `internal/store/upgrade.go:10-12`, `:168-172` (`DumpTarget`) | libpq and its OpenSSL, under the DSN's `sslmode` (libpq's default is also `prefer`); OpenSSL's hybrid support is **not checked here** | Operator, the machine's libpq | Now over TCP: a full dump crosses the network | X25519, P-256 |
| NATS (aries-relay) | Not on `main`: the adapter (E5, ar-e3ewjeam) is awaiting landing (2 January 2027: E5 shipped in v0.13.0; its survey is pending) | — | — | To survey when it lands (P1's items) | — |
| Secrets on disk | `internal/credential`, cesink's header file, the outbox and cache | Plain 0600 files, or the OS's keychain; no public-key cryptography | Aries | Not affected | No |
| Hashes in the store | `internal/store/fence.go:41` (lock id), `internal/store/acceptance.go:214`, `internal/store/store.go:798` (digests of text) | SHA-256, not for secrecy | Aries | Not affected | No |
| Identifiers | `internal/store/id.go`, `internal/client/session.go:187` | `crypto/rand` | Aries | Not affected | No |
| Sign-in directory name | `internal/client/signin.go:71` | SHA-256 of the server's URL | Aries | Not affected | No |

## 4. What the dependencies offer

At the pinned versions, read from their source:

| Library | Offers | Where |
|---|---|---|
| Go 1.27.5 `crypto/mlkem` | ML-KEM-768 and -1024 | `src/crypto/mlkem` |
| Go 1.27.5 `crypto/mldsa` | ML-DSA-44, -65, -87, absent under FIPS 140-3 module v1.0.0 | `src/crypto/mldsa`, `mldsa_fips140v1.0.go` |
| Go 1.27.5 `crypto/tls` | Hybrid groups on by default (above); pure `MLKEM1024` implemented but off by default (`defaults.go:27-38`, `:47-49`); ML-DSA signature schemes, advertised first (`defaults.go:56-60`, `common.go:433-435`); `tlskex` and `tlsauth` policies (`policy.go:19-42`) | as cited |
| Go 1.27.5 `crypto/x509` | ML-DSA public keys in certificates | `src/crypto/x509/x509.go:31`, `:120-121` |
| x/crypto v0.61.0 `ssh` | `mlkem768x25519-sha256` (`common.go:61-62`, `kex.go:409`); ML-DSA user and host keys `ssh-mldsa-44`, `-65`, `-87` and the composite `ssh-mldsa44-ed25519`, built with Go 1.27 and not under FIPS 140-3 v1.0.0 (`keys.go:52-60`, `mldsa.go:5`, `:22-35`), with Go-vendor certificate names (`certs.go:38-47`); no `sntrup761x25519-sha512`; no DSA | as cited |
| x/crypto v0.61.0 `acme/autocert` | P-256 and RSA 2048 keys only, chosen by the library (`autocert.go:636-638`, `:940`) | as cited |
| pgx v5.13.0 | Go's TLS defaults; SCRAM-SHA-256 and -PLUS | `pgconn/config.go:945`, `pgconn/auth_scram.go:39-40` |

What no pinned library offers: an ML-DSA JWS in `internal/jose`
(Aries's own code, standard library only, so this is work, not a
dependency; ES384 is built, §3.3); a P-384 or ML-DSA certificate from `autocert`; an
ML-DSA SSH private key in OpenSSH's format; an ML-KEM-1024 SSH key
exchange; an ML-DSA
`checksums.txt` signature (Go has the primitive; the tool and the
installer's OpenSSL do not use it). What the peers support is **not
checked here**, except Ubuntu 24.04's OpenSSH (below and §3.1):
Ubuntu 26.04's and other systems' OpenSSH with `mlkem768x25519-sha256` and ML-DSA keys,
ssh-agent's ML-DSA keys, Postgres's OpenSSL hybrids, identity providers'
and platforms' signing algorithms, public CAs' ML-DSA or P-384
issuance, and OpenSSL's ML-DSA in `pkeyutl`. Each stage that depends on
one says how it is checked.

**ML-DSA SSH private keys.** x/crypto reads and verifies ML-DSA
public keys, but `ssh.MarshalPrivateKey` refuses ML-DSA private keys,
"since no OpenSSH format is defined" (`ssh/keys.go:368-372`), and
`ssh.ParseRawPrivateKey` (`:1214`) reads one only as PKCS#8. So Aries
can verify an ML-DSA user key but cannot make one in the OpenSSH
format, and a person can only hold one that Aries reads as a PKCS#8
PEM file named by `ARIES_KEY_FILE` or `key:` (Go's `crypto/x509`
marshals ML-DSA in PKCS#8, `x509.go:120-121`). Ubuntu 24.04's OpenSSH
9.6p1 lists no ML-DSA key type in `ssh -Q key` (run in this session),
so neither `ssh-keygen` nor ssh-agent there makes or holds one.

**ML-DSA JWS sizes.** NIST's page lists JOSE identifiers ML-DSA-44,
-65 and -87 (§1.1), so a name exists; `internal/jose` does not
implement it. An ML-DSA-65 public key is 1,952 bytes and a signature
3,309 bytes (Go's `crypto/internal/fips140/mldsa/mldsa.go:46-52`), so
a DPoP proof carrying its JWK and signature in base64url is about
7 KiB, and about 10 KiB with ML-DSA-87: over `dpop.MaxProof`, 4 KiB
(`internal/dpop/dpop.go:46`), under `jose.MaxToken`, 16 KiB
(`internal/jose/jose.go:37`).

No new dependency is needed by any stage (rule 4); nothing is proposed
for adding.

## 5. The plan

Ordered by the statement's speeds and priorities: the most vulnerable
first, then exposure (internet-facing HTTPS before SSH, which is off by
default, before the database on a socket), then trust and
authentication keys (the release key first), long-term confidentiality
(the traffic that carries issues, memories and tokens), and time to
transition (what Aries's two ends decide alone before what needs a
peer). Each stage is one issue under the epic (§5.6).

**The deadline is 31 March 2027, decided by the maintainer on 31
December 2026** ("Schedule is right. Yes, 31 March 2027 is our
deadline.", ar-orx3dsav). Offered a schedule ending 30 September 2027,
he chose the option whose text read "Everything by 31 Mar 2027 or
sooner; operators get one release's notice." That leaves nine months
before NIST's 31 December 2027 (§1.1). The schedule of record, from
the issue, needs three releases by 31 March 2027: R1, the next; R2,
the one after; and R3, the release that removes the opt-outs, which
is the last column and must ship by that date:

| Stage | R1, the next release | R2, the release after | R3, by 31 March 2027 |
|---|---|---|---|
| P0 | The SSH client drops finite-field Diffie-Hellman | | |
| P1 | Go's hybrid TLS held by test; the negotiated group reported | | |
| P2 | `key_exchange: hybrid\|any` and TLS 1.3 added, announced, and classical handshakes warned | Hybrid-only and TLS 1.3 the default; `any` an opt-out that warns | `any` removed |
| P3 | P-384 (ES384 for DPoP) and ML-DSA accepted for the key proof, SSH host and user keys, and the refusal announced | Ed25519 and P-256 signing refused by default, with a setting that allows it | The allow setting removed |
| P4 | Releases dual-signed Ed25519 and ML-DSA-87 (rule 3: the maintainer makes the key and signs) | | `aries upgrade` requires the ML-DSA signature; releases after 31 March 2027 are signed ML-DSA-87 alone |

After 31 March 2027, Ed25519 and P-256 signing, X25519 alone and
classical-only key exchange are refused, SSH included; legacy
verification is kept only for old release signatures, which stay
verify-only. **One dated exception**, decided after the review:
security keys (`sk-ssh-ed25519`, `sk-ecdsa-sha2-nistp256`) keep working
with a warning until 31 December 2027, NIST's outer limit (PQ-10).
The maintainer's decisions after the review of PR 644 are recorded in
ar-orx3dsav's comment kxwo6iz5mszvolnj (31 December 2026). Where the pinned Go toolchain,
x/crypto or a peer cannot do what a stage needs by its date, the
stage's issue says what is missing and returns it to the maintainer
as a decision, rather than letting the date slip (§5.7). The CSA (§1)
is not yet read; a follow-up checks this schedule against it.

Every stage takes the shape CNSA 2.0's FAQ gives (§1.2): first prefer
the stronger algorithm by default, then a setting that accepts only it,
then that setting as the default. P2 and P3 both have that shape
across R1 to R3: for P2 the maintainer chose "Announce R1, flip R2"
(PQ-11, decided): R1 adds the settings and warns, R2 makes them the
default, R3 removes the opt-out.

### 5.0 The parameters: one default and a CNSA 2.0 profile

Where Aries chooses a post-quantum algorithm, it uses one set by
default, and a setting, `crypto: profile:` in the server's settings and
in `.aries.yaml`, narrows to CNSA 2.0's for an operator who must meet
it. **Decided (PQ-0), 31 December 2026:** the maintainer chose "NIST,
CNSA release key", option 3 below: NIST's defaults on the wire
(`X25519MLKEM768`, ML-DSA-65 wherever Aries chooses, classical P-384
as the interim), a `profile: cnsa2` setting for CNSA 2.0 (ML-KEM-1024,
ML-DSA-87, P-384 with SHA-384), and ML-DSA-87 for the release signing
key alone. Under the profile, ML-KEM-1024 is the hybrid
`SecP384r1MLKEM1024`, with pure `MLKEM1024` allowed (PQ-1), and SSH
warns (PQ-0b), both decided in comment 5oegen3jov6dveox. The options
he chose from:

| | Option 1: NIST's defaults | Option 2: CNSA 2.0's | Option 3: NIST's, with the release key at CNSA's |
|---|---|---|---|
| TLS key exchange | `X25519MLKEM768` first (Go's default), `SecP256r1MLKEM768`, `SecP384r1MLKEM1024` | `SecP384r1MLKEM1024`, or pure `MLKEM1024` (implemented, off by Go's default, `defaults.go:27-38`) | as option 1 |
| SSH key exchange | `mlkem768x25519-sha256` (x/crypto has no other hybrid) | the same: x/crypto v0.61.0 offers no ML-KEM-1024 exchange | as option 1 |
| Signatures Aries makes (DPoP, SSH keys it suggests) | ML-DSA-65; P-384 as the interim | ML-DSA-87; P-384 as the interim | as option 1 |
| Release signature | ML-DSA-65 | ML-DSA-87 (or LMS, which the FAQ allows for software) | ML-DSA-87 |
| `profile: cnsa2` narrows to | ML-KEM-1024, ML-DSA-87, P-384, SHA-384 where Aries chooses a hash for a signature | (the default) | as option 1 |
| Cost | Go's default handshake; widest peer support | larger key shares and signatures; a peer offering only `X25519MLKEM768` falls back to classical or is refused | as option 1 for the wire |

SSH cannot meet CNSA 2.0's ML-KEM-1024 with the pinned x/crypto under
any option. Decided (PQ-0b): under the profile, `ariesd` warns at
start and in `aries admin status` while `transports:` has SSH.

### 5.1 P0: stop offering finite-field Diffie-Hellman (immediately)

The statement's "immediately" item. The SSH client sets
`KeyExchanges` to the elliptic and hybrid exchanges only:
`mlkem768x25519-sha256`, `curve25519-sha256`, `ecdh-sha2-nistp384`,
`ecdh-sha2-nistp521`, `ecdh-sha2-nistp256`, dropping both group14
exchanges. A test holds the list, and that no `Insecure*` exchange is
in it.

- **Breaks:** an sshd that offers only finite-field groups. Ubuntu
  24.04's OpenSSH 9.6p1 offers `curve25519-sha256` and the three ECDH
  exchanges by default (`ssh -G`, run in this session), so it is not
  broken; Ubuntu 26.04's is **not checked here**, and the P0 issue
  checks it with `ssh -Q kex` before it merges. A server refused is
  told so with a `proto.Error` whose fix names sshd's `KexAlgorithms`.
- **Protocol:** none (SSH's own negotiation). **Store:** none.
- **Dependencies:** none.
- **Operator:** nothing. The release notes say the client no longer
  offers the groups.
- **Target (decided):** R1, the next release.

**As built (P0, 31 December 2026).** `keyExchanges` in
`internal/client/conn.go` is the list above, held by
`TestKeyExchanges`. A server that offers none of it is refused by
`kexRefusedBy` (`kexRefused` before P2), a setup error, never `Unreachable`, so nothing is queued
for it; its fix asks for `KexAlgorithms +curve25519-sha256`, and
`mlkem768x25519-sha256` where `ssh -Q kex` lists it, since adding the
hybrid to an sshd before 9.9 fails `sshd -t`. Ubuntu 24.04 was checked
with `ssh -Q kex` and 26.04 from its source (`myproposal.h`), not run:
neither is refused. The MACs are unchanged.

### 5.2 P1: hybrid key exchange wherever traffic can be recorded

The traffic is the long-lived data: everything a connection carries can
be recorded today. Most of it already negotiates a hybrid by Go's
default; P1 makes that a fact Aries checks and reports, not an accident.

1. **Hold the defaults.** A test fails if any `tls.Config` in the
   module sets `CurvePreferences` without the hybrids, or `go.mod` gains
   a `godebug` that turns them off, and an end-to-end test over HTTPS
   checks the negotiated group is `X25519MLKEM768`.
2. **Report it.** The listener counts handshakes by group: a new
   attribute value set on an existing request instrument or a new
   instrument (rule 2: fixed values, recorded in `names.golden`).
   `aries doctor`'s `reach` step says which group it negotiated, and
   warns when it is not a hybrid. `aries admin status` shows the
   share of classical handshakes, so an operator sees who would break
   at P2.
3. **SSH.** The installer's drop-in and docs/server.md add, where the
   machine's `ssh -Q kex` lists it, `KexAlgorithms
   mlkem768x25519-sha256,curve25519-sha256`, and the guide's checks
   say how to confirm with `sshd -T`. On Ubuntu 24.04 (OpenSSH 9.6p1)
   it is not listed, so the installer writes nothing there and says the
   exchange will be classical, warned until 31 March 2027 and then
   refused (PQ-4, decided). The client says, in `aries doctor`, which
   exchange it negotiated, and warns on a classical one.
4. **Postgres over TCP.** `ariesd` warns at start, and `aries doctor`
   on the server reports, a DSN that reaches Postgres over TCP without
   `sslmode=verify-full`: pgx's default, `prefer`, can mean no TLS at
   all (§3.5). From R3 it is refused (PQ-12, decided). docs/server.md's managed-services section says what to
   check, including that the server's OpenSSL negotiates a hybrid with
   a Go 1.27 client, and that `ariesd upgrade` and `ariesd export` run
   `pg_dump` over the same DSN with libpq's TLS; `ariesd status`
   reports the group of its pool's connections where pgx exposes the
   connection state (to check).
5. **aries-relay and NATS.** Once E5 lands, its connection is surveyed
   as §3 does, and its TLS held to Go's defaults the same way.

- **Breaks:** nothing; it adds checks and reports.
- **Protocol:** none. **Store:** none.
- **Dependencies:** none.
- **Operator:** read the report; update OpenSSH where `ssh -Q kex`
  lacks the hybrid; check managed Postgres.
- **Target (decided):** R1, with P0.
- **Maintainer's decisions:** PQ-12, decided: a TCP DSN without
  `verify-full` warns in R1 and is refused in R3.

**As built (P1, 31 December 2026).**
`scripts/pqc_test.go` holds the module's code (tests left out, which
may set classical curves to check the counts), its `go.mod` files and
`//go:debug` lines, and also the modules that make TLS connections of
their own, pgx, x/crypto (autocert) and nats.go, none of which sets
`CurvePreferences`; that covers item 5's TLS, which goes through
nats.go's own `tls.Config`. The listener counts in
`aries.https.tls_handshakes` (attribute `group`, a new instrument),
from a `VerifyConnection` on a clone of the listener's `tls.Config`,
so a resumed handshake counts and a proxy's mode counts nothing.
`aries doctor` names TLS's group in `reach` and SSH's exchange in
`access`, which is where the SSH handshake happens, each a warning
when classical. Item 3, as the maintainer decided on 31 December 2026
after review: in SSH the client's order decides (RFC 4253 §7.1) and
OpenSSH 9.9 and later offers the hybrid by default, so a list of
Aries's would only take away other clients' exchanges (`sntrup761` for
OpenSSH 8.5 to 9.8, the NIST curves for FIPS clients, DH-GEX). The
installer therefore writes nothing where `sshd -T` lists
`mlkem768x25519-sha256`; where it does not and
`sshd -t -o 'KexAlgorithms=^mlkem768x25519-sha256'` passes, it writes
`KexAlgorithms ^mlkem768x25519-sha256`, which prepends the hybrid and
keeps the rest, to `/etc/ssh/sshd_config.d/00-aries-kex.conf`, a file of
its own so that `00-aries.conf` is unchanged on servers set up before;
otherwise, as on 24.04, it warns that the exchange is classical (PQ-4).
`sshd -T` and `sshd -t` ask sshd itself, not the client `ssh -Q kex`
lists. The DSN warning reads the host and sslmode as pgx does, from the
DSN or else `PGHOST` and `PGSSLMODE`, warns of a service of
`pg_service.conf` (in the DSN or `PGSERVICE`), which may name its own
host, and exempts loopback, and "`aries doctor` on the server" is the status
report instead: `aries admin status` and `ariesd status` say how the
pool reaches Postgres (`unix`, `tcp` or `tls`) and, over TLS, its
group, which pgx exposes through the connection.

### 5.3 P2: refuse classical-only key exchange, by a setting with a dated default

What P1 reports, P2 refuses.

1. **HTTPS listener.** A setting, `https: tls: key_exchange:` with
   `hybrid` (refuse a client that offers no hybrid group, by
   `CurvePreferences` set to the three hybrids) or `any`; it implies
   TLS 1.3, since the hybrids exist only there. R1 adds it with `any`
   the default, announces the change and warns at start and in `aries
   admin status` while classical handshakes are seen; R2 makes
   `hybrid` and `min_version: "1.3"` the default, with `any` the
   opt-out that warns; R3, by 31 March 2027, removes `any` (PQ-11,
   decided: "Announce R1, flip R2"). Two kinds of peer
   that are not Aries's clients meet the listener: the ACME CA's
   tls-alpn-01 validator, ACME mode's only challenge (§3.2), and the
   person's browser in the sign-in flow. Neither's hybrid support is
   checked here. Decided (PQ-3): a `GetConfigForClient` that keeps Go's
   default groups and TLS 1.2 for a ClientHello whose ALPN is
   `acme-tls/1`, which carries no Aries data, so that issuance and
   renewal do not fail; browsers are held to the setting like any
   client, and the release notes say so. In proxy mode
   (`tls.go:65-66`) ariesd builds no TLS, so `key_exchange` is refused
   there as a setting that cannot apply, with a fix naming the proxy's
   own configuration.
2. **Clients.** `aries`, Sextant and aries-relay warn in R1, and from
   R2 refuse, a server that negotiates no hybrid, with a fix that names
   the server's version and `key_exchange`; `server.key_exchange: any`
   in `.aries.yaml` is the escape, removed in R3 with the listener's.
3. **SSH client.** A hybrid-only client refuses every sshd on Ubuntu
   24.04, whose OpenSSH 9.6p1 has no `mlkem768x25519-sha256` and whose
   only post-quantum exchange, `sntrup761x25519-sha512`, x/crypto does
   not implement (§3.1). **Decided (PQ-4)**: "Warn until 31 Mar".
   Classical SSH key exchange to such a server is allowed with a
   warning until 31 March 2027, then refused; operators are told to
   use HTTPS, the default transport, or to upgrade sshd. So
   `KeyExchanges` keeps the elliptic exchanges after the hybrid in R1
   and R2, each connection that negotiates a classical one warns (in
   `aries doctor`, and once per session on stderr), and from R3 it is
   `mlkem768x25519-sha256` alone, with a refusal whose fix names HTTPS
   and the sshd upgrade.
4. **The other clients Aries runs** (OIDC, the event sink, the
   relay's receiver) follow a setting of their own each, on the same
   dates as the listener's, though the peers they talk to are not
   checked: an identity provider's or a collector's TLS is not the
   operator's to fix, which is why it is a gap (below). With
   `any`, Go falls back to a classical group, which is X25519 alone when
   the peer offers it (`defaults.go:42-49`; X25519 comes after P-384 and
   P-521 in Go's order, but a peer that offers only X25519 gets it).
   After 31 December 2027 that fallback is a new key established with a
   disallowed curve; under the decided schedule it is refused from 31
   March 2027, and until then the warning in `aries admin status` names
   the peer that would break. One switch covers every Go TLS client in
   the process, the OTLP exporters and the release download included:
   a `//go:debug tlskex=pq` in `ariesd`'s and `aries`'s main packages
   (`crypto/tls/policy.go:19-66`), which no `Config` can widen. It is
   set at build time and cannot be turned off by an operator's
   setting, so it would land in R3 with the opt-outs gone; optional,
   for the P2 issue to weigh.

- **Breaks:** any peer that cannot do TLS 1.3 with ML-KEM. Not old
  `aries` clients: every tag from v0.1.0 to v0.12.0 has `go 1.27` in
  `go.mod` (read in this session), so every released `aries` offers
  `X25519MLKEM768`, and `ProtoMin` is already 14
  (`internal/proto/version.go:98`), so the clients older than that are
  refused at the handshake anyway. It breaks: a proxy in front of
  ariesd that terminates TLS without the hybrids; the ACME validator,
  unless exempted as item 1 proposes; a browser without them in the
  sign-in flow; and, from R3, for the SSH client, **every Ubuntu 24.04
  sshd** (item 3).
- **Protocol:** none: TLS and SSH negotiate it, and the refusal comes
  before the hello. A client's refusal of an old server is a new
  error, with a `Fix` (rule 11).
- **Store:** none.
- **Dependencies:** none.
- **Release notes:** the setting, its default, the date it flips, and
  what an operator sees before then.
- **Operator:** update any TLS proxy before upgrading to R2; on Ubuntu
  24.04 with SSH on, move to HTTPS or to an OpenSSH that has
  `mlkem768x25519-sha256` before R3; `key_exchange: any` defers the
  TLS default from R2 until R3 removes it.
- **Target (decided):** the settings and the warnings in R1; `hybrid`
  and TLS 1.3 the default in R2; `any` removed and classical SSH
  refused in R3, by 31 March 2027 (PQ-4, PQ-11). The other clients'
  settings of item 4 follow the same dates.
- **Gaps for the maintainer (§5.7):** peers Aries cannot fix, whose
  hybrid support is not checked here: a managed Postgres's TLS, an
  identity provider's or a collector's endpoint, a TLS proxy in front
  of ariesd, browsers, the ACME validator; and Ubuntu 24.04's sshd,
  checked and lacking the hybrid (PQ-4, decided: warned, then refused
  after 31 March 2027). After 31 March 2027 a peer without a hybrid is
  refused, with no per-peer exception beyond the ACME validator's
  (PQ-3, decided); the hybrid is the end state, with `MLKEM1024`
  allowed under `profile: cnsa2` (PQ-1, decided).

**As built (P2's R1 part, 31 December 2026).** R1 alone; ar-7laljxw5
makes `hybrid` and TLS 1.3 the default (R2), and ar-zw4yjsuc removes
`any` and makes the SSH client hybrid-only (R3, by 31 March 2027).
`internal/pqtls` holds the policy every end shares: `key_exchange:`'s
`hybrid` or `any` (the default in R1; `hybrid` from R2, below), `crypto: profile:`'s `nist` or
`cnsa2`, the groups each enables, TLS 1.3 under `hybrid`, and the
recognition of a handshake refused for want of a shared group.
crypto/tls orders the groups itself, so a policy is a set: under
`any` with `cnsa2` the ML-KEM-1024 groups are enabled beside the
classical curves, not put first, and the 768 hybrids are off.

- The listener: `https: tls: key_exchange`, refused in mode `proxy`
  and beside `min_version: "1.2"` under `hybrid`; `any` warns at start
  (`tls.key_exchange_any`). The ACME exemption is a
  `GetConfigForClient` taken only by a ClientHello whose ALPN is
  `acme-tls/1` alone; net/http serves nothing on a connection of that
  protocol, which a test holds. `crypto: profile: cnsa2` with SSH on
  warns at start (`crypto.profile_ssh`) and in `aries admin status`,
  and in mode `proxy` warns at start (`crypto.profile_proxy`), the
  proxy's TLS being the proxy's. `aries admin status` ends the
  transports line, after P1's handshake counts, with the listener's
  `key_exchange`.
- The clients: `server.key_exchange` and `crypto: profile` in
  `.aries.yaml`, which Sextant's and aries-relay's `server:` blocks
  take as they are (their own `crypto:` is not read, so cnsa2 does not
  reach them). Under `any`, a classical TLS group or SSH exchange is
  warned of as the maintainer decided (option C, 31 December 2026):
  `aries doctor` and `prime`'s notices say it every time; an ordinary
  command says it on stderr once a day for each server, by
  `kex-warned.json` at the top of the data directory (a hash of where
  the config says the server is and when it was last shown, 0600, in a
  directory of the user's own, at most 32 servers, the one warned of
  longest ago going first); `aries mcp` says it once a session;
  `aries tui` and a hook print nothing of it on stderr; Sextant and the
  relay log it once a process for each project, with a fixed message
  and the transport and exchange as fields. `crypto: profile: cnsa2` over SSH is warned of
  the same way, as the server warns of it. Under `hybrid` it is
  refused, a setup error and never unreachable, so nothing is queued:
  the WebSocket, and `aries login`'s and a workload's sign-in requests
  alike. `pqtls.Refused` takes the peer's alert and the client's own
  refusal of a server that answers a TLS 1.3-only hello with TLS 1.2.
  The SSH client then offers `mlkem768x25519-sha256` alone, which R1
  makes an opt-in rather than the R3 default.
- The other clients: `login: key_exchange` (the sign-in and workload
  providers) and `events: key_exchange`. Under `any`, a classical
  group is logged once for each group (`tls.peer_classical`, naming
  the setting and the group, never the peer), a memory bounded by the
  groups crypto/tls has. Each is refused when it has nothing to apply
  to: no providers, or no `events: url`. The relay's
  `receiver.key_exchange`, which needs its TLS, is a server's: it
  warns at start under `any` (`relay.receiver.key_exchange_any`), and
  is held to `nist`, since relay.yaml has no `crypto:`.
- Not built: the `//go:debug tlskex=pq` switch, which would land in R3
  if at all; the release download, OTLP exporters and the workload
  token's request to a platform keep Go's defaults.
- For R1's release notes, superseded by R2's below where the two ship
  in one release (decided after R1 merged): the setting, `any` its default and warned;
  `hybrid` and TLS 1.3 the default in the next release, with `any` an
  opt-out; `any` removed, and classical SSH refused, in a release by
  31 March 2027; ACME's validator excepted; a TLS proxy before ariesd
  to be updated before the next release.

**As built (P2's R2 part, 31 December 2026, ar-7laljxw5).** R2 changes
defaults and wording, not machinery: `pqtls.Default` is `hybrid` with
`nist`, so every `key_exchange` left out is `hybrid`: the listener's
`https: tls:`, `login:`, `events:`, the relay's `receiver:` (with its
TLS), and `server.key_exchange` in `.aries.yaml`, which aries, Sextant
and aries-relay read. `any` stays as the opt-out, warned as R1 warns.
The maintainer's decisions on the plan (31 December 2026):

- The listener's `min_version` defaults to `"1.3"` under `hybrid`, and
  `"1.2"` beside it is refused with a fix that also names `any`. Under
  an explicit `any` with no `min_version` it stays `"1.2"`, so the
  opt-out restores R1. In mode `proxy` no default applies: ariesd builds
  no TLS there, `key_exchange` is still refused when set, and
  `min_version` keeps its R1 default.
- Over SSH, only a `server.key_exchange: hybrid` written in
  `.aries.yaml` narrows the client to `mlkem768x25519-sha256`
  (`Config.SSHKeyExchange`); left out, the SSH client keeps P0's list
  and warns of a classical exchange as R1 does, until ar-zw4yjsuc
  makes it hybrid-only in R3 (PQ-4). Nothing in SSH is refused in R2.
- A client that meets a classical TLS server is refused with R1's fix
  (`hybridRefused`, a setup error, never unreachable, so nothing is
  queued): the WebSocket, `aries login`'s requests and a workload's
  sign-in alike. `aries doctor`'s `reach` warns, and `sign-in-methods`
  stops at the refusal.
- `crypto: profile: cnsa2` and the ACME validator's exemption are as
  R1 built them.
- The test fixtures: Postgres (`sslmode=disable`) and Keycloak
  (`http://`) in deploy/docker and the quickstart have no TLS, and the
  proxy profile's nginx (Debian trixie, OpenSSL 3.5) offers
  `X25519MLKEM768`, so none needs `any`. The CI runner's curl and
  openssl (Ubuntu 24.04, OpenSSL 3.0) have no ML-KEM, so `smoke.sh`
  (`srv_curl`) and `quickstart/check.sh` (`in_tls_image`) run the
  requests they make to the listener as a browser in the proxy
  profile's pinned nginx image, whose curl and openssl have OpenSSL
  3.5; `check.sh` also holds that a classical TLS 1.3 hello is refused.
  The nginx proxy flood in `smoke.sh` keeps the runner's curl, since
  nginx ends that TLS.

For R2's release notes: `key_exchange` (the listener's `https: tls:`,
`server.key_exchange`, `login:`, `events:`, the relay's `receiver:`)
defaults to `hybrid` with TLS 1.3; `aries`, Sextant and aries-relay
refuse a server whose TLS negotiates no post-quantum hybrid, with a fix
naming the opt-out; `key_exchange: any` is the opt-out, warned, and is
removed in a release by 31 March 2027 (ar-zw4yjsuc), which also refuses
classical SSH; SSH is unchanged until then, a classical exchange
warned; before upgrading, check that every client and peer can
negotiate a hybrid (Go 1.24 or later clients, OpenSSL 3.5 or later
proxies, the identity providers and the event sink), or set
`key_exchange: any` once the new binary is installed and before it
starts (v0.12.0 knows no such key; docs/server.md, Before upgrading)
and watch `aries admin status`'s classical handshakes.

The maintainer decided on 31 Dec 2026 that R1 and R2 may ship in one
release, which sets PQ-11's "announce in one release, flip in the next"
aside for P2: an operator may come to R2 straight from v0.12.0, with no
release of R1's warnings before it.

### 5.4 P3: authentication keys off P-256 and Ed25519

Signatures are a later threat, but the statement names Ed25519 and
P-256 for migration "quickly", authentication keys are among its
priorities, and NIST disallows signing with either after 31 December
2027 (§1.1). This stage must land and take effect before that date.
Where both ends are Aries's (DPoP, the key proof, the SSH host key
the client pins), Aries can move alone; where a peer chooses (an
identity provider's ID tokens, a platform's workload tokens, a CA),
Aries accepts the better algorithm and reports the weaker, and the
operator asks the peer to move.

1. **DPoP and its key.** `internal/jose` adds ES384 (P-384), DPoP
   generates P-384 keys, and the server advertises `ES384` before
   `ES256` in `dpop_signing_alg_values_supported` and the
   `WWW-Authenticate` header. A sign-in made with a P-256 key keeps
   working until R2; `aries login` makes a P-384 one. ML-DSA-65 in
   DPoP is Aries's own work in `internal/jose`, under the JOSE
   identifier NIST's page lists (§1.1, §4), and needs `dpop.MaxProof`
   raised from 4 KiB to at least 12 KiB to hold an ML-DSA-87 proof
   (§4), with its row in docs/server.md's Limits table if it becomes a
   setting (rule 18). **Decided (PQ-8)**: "Follow the libraries":
   ES384 from R1, and ML-DSA once `internal/jose` implements it, in
   R2 provided it is implemented by then (5oegen3jov6dveox).
2. **SSH host key.** The client accepts `ecdsa-sha2-nistp384` and,
   where built, the ML-DSA host keys besides `ssh-ed25519`, pinned by
   fingerprint as now; the installer can make and pin an ECDSA P-384
   host key; docs/server.md's host key rotation covers a change of
   type.
3. **SSH user keys.** A setting, `keys: accept:` in the server's
   settings, lists the key types the control store takes and the keys
   file writes, default all that parse; `aries admin key list` shows
   each key's type, and `aries admin status` counts them by type. Its
   default drops `ssh-ed25519` and `ecdsa-sha2-nistp256` in R2, with
   the keys already stored left out of the keys file and the key proof
   and their holders told, unless the allow setting keeps them until
   it is removed by 31 March 2027. The docs' examples move to the type
   PQ-6 names. Two facts limit what a person can move to (§4): no
   OpenSSH format exists for an ML-DSA private key, so `ssh-keygen` on
   Ubuntu 24.04 cannot make one and Aries can read one only as a
   PKCS#8 PEM file named by `ARIES_KEY_FILE` or `key:`, made with a
   tool that writes PKCS#8 ML-DSA (Go's `crypto/x509`; an `aries key
   new` that writes one is proposed for the P3 issue); and ssh-agent
   holds none. So P-384 (`ssh-keygen -t ecdsa -b 384`) is the key a
   person can make with their own tools today.
4. **ACME.** `autocert` chooses P-256 and cannot be told otherwise;
   until it can, an operator who needs P-384 or ML-DSA uses files mode
   with their own certificate (PQ-9). Propose upstream, do not fork
   (rule 4).
5. **Identity providers and workloads.** `internal/jose` accepts ES384
   and RS256 as now; `aries admin status` reports which algorithms
   providers signed with, so an operator can ask theirs to move.
   **As built, 31 Dec 2026 (PR 647):** not in `aries admin status`, as
   the maintainer decided: the server logs each ID or workload token
   signed ES256 as `signin.legacy_alg` (`signed` `id_token` or
   `workload_token`, with the principal, the provider and the sign-in),
   and docs/server.md, Moving off ES256, says how an operator finds the
   lines. DPoP proofs in ES256 are logged the same way, at a sign-in's
   grant and at most once an hour at its connections.

- **Breaks:** in R2, every Ed25519 and P-256 key not covered by the
  allow setting, and at its removal every one; R1's announcement and
  counts give one release's notice, as decided. **This includes every
  security key**: the only two security-key types, `sk-ssh-ed25519`
  and `sk-ecdsa-sha2-nistp256`, are Ed25519 and P-256 (§3.1), and no
  P-384 or ML-DSA security-key type exists in OpenSSH 9.6p1 or
  x/crypto. **Decided (PQ-10)**: "Allow until 31 Dec 2027". Security
  keys are exempt from R2's refusal and R3's removal: they keep working
  with a warning until 31 December 2027, NIST's outer limit, and are
  refused after it. The rest of the schedule is unchanged.
- **Protocol:** none for the frames. DPoP's algorithms are HTTP
  metadata the server advertises; an R1 `aries` uses ES384 against a
  server that advertises it and ES256 against an older one, and an
  older `aries` keeps working against an R1 server, which accepts
  ES256 until R2's default refusal.
- **Store:** none: keys are stored as their `authorized_keys` line,
  type included (`control_keys.go:154-164`). Counting by type is a
  read. If a key's type is wanted as a column, that is a migration
  (rule 9), not needed for the plan.
- **Dependencies:** none.
- **Release notes:** each new algorithm, the setting, and the dated
  flip.
- **Operator:** a new host key and its fingerprint for every
  `.aries.yaml` (`server.host_keys`); new user keys for people and
  agents; certificates by files for P-384.
- **Legacy use.** What NIST still allows after 2027, "verifying
  signatures ... for information that is already protected": an
  ID token or a DPoP proof is checked once, when it arrives, so none
  is kept to verify later. A sign-in bound to a P-256 DPoP key is
  refused from the flip, not kept until it ends, since each request
  makes a new proof; its holder runs `aries login` again. Existing
  access tokens are opaque and hashed (§3.3) and need nothing.
- **Target (decided):** P-384 (ES384) and ML-DSA-65 accepted for the
  key proof and SSH host and user keys, P-384 for DPoP, the `keys:
  accept:` setting, and the refusal announced, in R1; Ed25519 and P-256
  signing refused by default in R2, with a setting that allows it;
  that setting removed in R3, by 31 March 2027; security keys warned
  until 31 December 2027, then refused (PQ-10). ML-DSA in DPoP once
  `internal/jose` implements it, in R2 provided it does by then
  (PQ-8).
- **Gaps, decided (§5.7):** ID and workload tokens are the providers'
  signatures, not Aries's: one signed with ES256 is refused with the
  rest from 31 March 2027, and R1 tells the operator which providers
  sign with it (PQ-5); RS256 is acceptable to NIST through 2028. ACME
  certificates are P-256 and cannot be otherwise (§3.2): ACME mode is
  refused by default from R2, with files mode in its place and
  upstream asked for P-384 (PQ-9). Ubuntu 24.04's OpenSSH has no
  ML-DSA keys, and no OpenSSH format exists for an ML-DSA private key
  (§4): P-384 is what Aries suggests and makes for SSH keys (PQ-6).
- **Maintainer's decisions:** all decided: PQ-8 and PQ-10 in comment
  kxwo6iz5mszvolnj, PQ-5, PQ-6, PQ-9 and PQ-8's release in comment
  5oegen3jov6dveox.

**As built (P3's R2 part, 1 January 2027, ar-u46ydsqq).** R2 changes
defaults and refusals, not machinery. The maintainer's decisions on the
plan (31 December 2026):

- **One switch at each end**, `crypto: legacy_signing: allow`, in
  ariesd's settings and in `.aries.yaml`, covering every surface, ACME
  included; any other value is refused. `proto.LegacySigningRemoval`
  names its removal, 31 March 2027 (ar-by75g25f, R3), in every warning.
  Security keys stay outside it, as R1 built them (PQ-10).
- **Server.** Left out: `ssh-ed25519` and `ecdsa-sha2-nistp256` keys
  are refused by `key.add`, left out of the keys file, refused at the
  handshake and by the key proof, each with a fix naming
  `ssh-keygen -t ecdsa -b 384` and the setting; the keys stay in the
  store. `keys: accept:` narrows what the setting allows: listing either
  type without it stops the start. DPoP: `dpop.Algs(legacy)` advertises
  ES384 alone, and `dpop.Accepted` refuses an ES256 proof, which Check
  still verifies so that the refusal can say why, at the token endpoint
  (a sign-in's and a workload's) and at `/v1/connect`, counted as the
  new `dpop_alg` result, with a fix to run `aries login` again.
  Providers' ID and workload tokens signed ES256 are refused, forbidden,
  with a fix to ask the operator, and logged as `signin.legacy_alg`
  naming the provider, with no principal or grant (PQ-5). `mode: acme`
  is a start error whose fix names files mode with a P-384 or ML-DSA
  certificate (PQ-9). With allow, ariesd warns at start
  (`crypto.legacy_signing_allowed`) and `aries admin status` says so,
  from the new result field `legacy_signing` (`refused` or `allowed`;
  absent from an older server, whose key counts keep R1's wording).
  No protocol change, no migration, no new cap.
- **Client.** Left out: a host key `ssh-ed25519` or
  `ecdsa-sha2-nistp256` is refused even when pinned, with a fix naming
  a P-384 host key; the client asks for Ed25519 and, new, P-256 last, so
  that a server with nothing else is refused saying why. `aries login`
  refuses to make a P-256 DPoP key for a server that lists ES256 alone
  or nothing, with a fix naming the server's upgrade (decided), and a
  kept P-256 sign-in is refused before anything is sent. Under allow
  each is taken and warned of as P2 warns of a classical exchange:
  `prime`'s notices every time, stderr once a day for each server.
  `aries doctor`: `config` notes the setting; `credential` warns when
  every key offered is Ed25519 or P-256, or the kept sign-in's key is
  P-256. No inbox notice to the holders of refused keys (decided): the
  key proof's refusal, `aries doctor` and `aries admin status` tell
  them.
- **The installer** (the maintainer's choice, 1 January 2027): the
  `internet` profile serves files mode by default and needs `--cert`
  and `--key`; `--tls acme`, and an Ed25519 or P-256 `--admin-key`, are
  refused before anything is written, `--dry-run` included, unless
  `--legacy-signing` is given, which writes `crypto: legacy_signing:
  allow` into a new config file and warns of its removal. Its host key
  notes say that this release's `aries` refuses an Ed25519 host key
  pinned alone.
- **R3** (ar-by75g25f) removes `crypto: legacy_signing`, at both ends,
  and the installer's `--legacy-signing` with it.
- **After review (PR 660):** `ariesd upgrade --rollback` reads the
  config leniently on what R2 refuses (`Settings.LenientLegacy`), so
  that a config of ACME or of an Ed25519 type in `keys: accept:` does
  not block the way back; `--host-key ed25519` is refused without
  `--legacy-signing`, which then writes the setting into the first
  project's `.aries.yaml`; Keycloak's existing clients move from ES256
  to ES384; a P-256 or Ed25519 certificate in files mode is served and
  warned of at start (`tls.cert_legacy_key`), not refused, since the
  operator's CA chose it, and the installer warns of such a `--cert`.
  The guides' and the skill's installer commands are run as `--plan`
  by a test, and a one-project server's hand-maintained
  `authorized_keys`, which sshd reads alone, refuses no key over SSH.
- **PQ-8**: `internal/jose` has no ML-DSA yet, so ML-DSA-65 in DPoP,
  with `dpop.MaxProof` raised to at least 12 KiB, is ar-eyqkoze3.
- **Fixtures** move to P-384 rather than set the switch, except the
  tests of the refused types themselves: the server's, cmd/ariesd's and
  the e2e world's keys and host key, the client's and doctor's test
  servers and keys, `oidctest` (ES384 by default, `ES256()` for the
  refusals), the Docker test server's sshd (`ssh_host_ecdsa384_key`)
  and `smoke.sh`, and Keycloak's realm (an `ecdsa-generated` P-384 key
  and ES384 ID tokens), which the quickstart shares. The Helm chart and
  its `kind.sh` were P-384 with no ACME already.

The maintainer decided on 31 Dec 2026 that P3's R2 may ship in the same
release as its R1 (PRs 647 and 652), as P2's did: an operator may come
to it straight from v0.12.0, with no release of warning, so the guide's
Before upgrading (docs/server.md, Moving off Ed25519 and P-256) is
written for them.

For R2's release notes: Ed25519 and P-256 signatures are refused by
default: SSH user keys `ssh-ed25519` and `ecdsa-sha2-nistp256` (left
out of the keys file and refused by the key proof), SSH host keys of
those types at `aries`, DPoP proofs signed ES256 and `aries`'s P-256
DPoP keys, providers' ID and workload tokens signed ES256, and ACME,
whose certificates are P-256. `crypto: legacy_signing: allow`, in
ariesd's config and in `.aries.yaml`, keeps them, warned at start, in
`aries admin status` and by `aries`, and is removed in a release by 31
March 2027. Security keys are taken, with a warning, until 31 December
2027, with or without it. Before upgrading from v0.12.0: have each
person, agent and service make a P-384 key (`ssh-keygen -t ecdsa -b
384`) and an admin add it; with SSH on, add a P-384 host key and pin its
fingerprint beside the Ed25519 one in every `.aries.yaml`; move from
ACME to files mode with a P-384 or ML-DSA certificate; have providers
that sign ES256 sign RS256 or ES384; and expect each person whose
sign-in holds a P-256 key to run `aries login` again. Or upgrade with
`crypto: legacy_signing: allow`, and do those before 31 March 2027:
v0.12.0 reads its config strictly and knows no `crypto:`, so install
the new binary without a restart (`systemd_unit:` commented out for
`ariesd upgrade`), then add the setting and restart
(docs/server.md, Before upgrading); set it too where a host key is
Ed25519 in `.aries.yaml`. `ariesd upgrade --rollback` reads the config
leniently on what R2 refuses; remove `crypto:` before rolling back to
v0.12.0. The installer's `internet` profile now needs `--cert` and `--key`
of a P-384 or ML-DSA certificate; `--legacy-signing` takes ACME and an
Ed25519 or P-256 admin key until R3 removes it.

### 5.5 P4: post-quantum signatures

1. **The release key** (rule 3: the maintainer makes the key and
   signs; this plan proposes the mechanism). The statement's "keys
   underpinning trust infrastructure" and the longest-lived key Aries
   has. Decided: `checksums.txt` signed by both Ed25519 and ML-DSA-87
   (PQ-0; Go's `crypto/mldsa`). Proposed mechanism: a second file,
   `checksums.txt.mldsa.sig` (name to settle in the P4 issue), beside
   `checksums.txt.sig` (`release.go:31`). Today `Verifier.Verify`
   takes one signature (`verify.go:12-17`, `Fetch` at
   `release.go:263-273`); it becomes a verifier that is given both
   files and, in R1, accepts a release whose Ed25519 signature
   verifies and checks the ML-DSA-87 one where present, refusing one
   that is present and does not verify; from R3 it requires the
   ML-DSA-87 signature to verify by a key in `keys.go`. `install.sh`
   checks the ML-DSA signature where the machine's OpenSSL can (**its
   support is not checked here**; the probe at `install.sh:210-220` is
   the pattern), and otherwise relies on the next `aries upgrade` to
   check it (PQ-7b). An `aries` already installed verifies only
   Ed25519, so the dual signature ships in R1 to R3 before Ed25519
   ends: **decided** (PQ-7, "Follow the libraries"), releases after 31
   March 2027 are signed with ML-DSA-87 alone.

   **Rule 3: the maintainer's to do or to ask for**, none of which an
   agent touches: the ML-DSA-87 key itself and a new secret in the
   gated `release` environment beside `ARIES_RELEASE_KEY`
   (`verify.go:27-30`); `internal/tools/releasekey`, which today makes
   and uses Ed25519 keys alone (`main.go:94`); the signing step of
   `.github/workflows/release.yml:256`; and the ML-DSA public key in
   `internal/release/keys.go`. An agent may build and test the
   verifying side against `releasetest` keys.
2. **SSH keys.** ML-DSA host and user keys where sshd supports them
   (**not checked here**), on P3's mechanism. x/crypto's ML-DSA
   certificate names are its own vendor names (`certs.go:38-47`);
   Aries refuses certificates anyway.
3. **The key proof** takes ML-DSA keys as soon as the store does: its
   check is by the key's own type (`keyproof.go:206-213`), so no
   protocol change; a test proves it.
4. **DPoP.** ML-DSA-65 in DPoP under the JOSE identifier NIST's page
   lists, with `dpop.MaxProof` raised (§4, P3 item 1), once
   `internal/jose` implements it, in R2 provided it does by then (PQ-8,
   decided).
5. **TLS certificates.** Go 1.27.5 verifies ML-DSA certificates and
   advertises the schemes; an operator's CA decides. The guide says
   how to serve one in files mode. ACME waits on the CAs.

- **Breaks:** an `aries` older than R1 checks Ed25519 alone, so it
  cannot verify a release signed after 31 March 2027 with ML-DSA-87
  alone; it must upgrade to an R1, R2 or R3 release first, which
  checks ML-DSA-87, and then on. `install.sh` from a tag before R1
  likewise.
- **Protocol:** none for the frames. A release signature format is a
  release change (`RELEASING.md`).
- **Store:** none.
- **Dependencies:** none; `crypto/mldsa` is the standard library's.
- **Operator:** upgrade every `aries` and `ariesd` to R1 or later
  before 31 March 2027, so that `aries upgrade` can verify the
  releases after it; the release notes of R1 to R3 say so. New keys
  as in P3.
- **Legacy use.** NIST allows verifying signatures already made, and
  Ed25519 as "one component of a dual signature, as long as at least
  one other component algorithm is approved" (§1.1). So: an old
  release's Ed25519 signature may still be verified (`aries upgrade`
  and `install.sh` installing an older tag); ML-DSA becomes what `aries
  upgrade` requires in R3, by 31 March 2027, so that every `aries`
  installed from then checks it. Releases made after 31 March 2027
  carry no Ed25519 component (PQ-7, decided), though NIST's
  dual-signature note would allow one; old Ed25519 signatures stay
  verify-only.
- **Target (decided):** releases dual-signed Ed25519 and ML-DSA-87
  from R1 (rule 3: the maintainer makes the ML-DSA-87 key and signs;
  an agent edits neither `keys.go` nor the signing steps); `aries
  upgrade` requiring the ML-DSA signature in R3, by 31 March 2027;
  ML-DSA-87 alone after that date (PQ-7). SSH ML-DSA keys and ML-DSA
  TLS certificates are accepted from R1 (P3) where the peers offer
  them.
- **Gaps for the maintainer (§5.7):** `install.sh` verifies with
  OpenSSL, whose ML-DSA support is not checked here; where it has none,
  the installer warns and relies on the first `aries upgrade`, or
  fails under `--require-signature` (PQ-7b). The signing side is the
  maintainer's (rule 3, item 1). ML-DSA in JOSE (DPoP) is Aries's own
  work on `crypto/mldsa`, not a dependency (PQ-8). Under
  Go's FIPS 140-3 module v1.0.0, `crypto/mldsa` is absent and x/crypto
  builds no ML-DSA (§4), so a FIPS build cannot meet P3 or P4 by
  ML-DSA; P-384 is its only path.
- **Maintainer's decisions:** PQ-7's signing schedule and PQ-8
  decided (comment kxwo6iz5mszvolnj); PQ-7b (`install.sh` warns where
  OpenSSL cannot verify ML-DSA, and fails under `--require-signature`)
  and PQ-8's release (R2) decided in comment 5oegen3jov6dveox.

### 5.6 The issues

One epic, "Post-quantum migration", and one issue per stage, P0 to
P4, each with its acceptance items and the decisions it waits on,
and a follow-up that reads NSA's CSA when it can be reached and checks
the schedule against it, filed 31 December 2026:

| Issue | Stage |
|---|---|
| ar-iwq6pede | The epic |
| ar-pkig7goc | P0: the SSH client stops offering finite-field Diffie-Hellman |
| ar-pmz3dad7 | P1: hybrid key exchange held by test and reported |
| ar-pubsojrd | P2: hybrid-only and TLS 1.3 by default, `any` removed by 31 March 2027 |
| ar-bbnl3x7e | P3: P-384 and ML-DSA keys, Ed25519 and P-256 refused |
| ar-i52fyyfr | P4: releases dual-signed with ML-DSA-87 |
| ar-xl22knnv | Read NSA's CSA and check the schedule against it |

### 5.7 Gaps: what the pinned libraries and the peers cannot yet do

Each went back to the maintainer as a decision, and each is decided
(§6). One stays conditional: ML-DSA in DPoP lands in R2 only if
`internal/jose` implements it by then (PQ-8); if not, the P3 issue
returns it to the maintainer before R2 rather than letting the date
slip.

| Gap | Stage | What is missing | Decision |
|---|---|---|---|
| **Ubuntu 24.04's sshd** | P2 (SSH), P1 | OpenSSH 9.6p1 has no `mlkem768x25519-sha256`; its `sntrup761x25519-sha512` is not in x/crypto (§3.1, checked in this session) | PQ-4, decided: warned until 31 March 2027, then refused |
| Peers without a hybrid (managed Postgres, identity providers, collectors, TLS proxies, browsers) | P2 | Their support is not Aries's; not checked here | PQ-3, decided: refused from 31 March 2027, no per-peer exception beyond the ACME validator's |
| The ACME CA's tls-alpn-01 validator | P2 | ACME mode's only challenge (`autocert.go:227-236`, `tls.go:58-62`); the CA's TLS is not checked here | Exempt `acme-tls/1` by `GetConfigForClient` (PQ-3, decided) |
| Postgres over TCP without TLS | P1 | pgx's and libpq's default `sslmode` is `prefer` (§3.5) | PQ-12, decided: warned in R1, refused in R3 |
| ID and workload tokens signed ES256 | P3 | The provider chooses | PQ-5, decided: refused with the rest from 31 March 2027, providers named in R1 |
| ACME certificates | P3 | `autocert` makes P-256 or RSA 2048 certificate keys only (`autocert.go:636-638`); the account key is configurable (`:146`, `:987-989`) | PQ-9, decided: ACME mode refused by default from R2, files mode instead, upstream asked for P-384 |
| Security keys | P3 | The only types, `sk-ssh-ed25519` and `sk-ecdsa-sha2-nistp256`, are Ed25519 and P-256 | PQ-10, decided: warned until 31 December 2027, then refused |
| ML-DSA SSH keys | P3, P4 | No OpenSSH private-key format (`ssh/keys.go:368-372`); Aries reads them as PKCS#8 only; Ubuntu 24.04's OpenSSH and ssh-agent have none | PQ-6, decided: P-384 suggested and made; ML-DSA-65 once a format exists |
| ML-DSA JWS | P3, P4 | Not in `internal/jose`; `crypto/mldsa` has the primitive; `dpop.MaxProof` 4 KiB is too small (§4) | PQ-8, decided: ES384 until it is built; ML-DSA in R2 if built by then |
| OpenSSL's ML-DSA for `install.sh` | P4 | Not checked here | PQ-7b, decided: warn, fail under `--require-signature` |
| An `aries` older than R1 after 31 March 2027 | P4 | It checks Ed25519 alone; later releases are ML-DSA-87 alone (PQ-7) | Upgrade to R1-R3 first; release notes |
| The ML-DSA-87 signing key, secret, `releasekey` and signing step | P4 | `releasekey` is Ed25519 only (`main.go:94`); rule 3 | The maintainer's to make or ask for |
| A FIPS 140-3 v1.0.0 build | P3, P4 | No ML-DSA in that module | P-384 only |
| CNSA 2.0's ML-KEM-1024 over SSH | `profile: cnsa2` | x/crypto v0.61.0 has only `mlkem768x25519-sha256` | PQ-0b, decided: warn |

## 6. Decisions for the maintainer

**Decided** by the maintainer on 31 December 2026, recorded on
ar-orx3dsav: PQ-0 (the parameters, but for PQ-0b) and PQ-2 (the
schedule, with the targets it fixes in PQ-3, PQ-5 and PQ-7), before
the review of PR 644; and after it, in comment kxwo6iz5mszvolnj,
PQ-4, PQ-7 (the signing), PQ-8 (but for the release), PQ-10 and
PQ-11; and then the rest, as this plan proposed them, in comment
5oegen3jov6dveox ("Accept the proposals for the open PQ decisions").
**Every decision is decided.**

| | Decision | Status |
|---|---|---|
| PQ-0 | The parameter set (§5.0) | **Decided**: "NIST, CNSA release key". NIST's defaults on the wire (`X25519MLKEM768`, ML-DSA-65, interim P-384); a `profile: cnsa2` setting for CNSA 2.0; the release key alone at ML-DSA-87 |
| PQ-0b | Under `profile: cnsa2`, which SSH cannot meet: warn or refuse SSH? | **Decided** (5oegen3jov6dveox): SSH warns |
| PQ-1 | Hybrid as the end state, or a step to pure ML-KEM (Go's `MLKEM1024`, off by default)? Also whether `profile: cnsa2` uses `SecP384r1MLKEM1024` or `MLKEM1024`. NIST's page allows hybrids; CNSA 2.0's FAQ does not require them and warns of a second transition | **Decided** (5oegen3jov6dveox): hybrid by default; `SecP384r1MLKEM1024` under the profile, `MLKEM1024` allowed |
| PQ-2 | The schedule | **Decided**: everything by 31 March 2027, with one release's notice; the table in §5, which needs three releases, R1 to R3, by that date |
| PQ-3 | Exceptions for peers without a hybrid (§5.7) after 31 March 2027 | Dates **decided** (announced in R1; `hybrid` and TLS 1.3 the default in R2; `any` removed in R3); and (5oegen3jov6dveox): no per-peer exception after 31 March 2027, beyond the ACME validator's (§5.3) |
| PQ-4 | SSH to a server without `mlkem768x25519-sha256`, such as Ubuntu 24.04's OpenSSH 9.6p1 | **Decided**: "Warn until 31 Mar". Classical SSH key exchange allowed with a warning until 31 March 2027, then refused; operators told to use HTTPS, the default transport, or to upgrade sshd. The installer writes `mlkem768x25519-sha256` where sshd lists it and nothing on 24.04, saying the exchange is classical. **As built (P1, 31 December 2026, the maintainer's decision after review):** nothing where `sshd -T` already lists the hybrid (OpenSSH 9.9 and later), `KexAlgorithms ^mlkem768x25519-sha256` only where sshd takes it but its list leaves it out, and a warning otherwise (§5.2, As built) |
| PQ-5 | ES256 ID and workload tokens from identity providers and platforms after 31 March 2027 | Dates for Aries's own keys **decided** (R1 accepts P-384 and ML-DSA; R2 refuses Ed25519 and P-256 by default; the allow setting gone in R3). **Decided** (5oegen3jov6dveox): providers' ES256 refused with the rest, the operator told in R1 which providers sign with it |
| PQ-6 | P-384 or ML-DSA-65 as what Aries suggests for SSH keys and makes for host keys | **Decided** (5oegen3jov6dveox): P-384, which `ssh-keygen` and ssh-agent can make and hold today; ML-DSA-65 where the machine's OpenSSH takes it, once a private-key format exists (§4) |
| PQ-7 | The release signature after 31 March 2027 | **Decided**: dual-signed Ed25519 and ML-DSA-87 from R1; `aries upgrade` requires ML-DSA in R3; ML-DSA-87 alone after 31 March 2027, with no Ed25519 component; old Ed25519 signatures verify-only. Rule 3: the maintainer makes the key and signs, and the secret, `releasekey` and the signing step are his to change or ask for |
| PQ-7b | `install.sh` where the machine's OpenSSL cannot verify ML-DSA | **Decided** (5oegen3jov6dveox): warn, and fail under `--require-signature` |
| PQ-8 | ML-DSA-65 in DPoP, under the JOSE identifiers NIST's page lists | **Decided**: "Follow the libraries": ES384 from R1, then ML-DSA once `internal/jose` implements it, with `dpop.MaxProof` raised; its release R2, provided `internal/jose` implements ML-DSA by then (5oegen3jov6dveox) |
| PQ-9 | ACME mode, whose certificates are P-256 (§3.2) | **Decided** (5oegen3jov6dveox): refused by default from R2 with the other P-256 signatures, files mode with the operator's own P-384 or ML-DSA certificate in its place, and upstream asked for P-384 |
| PQ-10 | Security keys (`sk-ssh-ed25519`, `sk-ecdsa-sha2-nistp256`), which R2's refusal would remove with no hardware-backed replacement | **Decided**: "Allow until 31 Dec 2027": allowed with a warning until NIST's outer limit, then refused; the rest of the schedule unchanged |
| PQ-11 | P2's notice | **Decided**: "Announce R1, flip R2": R1 adds the settings and warns, R2 makes hybrid-only and TLS 1.3 the default, R3 removes the opt-out |
| PQ-12 | A TCP DSN without `sslmode=verify-full` | **Decided** (5oegen3jov6dveox): a warning in R1, a refusal in R3 |

## 7. What this does not cover

- Symmetric ciphers, MACs and hashes, which the statement does not
  name; SSH's `hmac-sha1` and `hmac-sha1-96` defaults are noted in §3.1
  and could be dropped in P0 at no cost, which the P0 issue lists as an
  option.
- RSA, which the statement does not name. NIST's page keeps RSA of
  2048 bits or more acceptable through 2028; Aries's JWS floor is 2048
  bits, and SSH keys have no floor of Aries's own.
- Hashes: CNSA 2.0 asks for SHA-384 or SHA-512; Aries uses SHA-256
  for checksums, token hashes and digests (§3). The NIST rows quoted
  here deprecate only 112-bit hashes such as SHA-224. Moving to
  SHA-384 under `profile: cnsa2` is listed in the P4 issue as an
  option.
- Software Aries does not build (OpenSSH, Postgres, identity providers,
  CAs, `gcloud`), beyond what Aries sets for it and what the guide tells
  an operator to check.
- Bearings, which is developed separately.
