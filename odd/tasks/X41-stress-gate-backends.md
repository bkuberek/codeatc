# X41 Stress gate backends

Branch `ci/stress-backends`. Spec: deployment.md ("Pull-request stress gate").

## Scope

Select once, balance exact tests into bounded chunks, run each chunk on SQLite and Postgres, and verify complete per-test coverage across both backends. Keep Chrome stable, quarantine exclusions, validated trailers and existing dispatch rules.

## Decisions

Use conservative count estimates rather than downloading duration reports: 240 seconds per browser test, 20 seconds per other test and 120 seconds per package build. Choose the smallest number of chunks fitting 22 minutes, capped at four per backend. Runtime deadlines remain authoritative and never drop tests. Reuse one compiled package binary for the tests assigned to its chunk.

The aggregate requires two complete backend result sets per selected test, no failing rounds, and all rounds passing on at least one backend. All-backend skips identify the test by package and name. Empty plans launch no stress runners. The planner and verifier use only the Go standard library; package classification places `scripts/stresscheck` in unit/no database.

Merge downloaded artifacts explicitly and give backend/chunk result files unique names. The first docs-only proof exposed the download action's single-artifact extraction layout; the corrected proofs below exercise the explicit merged layout.

## Tests

- Temporary-HOME `go test -race` passed for `./scripts/stresscheck/`, `./scripts/quarantine/`, `./scripts/changedtests/` and `./scripts/`. The scripts package used the installed shellcheck binary on PATH.
- `scripts/stress.sh -direct` passed all six changed tests, 20 rounds each with `-race` and CPU load: 120 passing runs. The recorder and verifier also passed a local run using both backend labels.
- `actionlint`, shellcheck 0.12.0, `scripts/test-packages.sh check`, golangci-lint 2.15.0 and `make hygiene` passed.
- Stdlib Go unit checks cover complete selection preservation, chunk sizing, oversized selections, backend-specific skips, all-backend skips, missing or duplicate backend results, partial passes, invalid plans and exact top-level log parsing.

## CI proof

Four disposable pull requests targeted the feature branch, so their selections isolate the scenario rather than the implementation's own new tests. They were closed and their branches deleted after validation.

| Scenario | CI run | Evidence |
| --- | --- | --- |
| Docs only | 52067522062 | CI passed; selection took 13 seconds, no stress runners started, aggregate took 19 seconds |
| SQLite-only store test | 52067524369 | CI passed; 20 SQLite passes and 20 Postgres skips; stress jobs took 1:22 and 1:28, aggregate took 13 seconds |
| One failure every ten rounds | 52067526431 | Both backends recorded 18 passes and two failures; both stress jobs and required aggregate failed |
| Ten browser tests | 52067528778 | Two chunks per backend; all tests passed ten rounds on each backend |

Browser job durations: Postgres chunk 0 **4:08**, Postgres chunk 1 **8:05**, SQLite chunk 0 **6:40**, SQLite chunk 1 **8:42**. All are below the 25-minute limit. The downloaded artifacts also passed the local verifier; intentional failure artifacts were rejected by test name. Docs-only stress selection stays under two minutes; the existing full Go/browser suite still runs independently. No throwaway failure-ledger issues were created.

## Review fixes

Selection now preserves planner failures. Dispatch resolves the open PR head, base and description using the default read token and rejects ambiguous matches. Chunk artifacts overwrite on rerun and upload only their own results. Plan packages and tags are validated. The specs describe empty plans and the reviewer trust boundary.

## Not done

Live rerun and oversized-selection evidence remains to be collected. Local dispatch fixtures confirmed preservation of a trailer-only selection and a non-main base, plus the no-PR fallback. Actionlint and shellcheck passed with explicit mise versions; golangci-lint reported zero issues; both helper packages passed 20 race-enabled repetitions; package classification passed. Broader scheduling and test-output parser changes are deferred.
