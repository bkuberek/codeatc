# CI10 A package hang opens one ledger issue

Branch `ci/ci10-ledger-one-issue-per-hang`. Specs: deployment.md ("Continuous integration", Test reports; "CI failure ledger").

## Scope

A package that fails by a timeout or a panic with tests still running is one failure in the CI failure ledger, not one per running test. A nightly soak hang had opened three issues for three tests of one package, and triage closed two as duplicates by hand while the release gate held on each.

## Decisions

**One failure for the hang, titled by the first valid listed test.** `failures.jq` now separates the tests that reported `fail` (each keeps its own issue) from those whose last action is `run` or `cont` in a failed package. The latter become one entry per package. The title is the first test the panic lists under `running tests:` that is one of those tests (Go sorts the list by name), or the one test when only one was running and the panic lists none, or `(timeout)`. The body gains a row, "Running when the package failed", with each running test and the duration the panic gives it, longest first. A test name appears in the row only when the stream shows that test running, so a name the output invents is ignored; both it and the duration are validated like every other name before they reach an issue.

Invalid running names are dropped before title selection and output collection, with only their count in the summary, so one unusual subtest cannot suppress the hang. If no valid test can name the hang, `(timeout)` is retained; this literal also covers panics. Known durations sort numerically, longest first; unknown durations follow, with ties by name.

**The output is the hang's.** `output.jq` collects the output of every running test of the hang, in stream order, into the one entry; the existing 60-line, 6,000-character bound applies.

**A failed build is still `(package)`; a package with a hang is not.** The `(package)` entry exists only for a failed package with no failed or running test.

**Guards unchanged.** Fork runs, the 20-issue cap, artifact size limits, extraction of one member to standard output, the strict name patterns, fencing and the body bound are untouched. The new fields come from the same checked stream through `jq`, reach the shell only inside `failures.jsonl`, and are matched against `[A-Za-z0-9._~/-]`-style patterns (names) and `[0-9.hms]{1,30}` (durations) before use.

## Verification

- `go test -race ./scripts/testreport/`: passed. New: `TestLedgerOneIssuePerHang` replays `testdata/parallel-timeout.jsonl`, captured from a real `go test -json -timeout 1s` run with a failing test, a passing parallel test and two hanging parallel tests: two issues (the failed test and the hang naming both running tests). Further cases: a stable alphabetical title with duration-sorted body, invalid running names and title fallback, `(timeout)` with no list and a repeat of it commenting on the same issue, a hostile name in the list, and a failed build beside a hang. It failed against the previous ledger (every subtest but none of the guards).
- Stress gate: the new and neighbouring ledger tests, 20 runs with `-race` on one CPU under load: passed. actionlint 1.7.12 with shellcheck 0.12.0 on `ci-failures.yml`, golangci-lint 2.15.0 and `make hygiene`: passed.

Review fixes: verified the full `scripts/testreport` and `scripts/quarantine` packages with `-race`; `TestLedgerOneIssuePerHang` passed 20 repetitions with `-race` on two CPUs beside two busy loops. actionlint 1.7.12 with ShellCheck 0.12.0 and repository lint passed. The regression cases separate alphabetical title order from numeric duration order and exercise invalid members, invalid listed titles, multiple valid fallback names and no valid names.
