# CI1 CI failure ledger

Branch `ci/failure-ledger`. Specs: deployment.md ("Continuous integration", "CI failure ledger"), CONTRIBUTING.md ("CI jobs"). Step 1 of the rollout of proposal 0008, "Testing, CI and releases" ("Flakes", "Rollout").

## Scope

- `scripts/testreport`, a small command with no dependencies, runs `go test -json`, writes the stream to a file, prints what `go test` alone would (each package's result and the output of failed tests only), and writes a summary of the failed and the 10 slowest top-level tests to the log and to `$GITHUB_STEP_SUMMARY`. It exits with `go test`'s status.
- `make test-group` and `make test-browser` use it when `TEST_JSON` is set; without it they run `go test` as before.
- In `ci.yml`, each `unit`, `system` and `browser` job sets `TEST_JSON` and `TEST_TITLE`, and uploads the stream as `go-test-json-<group>-<none|sqlite|postgres>-attempt-<n>` (30 days), also when the job fails. Their checkouts no longer keep the token (`persist-credentials: false`), since these jobs now upload artifacts.
- `.github/workflows/ci-failures.yml` runs on each failed, timed-out or cancelled CI run, on any branch. Fork runs get a summary only and stop before jobs, artifacts, labels or issue writes; same-repository runs open one issue per failed test, or comments on the open one. It checks out no code; it uses `gh` and `jq` only.

Quarantine, branch rules, the stress job and the release gate are later steps of the rollout.

## Decisions

- **What counts as a failed test.** The innermost failure: a parent test fails when a subtest does, and only the subtest is recorded. A test still running (last action `run` or `cont`, never `pause`) when its package failed (a timeout or a panic: `go test -json` gives it no `fail` event) failed. A package that failed with no test failed or running, as a failed build does, is one failure named `(package)`. `testreport` and the ledger apply the same rule.
- **One issue per test, across jobs.** The issue's key is its title, `CI failure: <test> in <package>`, among the open issues labeled `ci-failure`. A test that failed in several jobs of one run (on SQLite and Postgres, say) gets one issue or comment that lists each job. A closed issue is a fixed failure, so a later failure opens a new issue.
- **The artifact names the job and the attempt.** Upload does not allow a second artifact of the same name in a run, so a rerun's attempt number is part of the name. The ledger maps a failed job named `<group> (<database>)` to its artifact of the attempt that completed. The jobs API lists a job that a rerun carried over under the new attempt too; since its artifact carries the attempt that ran it, its failure is recorded once.
- **No concurrency group.** GitHub keeps one pending run per group and cancels the others, which would lose records. Two failed runs that finish together can open two issues for one test; triage closes one.
- **Limits.** At most 20 tests per run get an issue or comment, 60 lines (6,000 characters) of output per job, 256 MiB read from an artifact, with an API size check before download. Job IDs are deduplicated. Complete job sections are retained up to 58,000 UTF-8 bytes, leaving room for the issue header and omission notice under a 60,000-byte body cap; fences are never truncated. A failed issue/comment write is reported per test, later tests are still processed, and the workflow exits nonzero afterward.
- **Fork guard.** A run whose head repository differs from this repository (including a missing or malformed name) receives a summary only, with no label, issue or comment writes. The guard runs immediately after reading the run metadata. Forks cannot add evidence to existing ledger issues.
- **Timeout uploads.** Upload steps use `always()`, not `!cancelled()`: GitHub documents a job timeout as cancellation and `always()` as true even after cancellation. Both the workflow and job filters accept `failure`, `timed_out` and `cancelled`; uploads remain best-effort before forced termination. deployment.md links the documented semantics; a live GitHub job-timeout run was not performed for this revision.
- **Untrusted input.** Everything read from the run (job and artifact names, branch, test names, output) can come from a fork's pull request. Values reach the shell through environment variables and files only, names must match strict patterns, the output is fenced with a fence longer than any backtick run in it and stripped of control characters and bidi overrides/isolates, and the token can only read Actions and write issues. deployment.md states the boundary.

## Tests

Review corrections:

- `go test -race ./scripts/testreport`: passes. Paused top-level tests and a paused child are excluded while their parent hangs; a resumed parallel hang is still counted. Both the Go parser and the workflow jq are checked against real Go 1.26.12 timeout streams (capture recipe in `scripts/testreport/testdata/README.md`).
- The actual workflow shell runs against a fake `gh` with no token/network. Fork, missing and malformed head repositories make exactly one API read and no writes; timeout fixtures produce only `TestHang` for each unsuccessful conclusion. Create and comment failures (HTTP 422 fixture) leave later tests recorded, report the missing record and exit nonzero. Duplicate job IDs, oversized pre-download rejection, complete fences, bounded bodies, bidi/ANSI removal and hostile names are covered.
- `actionlint` with `shellcheck` on both changed workflows: passes. The existing `export XDG_RUNTIME_DIR=$(id ...)` declaration was split from its assignment to expose command failure to the shell.
- Stress gate: `scripts/stress.sh -run '.*' ./scripts/testreport` passed 280 top-level test runs (20 per test, 457 seconds), compiled with `-race` under two CPU busy loops. The subsequently added hostile-input case passed a separate 20 race-enabled runs under the same load (30 seconds). macOS has no `taskset`, so both gates used the script's documented all-CPU fallback.
- `make hygiene`: passes (generic rules; no private denylist configured).
- Broad database/full-suite and Node reruns were waived for these script/workflow corrections; CI covers them. The initial Node run passed 329 of 330, with only the unchanged Markdown bounded-time assertion exceeding two seconds under compilation/load. The initial full SQLite run was stopped after the waiver, not counted as a pass. No database or UI code changed.
- Installed `golangci-lint` 2.15.0 on the changed package: passes. `mise x golangci-lint@2.15.0 -- make lint` cannot install because of artifact-attestation/TUF verification failure; no verification bypass was used. Installed 2.15.0 `make lint` reports only the unchanged macOS-specific unused `nolint:unconvert` in `internal/daemon/resources.go`.

Original implementation evidence:

- `go test -race ./scripts/testreport/`: the output of a failed test is printed and a passing test's is not; the innermost failure is counted; a timeout counts the running test; a failed build counts the package; the 10 slowest top-level tests are listed; a non-JSON line is printed; the exit status and the stream pass through (a real `sh` child). Stress gate: `TestRunKeepsTheStreamAndTheExitStatus` and `TestRunReportsACommandThatCannotStart` 20 runs under load.
- The ledger script against a fake `gh` and hostile fixtures: a test name with a backtick and `$(...)` was skipped, a branch name with a backtick was withheld, output with a four-backtick run and an ANSI escape stayed inside a five-backtick fence, a failure in `unit (sqlite)` and `unit (postgres)` opened one issue, a second pass commented on it, a non-test job and a job whose report showed no failure were listed in the summary only.
- `actionlint` with `shellcheck` on `ci-failures.yml`: clean.
- On GitHub, on a throwaway branch with this change, one deliberately failing test in a package that runs on both databases, and a temporary `workflow_dispatch` input (a run ID and attempt) on the ledger, since `workflow_run` runs only the default branch's copy:
  - A manual CI run failed `unit (sqlite)` and `unit (postgres)` only. The ledger opened exactly one issue, labeled `ci-failure` and `untriaged`, with the test, its package, and per job the job, database, branch, event, commit, run and the end of the output; it created the two labels.
  - "Re-run failed jobs" failed the same test again (attempt 2). The ledger added a comment to the same issue and opened none.
  - With the test removed, a run whose rerun passed: the ledger read no failed job and wrote nothing.
  - Each ledger run had only its own step: no checkout.
  - Each of the 8 test jobs printed its step summary to the log (a throwaway-only line), each with its 10 slowest tests.
  - The throwaway branch and the test issue were deleted; the labels stay.
- `golangci-lint` 2.15.0 (`make lint`), `make hygiene`, `node --test web/app/*.test.js`. The full suite on SQLite and Postgres ran in the CI runs above on Linux; locally on macOS, the setup tests of `cmd/atcd` and others fail on `main` as well.

## Not done

- The temporary `workflow_dispatch` input was removed: the workflow runs only on `workflow_run`, once it is on the default branch.
- Review NIT 2 (quadratic leaf selection) is deferred as requested; NIT 3 (linking a closed issue) is deferred because the lookup and safe body integration need more than a one- or two-line change.
- Quarantine, triage labels `bug` and `flake`, and the release gate are later steps of the rollout.
