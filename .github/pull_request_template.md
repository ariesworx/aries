<!-- Title the pull request `fix: …`, `feature: …`, `maintenance: …`,
`docs: …` or `refactor: …` (AGENTS.md, Git). Keep the headings; a
section that does not apply says so in a word. -->

## Why

<!-- The problem, and what was observed. -->

## What

<!-- What changed, and where you chose differently from the issue or the design. -->

## Tests

<!-- The tests added, and that each failed before the change. If a test was changed or removed, say why. -->

## Gate

<!-- `scripts/gate.sh`: where it ran (OS and architecture, Go, Postgres) and its result. Under "Not run", copy its "Not covered by this run" and add anything else; a check that was not run is never reported as passing. -->

- Ran:
- Not run:

## Docs

<!-- The pages updated (CONTRIBUTING.md lists which), or "No change in behavior." -->

## Dependencies

<!-- "None", or for each module, tool or Action added or moved to a new major version: why the standard library would not do and what was tried, its line in deps.allow (scope, license, date, reason), where its name was checked, and that the version is at least 14 days old or the advisory it fixes (AGENTS.md, rule 4). The line below is the maintainer's: they tick it before merging a pull request that adds one. -->

None.

- [ ] Name and license checked by the maintainer
