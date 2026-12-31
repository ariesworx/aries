# Security policy

## Reporting a vulnerability

Please report a vulnerability privately, and not in a public issue, a
pull request or a discussion.

Use GitHub's private vulnerability reporting: on the
[Security tab](https://github.com/ariesworx/aries/security), choose
**Report a vulnerability**. The report reaches the maintainers alone, and
GitHub keeps the conversation, and the fix if you want to help with it,
in a private advisory until it is published.

If the button is not there, open a public issue that says only that you
have a security report and asks for a private way to send it. Put no
details in the issue.

A good report says which release or commit (`aries version`,
`ariesd version`), what you did, what you expected and what happened,
and what an attacker gains. A way to reproduce it, such as a test or a
few commands against a throwaway server, is the most useful thing you can
send. Do not test against a server that is not yours.

## What to expect

Aries is maintained by a small team, so these are commitments of effort,
not a contract:

- We acknowledge a report within 5 days.
- We aim to ship a fix within 14 days of confirming it is a
  vulnerability, and sooner when it is severe or being exploited. We
  keep you informed until then, and tell you before the advisory is
  published.
- We aim to reach full resolution within 90 days: a GitHub security
  advisory is published with the fix, and we name you in it unless you
  ask us not to. We ask you to keep the details private until then.

We will not take action against anyone who reports in good faith, tests
only against their own installation and gives us time to fix the problem.

## Supported versions

Until v1.0.0, which is held as long as possible, every release is a minor
version, and only the newest minor release gets security fixes. A fix
ships as a patch of it (v0.12.1, say), not to older minor releases.

| Version | Supported |
|---|---|
| 0.12.x | Yes |
| Earlier than 0.12 | No: upgrade to the newest release |

Each release accepts the protocol of the release before it, so upgrade
`ariesd` first and then `aries` on each machine
([Installing Aries](docs/install.md)). Releases are signed, and
`aries upgrade` and `ariesd upgrade` accept only a release whose
checksums verify against the signing key in the source
([how releases are built and signed](RELEASING.md)).

## Scope

In scope: `aries` and `ariesd` as released from this repository;
`aries-relay`, the event-export relay, from the first release that ships
it (none has yet); `sextant`, which has no release yet, as built
from it; the installers
(`install.sh`, `install-server.sh`); the release process and the signing key; and the deployment files in
`deploy/`.

Aries is not ready for production use before v1.0.0 (see the status in the
[README](README.md)). Some parts are outside what is supported or has had a
security review, and a report about one of them is still welcome but may be
handled as a hardening request, not a vulnerability: sign-in through an
OpenID Connect provider and service principals, the dispatcher, the guard
and the outcome record. [The security model](docs/security-model.md) says
what Aries defends against and what it does not, and
[the v0.5.0 security review](docs/design/security-review-v1.md) records
what has been reviewed.

Out of scope: vulnerabilities in Postgres, the operating system, a
dependency or an agent that Aries runs beside (report those to their
projects; do tell us if Aries's use of one makes it worse), and a server
whose operator has turned off a protection the guides say to leave on.
