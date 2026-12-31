# CI8 Nightly soak

Branch `ci/ci8-nightly-soak`. Specs: deployment.md ("Nightly soak", "CI failure ledger"), console-api.md ("Tests of the UI"). Proposal: 0008, rollout step 8.

## Scope

A scheduled workflow, `.github/workflows/soak.yml`, runs the `system` and `browser` jobs three times each on both backends against `main`, and the CI failure ledger records its failures. `TestTheRadarDrawsAThousandBlips` enforces its performance budgets only in the soak. CI's own jobs, the stress gate and the release workflow are unchanged.

## Decisions

**A workflow of its own, not a schedule on `ci.yml`.** The release gate picks its candidate from CI runs, and branch protection matches `tests` by name across events; a scheduled CI run would be a CI run of `main` with three times the jobs. `soak.yml` reports no check that anything requires, and nothing reads it but the ledger.

**Three runs as separate jobs.** A matrix `run: [1, 2, 3]` on top of each CI job's matrix gives 21 jobs (`system` on three backends, `browser` in two shards on two backends): each run is on a fresh runner, the way a pull request meets the test, rather than `-count=3` in one process, which would share its machine's state and stop at the package's first failure. Each job runs the same make target as its CI job.

**Names the ledger already understands.** A soak job is named like its CI job with `, run <n>` before the closing parenthesis, and its artifact with `-run-<n>` before `-attempt`. The ledger follows the workflow `Soak` beside `CI` and accepts that one optional suffix, so a soak failure is recorded with its job, database, branch, `schedule` event and commit like any other, and a test that fails in several runs of one night gets one issue or comment. The ledger checks out no code and reads only through the API, so following a second workflow adds no trust: the soak runs only on this repository's branches.

**The schedule.** 03:23 UTC: after the day's merges, before the daily release at 06:17, so a soak failure on `main` is in the ledger when the release gate reads it. That gate blocks a candidate whose ancestry holds an untriaged or `bug` ledger commit, so an untriaged soak failure holds back releasing that commit until it is triaged. That is the point of recording it. One soak runs at a time per branch; a second waits instead of cancelling the first, which would record nothing.

**The thousand-blip budget moves to the soak.** `TestTheRadarDrawsAThousandBlips` asserts elapsed render time and frame rate, the one exception to the browser tests' rule against elapsed time, and failed one run of CI6's loaded gate on Postgres (median update 144.5 ms against a 120.6 ms budget). Keeping it as an explicit benchmark would leave it outside CI and the ledger, so a regression would go unseen until someone ran it. In the soak it runs six times a night on Chrome stable and a regression is a ledger issue that holds the release. The budgets (both update medians and the frame-rate floor) are enforced only with `ATC_BROWSER_BUDGET=1`, which `soak.yml` sets and `ci.yml` and the stress gate do not. Without it the test still asserts the thousand options, the kept and reworked places and the bounded panel, and logs every timing. A developer sets the variable to check a radar change against the budgets.

## Tests

- `go test -race ./scripts/testreport/ ./scripts/quarantine/`: passed. New: `TestLedgerRecognizesSoakReports` runs the ledger's actual shell against a fake `gh` for system and browser soak jobs on each backend, a `schedule` run on `main`, and checks that each job reads its own artifact, with a decoy of another run's name that fails the fixture if read. Names outside the matrix (`run 4`, a run before the shard) are not read as test jobs. It failed against the previous ledger. `TestSoakWorkflowMatchesTheLedger` keeps `soak.yml`'s matrix, job names, artifact names and budget variable in step with the ledger, and the variable out of `ci.yml`.
- `TestTheRadarDrawsAThousandBlips` with and without `ATC_BROWSER_BUDGET=1` (headless shell): passed; without it the log says the budgets were recorded, not enforced.
- `go test -race -tags browser -run Radar ./internal/integration/browser/`: passed on SQLite and on Postgres 16 in tmpfs.
- Stress gate, 20 runs each with `-race` on two loaded CPUs: the two ledger tests (40 runs) and `TestTheRadarDrawsAThousandBlips` on SQLite and on Postgres passed.
- A probe on GitHub: this commit plus a push trigger for a throwaway branch, deleted afterwards, since a schedule runs only from the default branch. Run `52889279043` passed all 21 jobs: the nine `system (<backend>, run <n>)` jobs in 4 to 7 minutes and the twelve `browser (<backend>, shard <s>, run <n>)` jobs in Chrome stable in 7 to 10 minutes. It uploaded 21 artifacts, each named as the ledger expects (`go-test-json-system-<none|sqlite|postgres>-run-<n>-attempt-1`, `go-test-json-browser-<sqlite|postgres>-shard-<1|2>-run-<n>-attempt-1`). In each of the six shard-1 streams `TestTheRadarDrawsAThousandBlips` enforced its budgets: update ratios 0.17 to 0.25, reworked-places ratios 0.21 to 0.32, and no "not enforced" line.
- actionlint 1.7.12 with shellcheck 0.12.0 on `soak.yml`, `ci-failures.yml` and `ci.yml`; golangci-lint 2.15.0 (`make lint`); `make hygiene`: passed.

## Not done

The acceptance check, a week of nightly runs with each failure in the ledger, can only run once `soak.yml` and the ledger change are on `main`: GitHub runs a schedule, and a `workflow_run` trigger, only from the default branch. The coordinator checks the first week of runs after merge.
