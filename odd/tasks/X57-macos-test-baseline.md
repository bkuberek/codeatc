# X57 macOS test baseline

Branch `test/x57-macos-baseline`. Specs: deployment.md ("Tests", "Continuous integration"). Proposal: [0013, a macOS CI job](../../docs/proposals/0013-macos-ci.md).

## Scope

Tests that pass in CI on Linux were reported failing on macOS machines that run `atcd`. This task reproduces each report on `main` on a macOS machine, fixes the ones that are bugs in tests, and proposes a macOS CI job for the owner's decision. Timing flakes that appear only under load are left to CI7, which converts sleeps to condition waits.

Fixed, all test-only:

- **Setup command tests** (`cmd/atc-tower`, `cmd/atcd`). Setup picks launchd on macOS, but these tests seed systemd unit paths and rely on the fake `systemctl` to run the console. Each command now gets its host through `newHost`, as it gets its binary through `selfPath`. Its sandbox replaces `newHost` with `setuptest.SystemdHost`, which is `setup.NewHost` with systemd on every OS. The launchd path stays covered by its calls and plists in `internal/setup`.
- **`TestCodexReadOnlyFolders`**. Read folders reach `codexReadOnlyFolders` as real paths, and `/tmp` is `/private/tmp` on macOS. The test now resolves `/tmp` before it builds the folder.
- **`TestEveryOperationReachesASessionOnTheOldServer`**. The panes of `twoServers` ran `cat` on a terminal in canonical mode, and macOS caps a canonical line at `MAX_CANON` (1024 bytes). The 20 KB paste then blocked the typing after it. The panes now run `stty -icanon`, and the helper waits on a `tmux wait-for` channel before anything is typed.
- **`internal/integration` scene** (`TestSessionsReachTheOwnerWithTheirStateAndALane`, `TestARestartOfTheConsoleLosesNothingAndRepeatsNothing`, `TestAMessageReachesAnIdleSessionThroughItsPaneAndWaitsForABusyOne`). The "working" session used the `working-tool` fixture of the test's OS. The macOS capture (Claude Code 2.1.332) has registry status `shell` after a finished turn, and its own golden file says idle. The scene now uses the Linux capture set on every OS: `workingFixture`, and the waiting and Codex cases from the same set. The usage tests register the working session's checkout as a project, and each OS's captures share one checkout, so the three cases must come from one set. `layClaude` already writes `procStart` in the local form.

## Decisions

- The command tests of setup install with systemd on every OS instead of branching on `runtime.GOOS`. The fake `systemctl` is the only fake that runs units, and these tests need a running console and `atcd`. deployment.md ("Tests") says so.
- A macOS CI job is proposed, not added. The owner decides it in proposal 0013.

## Tests

On a macOS machine (Intel, 8 logical CPUs, macOS 12, Go 1.26.12, tmux 3.7c), each with a disposable `HOME`:

- Baseline on `main` `2cadfb3`, results in proposal 0013's table. Still failing: the five setup tests, the two terminal tests, the terminal package at a 12-minute deadline (serial tests, no hang), and the three integration tests on SQLite and Postgres. Passing: `internal/daemon`, `internal/console/terminal`, `internal/console/coordinators`, `node --test web/app/*.test.js` (482), and in Chrome stable `TestRadarCommandCenter` and `TestRadarPhoneLandscape`.
- With the fixes, whole packages with `go test -race -timeout 20m`: `cmd/atc-tower`, `cmd/atcd` and `internal/setup/...` pass. `internal/integration` passes on SQLite (395 s) and Postgres (233 s). `internal/daemon/terminal` ran in 1119 s; everything passed except `TestManagedStopOnlyStopsRecordedPaneScope` (see Not done).
- `golangci-lint run` on the changed packages: 0 issues.
- Stress gate on macOS (`scripts/stress.sh`, no `taskset`, loaders on every CPU, `-race`): 20 runs each of `TestEveryOperationReachesASessionOnTheOldServer`, `TestTheNewServerWinsAName`, `TestCodexReadOnlyFolders`, the three `cmd/atcd` setup tests and five `cmd/atc-tower` setup tests, 220 runs, all passed. The integration tests that use the scene are left to the Linux stress gate.

## Not done

- `TestManagedStopOnlyStopsRecordedPaneScope` (`internal/daemon/terminal`), which the package deadline had hidden, failed 2 of 10 runs on an idle macOS machine. `Scopes.Stop` runs twice for lane A's scope. The test's fake accepts the second call only because its `Pane` marks a unit alive again whenever it names it. Whether the fake or the second stop is wrong needs a decision, so it is left open.
- Load-only flakes in `internal/daemon`, `internal/console/terminal` and `internal/console/coordinators`: left to CI7.
- The macOS job itself: waits on proposal 0013.

## Review fix

The review asked for the stress gate on the integration tests that use the changed scene (discovery, lanes, usage and the messaging pane test). The coordinator ran it on Linux: 8 tests, 20 runs each with -race under load, 160 runs passed on SQLite and 160 on Postgres 16. The second review point (a stop racing the start watch in `internal/daemon/terminal`) is real in the product, not only in the fake, and is fixed under X80.
