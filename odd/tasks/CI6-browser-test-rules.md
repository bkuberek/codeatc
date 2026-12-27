# CI6 Browser test rules

Branch `test/browser-rules`. Specs: console-api.md ("Tests of the UI"), deployment.md ("Continuous integration"). Proposal: 0008, rollout step 6.

## Scope

Consolidate browser predicate waits in `wait_test.go`, make the seeded world the default, and split the browser CI job into two shards per database. Product behavior is unchanged.

## Decisions

The shared `poll` action accepts app-signal predicates before its DOM predicate. Existing live-event counters and the Settings current-section marker supply signals where available. It observes main-document navigation to cancel an obsolete Chrome poll, retries execution-context replacement, and rechecks app signals in the replacement document within one 30-second guard. Failure diagnostics name the condition and include the hash, DOM text, open dialogs, current Settings section, scroll state, panel positions, and the last predicate value. Each invocation keeps its own diagnostic state so an abandoned page-side poll cannot overwrite another wait's result.

Every browser world uses the existing fixed ULID generator by default. World options can still override it. The full-screen input check uses the shared predicate wait for a stable, hittable button and then waits for entry after one trusted input.

The two browser shards use a stable hash of Go's discovered top-level test names. Measured local workloads are balanced on both databases, and adding a test does not change existing tests' assignments. Shard 2 runs that discovered named set with `-run`; shard 1 runs everything else with `-skip` of that set. A future test absent from the set therefore still runs in shard 1. This covers every test exactly once without a complete test-name list. `make test-browser` still runs the whole package; `BROWSER_SHARD=1` or `2` selects one shard. Discovery uses the same race build as execution, avoiding separate normal and race compilations. The aggregate `tests` check still depends on the browser matrix. CI runs on branch pushes as well as pull requests so shard timing can be verified before opening a pull request.

`TestTheRadarDrawsAThousandBlips` remains the one known exception to the no-elapsed-time rule. Its existing performance contract is unchanged; deciding whether to move its budget to the nightly job or keep it as an explicit benchmark belongs to the nightly-soak rollout.

The loaded run exposed an inbox card-identity failure in `TestTheOverrideDialogAndTheInboxInABrowser`. The inbox contract explicitly keeps cards for messages that did not change. Retain its existing identity assertion and report the failure as X30 for separate product triage; CI6 does not change product behavior or relax that contract.

A loaded sign-in-panel run exposed a stale protocol node when a live account refresh replaced the Codex card between selector lookup and activation. All scripted activations now use one shared browser-side resolve-and-click helper, installed by the test evaluator without replacing any DOM or application method. Protocol-based button actions resolve, check visibility and hit testing, focus, and activate in one browser task through the shared poll. Native fullscreen and sandbox-navigation gestures remain native through explicit helper paths. The dialog, privacy, provider result, and cancellation assertions remain unchanged.

## Tests

- `node --test web/app/*.test.js`: 330 passed.
- `mise x golangci-lint@2.15.0 -- make lint`: no issues.
- `go test -race ./...`: passed on SQLite and tmpfs Postgres with the installed shellcheck binary first on `PATH`.
- `go test -race -tags browser ./internal/integration/browser/`: full suite passed on SQLite and tmpfs Postgres with the headless shell.
- `TestBrowserWaitAcrossNavigation`: passed with the headless shell and Chrome Stable, including signal ordering, cancellation, navigation, and diagnostic assertions. The navigation-event restart also passed 100 consecutive Chrome Stable runs with `-race` on two loaded CPUs.
- The integration validation below covers the rebase onto the reporting, quarantine, and release-gate changes; it does not repeat the full Go suite locally.

A throwaway `TestCI6ShardProbe` was added, executed through both actual Makefile shard commands, and removed. It ran zero times in shard 1 and once in shard 2. The discovered inventories cover every test with no overlap, and name-based assignment leaves existing tests in place when the probe is added.

## Integration with reporting, quarantine, and the release gate

Rebase the single CI6 commit onto the main branch containing CI1, CI2, and CI5. Every browser shard retains the report wrapper and uploads `go-test-json-browser-<backend>-shard-<1|2>-attempt-<n>`. The ledger accepts the four shard job names and selects the matching artifact without changing the database identity. Existing unsharded job names remain supported for older runs.

The quarantine selector merges an existing `-skip REGEX` or `-skip=REGEX` with the package's anchored quarantine regex using `|`. This preserves shard 1's complement and excludes quarantined tests from both shards. The required `tests` aggregate still depends on the whole browser matrix, all Go jobs, and the pull-request stress gate; quarantine jobs remain independent. The final rebase preserves CI4's stress job and aggregate unchanged, including `needs: [go, browser, stress]`. Release selection still checks `tests`, `lint`, `hygiene`, and `setup-local`.

Integration checks:

- Throwaway `TestCI6ShardProbe` ran only in shard 2; `TestCI6ShardProbeAlpha` ran only in shard 1, through the actual Makefile and report wrapper. The inventories contained 32 and 27 top-level runs with no overlap.
- Temporary quarantine entries for both probes produced zero probe runs in either shard and preserved every other test's assignment. The temporary source and entries were removed.
- `go test -race ./scripts/quarantine/ ./scripts/testreport/` and `go test -race ./scripts/`: passed, including all four ledger job/artifact combinations and both skip flag spellings.
- `scripts/stress.sh -run '^TestLedgerRecognizesBrowserShardReports$' ./scripts/testreport`: 20 consecutive runs passed with the race detector under CPU load.
- `scripts/test-packages.sh check`, actionlint with shellcheck, golangci-lint 2.15.0, and `node --test scripts/release-candidate.test.cjs`: passed.

The integration dispatch, run `52058223261` on the pre-CI4-rebase commit, passed all 16 jobs: the six unit/system jobs, four browser shards, both quarantine jobs, `tests`, `lint`, `hygiene`, and `setup-local`. All 12 JSON artifacts were present, including each `go-test-json-browser-<sqlite|postgres>-shard-<1|2>-attempt-1` artifact. Local full browser package runs were stopped in favor of this CI proof; the disposable database and owned test processes were cleaned up.

## Not done

No product fixes. The later proposal steps own sleep linting, clock changes, and nightly soak.
