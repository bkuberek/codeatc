# CI2 Test quarantine with a seven-day expiry

Branch `ci/quarantine`. Specs: deployment.md ("Continuous integration", "Test quarantine"). Implements rollout step 2 of proposal 0008 only.

## Scope

Add the initially empty `scripts/quarantine.txt` list, required-job `-skip` selection in `make test-group` and `make test-browser`, and independent, non-required SQLite and Postgres quarantine jobs. Each entry names a module-relative package, exact top-level test, repository issue number, GitHub owner and UTC expiry. Expiry includes today through seven days ahead; whole packages and test patterns are refused.

Lint validates the policy and existing enabled test source. CI also requires each issue to carry `flake`, not `bug`, using the default read token; no additional credential is needed. The CI1 ledger recognizes quarantine job names and consumes their JSON artifacts. CONTRIBUTING.md documents the contributor workflow.

## Decisions

- Review fix: use a stdlib-only Go command in `scripts/quarantine`, next to `scripts/testreport`, rather than introducing Python as another required runtime. The Makefile, package-check script and CI invoke `go run ./scripts/quarantine`; the Python files and toolchain requirement are removed. The new package is automatically classified as `unit none`, so its tests run in the ordinary required unit job rather than a separate Python lint step.
- Source discovery uses `go list` with browser tags when needed, excludes synthetic test-main packages, and parses enabled test declarations with Go's parser without executing a binary or `TestMain`. Issue-label checks keep `gh api` with CI's default read token.
- Required packages are grouped by their exact anchored skip expression: another package's identically named test still runs. Quarantine uses anchored `-run` expressions and browser tags only for the browser package. Packages that do not use the store run once; store and browser tests run on both backends.
- One test reporter surrounds the selector so multiple commands retain one JSON stream. Failure in one group does not suppress the others, and the selector preserves a nonzero result.
- Quarantine jobs are outside the required `tests` aggregate, without `continue-on-error`, because CI1 needs a failed workflow conclusion to record their failures. Until rollout step 5 replaces release selection, such a failure still blocks the current release trigger. This transitional behavior is documented rather than expanding CI2 into the release gate.

## Tests

- `go test -race ./scripts/quarantine/`: all 14 ported cases pass. They cover empty lists, inclusive date boundaries, expired and overly distant dates, missing issues and owners, duplicates, nonexistent tests, commented-out declarations, issue labels, package-exact selection, browser tags, continued execution after failure and backend selection.
- `go test -race -count=20 ./scripts/quarantine/`: passes. The repository stress gate also passes: `scripts/stress.sh -run '^Test' ./scripts/quarantine`, 280 top-level test runs with the race detector beside two CPU loaders. This macOS worker has no `taskset`; the gate uses all CPUs as documented.
- A disposable `example/repo` fixture reran the actual Makefile targets and Go selector with real `go test -race -json`. A listed test was absent from required group and browser runs, present in quarantine, while a same-named test in a second package and a prefix-neighbor test still ran. The combined quarantine JSON retained both packages. With an empty list, every required fixture test ran and quarantine ran none. JSON assertions checked each exact set of executed tests.
- Real repository `make lint` invocations with an entry dated yesterday and an entry naming no test both failed with exit 2 and the expected diagnostic. Temporary entries were restored; no test is actually quarantined by this change.
- `scripts/test-packages.sh check`: passes and places both `scripts/quarantine` and `scripts/testreport` in `unit none`.
- `go test -race ./scripts/testreport/`: passes, including tests that assert on the ledger workflow.
- `actionlint .github/workflows/ci.yml .github/workflows/ci-failures.yml` and `shellcheck scripts/test-packages.sh`: pass.
- Installed golangci-lint 2.15.0 reports zero issues for `GOOS=linux CGO_ENABLED=0 golangci-lint run ./...`, with native `scripts/test-packages.sh check` run separately. A cross-target `GOOS=linux make lint` cannot execute the Go helper on macOS (exec format error), so the native helper check and Linux-target static analysis are separate commands.
- Go commands use the installed mise Go 1.26.12 under a disposable HOME and the local module/build caches. The prescribed Linux executable and cache paths are absent on this macOS worker; no remote execution was used.
- `make hygiene`: passes before and after the amended commit (exit 0).
- No product package, store, UI, real-process test, timer or browser interaction was changed. No database server or browser screenshot is needed. No web files changed.

## Not done

No test is quarantined without a triaged flake issue. No release-gate, stress-job, nightly-soak or browser-sharding changes; those are separate rollout steps. Rollback is limited to the quarantine selector/list/tests, Make targets, workflow integration and accompanying documentation.
