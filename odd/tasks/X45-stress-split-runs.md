# X45 Stress split runs

Branch `ci/stress-split-runs`. Specs: deployment.md ("Pull-request stress gate"), CONTRIBUTING.md ("Stress gate").

## Scope

The stress planner distributes repetitions of one test across CI chunks instead of keeping a whole test in one job. Chunk plans carry a fourth tab-separated field for the assigned count. The shell runner honors that count, and the verifier totals results independently for SQLite and Postgres. Both backends must account for every repetition; one must pass every repetition, and neither may fail one.

## Decisions

Browser scheduling estimates use 240 seconds per repetition, rather than per ten-round test, to accommodate browser tests with many subtests. Package and build-tag combinations reserve 120 seconds in each chunk. The planner chooses the smallest fitting count up to four chunks per backend and keeps the 22-minute execution budget and 25-minute job limit. Selections that cannot fit still fail with the complete selection.

Results reject nonpositive counts, incomplete totals, excess repetitions, invalid backends, and duplicate test rows in one chunk. Grouped patterns only combine tests with equal assigned counts.

Manual dispatch accepts optional `stress_tests` names through the existing validated `Stress-Tests` trailer path. This permits an explicit browser proof on a branch without a pull request, without changing the default budget or weakening selection.

## Tests

- `go test -race ./scripts ./scripts/stresscheck ./scripts/changedtests ./scripts/quarantine ./scripts/testreport` passed with a temporary home and installed ShellCheck.
- The full stress planner package passed 20 runs under CPU load with `-race` on CPUs 0 and 1 beside two busy loops. Tests prove a 3/3/2/2 browser split, preserved twenty-round Go selection, grouping by count, exact backend totals, and rejection of failed, missing, partial, duplicate, invalid, and skipped-only shares.
- A shell execution with an explicit three-run chunk recorded exactly three passes and three assigned rounds.
- `bash -n scripts/stress.sh`, ShellCheck 0.12.0, and `mise x golangci-lint@2.15.0 -- make lint` passed.
- CI proof selects the existing `TestRadarContextAndActions` through `gh workflow run ci.yml --ref ci/stress-split-runs -f stress_tests=TestRadarContextAndActions`. The separate Radar command-center feature is outside this change.

## Not done

No UI or store behavior changes. The command-center feature's own browser test is absent from the base branch; its proof follows when that feature reruns with the updated planner.
