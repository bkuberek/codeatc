# Proposal 0013: macOS CI jobs

- **Status:** proposed
- **Date:** 2026-12-30
- **Builds on:** the CI jobs and failure ledger of proposal 0008 ([deployment.md, "Continuous integration"](../specs/deployment.md#continuous-integration)), the test groups of `scripts/test-packages.sh`, and macOS as a supported machine platform ([deployment.md, "Service units"](../specs/deployment.md#service-units))
- **Affects:** [deployment.md](../specs/deployment.md), [CONTRIBUTING.md](../../CONTRIBUTING.md), `.github/workflows/ci.yml`, `.github/workflows/ci-failures.yml`, `scripts/test-packages.sh`, `Makefile`

**Recommendation in one paragraph.** Every reported macOS-only failure that still failed on `main` was a test bug: a test assumed Linux paths, systemd, Linux terminal limits or a fixture captured on Linux. None was shown to be a product bug, and the load flakes passed on an idle Mac. One failure the deadline had hidden, a repeated scope stop in `internal/daemon/terminal`, is still open. CI runs only on Linux, so nothing stops the next such assumption from landing, and every macOS machine running `atcd` is tested only by whoever happens to run the suite there. The repository is public, so GitHub's macOS runners cost nothing. Add two jobs, `macos (sqlite)` and `macos (terminal)`, that run the system packages and the packages with macOS code on a macOS runner, with the race detector, on every pull request and every push to `main`. They start outside the required `tests` check and feed the failure ledger like any other job. Once they have 30 consecutive green first attempts on `main`, they join `tests`. Postgres and the browser tests stay Linux-only.

## Evidence

Window: reports from workers on two macOS machines between 2026-12-27 and 2026-12-29, each reproduced here on `main` at `2cadfb3` (2026-12-30). The machine was an Intel Core i7 laptop with 8 logical CPUs, macOS 12, Go 1.26.12, tmux 3.7c and Chrome stable. Each package ran alone with `go test -race`, a disposable `HOME`, and no other load. "Test bug" means the test used input or an environment that cannot hold on macOS; "flake" means it raced an event it could have waited for.

| Test or package | Reported | On `main` today | Cause | Class | Outcome |
|---|---|---|---|---|---|
| `cmd/atc-tower`: `TestSetupLeavesAUnitItDidNotWrite`, `TestSetupRefusesTheNameOfALiveMachine` | Fail | **Fail** | Setup picks launchd on macOS. The tests seed systemd unit paths and the fake `systemctl` state, so the console never "runs" and the 30 s readiness wait times out | Test bug | Fixed in X57: the command tests install with systemd on every OS (`setuptest.SystemdHost`) |
| `cmd/atcd`: `TestSetupJoinsInstallsAndTearsDown`, `TestSetupRefusesBeforeItJoins`, `TestSetupReplacesTheUnitOfLabdSetup` | Fail | **Fail** | As above | Test bug | Fixed in X57 |
| `internal/daemon/terminal`: `TestCodexReadOnlyFolders` | Fail | **Fail** | `/tmp` is a symlink to `/private/tmp` on macOS; read folders reach this function as real paths, and the test passed `/tmp/notes` | Test bug | Fixed in X57 |
| `internal/daemon/terminal`: `TestEveryOperationReachesASessionOnTheOldServer` | Fail | **Fail** | The pane ran `cat` on a terminal in canonical mode. macOS caps a canonical input line at `MAX_CANON` (1024 bytes), so the 20 KB paste blocked the typing after it | Test bug | Fixed in X57: the pane leaves canonical mode before anything is typed |
| `internal/daemon/terminal`: whole package hits the deadline | Fail | **Fail** at a 12 min deadline | No hang: the tests are serial and spawn tmux and fake CLIs. With X57's fixes the whole package ran in 1119 s; its Linux CI job takes 223 s. `make test-group` passes `-timeout 20m`; only a bare `go test` uses the 10 min default | Slow | The package gets a macOS job of its own |
| `internal/daemon/terminal`: `TestManagedStopOnlyStopsRecordedPaneScope` | Not reported (the deadline hid it) | **Fail** 2 of 10 runs, idle machine | `Scopes.Stop` runs twice for lane A's scope. The test's fake accepts the second call only because its `Pane` marks a unit alive again whenever it names it. Whether the fake or the second stop is wrong is not settled | Unknown | Open |
| `internal/integration`: `TestSessionsReachTheOwnerWithTheirStateAndALane`, `TestARestartOfTheConsoleLosesNothingAndRepeatsNothing`, `TestAMessageReachesAnIdleSessionThroughItsPaneAndWaitsForABusyOne` | Fail (SQLite and Postgres) | **Fail** (SQLite and Postgres) | The scene's "working" session uses the fixture of the test's OS. The only macOS capture, Claude Code 2.1.332 `working-tool`, has registry status `shell` after a finished turn, and its own golden file says idle. So the session was idle from the start | Test bug | Fixed in X57: the scene uses the Linux capture set on every OS |
| `internal/daemon`: Codex launch waits, old-server Capture | Fail under load | Pass | Load on the reporting machine | Flake | Left to CI7 |
| `internal/console/terminal`: tmux cleanup `ps` deadlines | Fail under load | Pass (140 s) | Load | Flake | Left to CI7 |
| `internal/console/coordinators`: `TestReviewIdleWorkersAreCheckedOnPeriodicTick` | Fail under load | Pass (306 s for the package) | A 1 s poll the test sleeps on | Flake | Left to CI7 |
| `web`: markdown long-URL bound | Fail under load | Pass (482 of 482, beside the integration run) | A wall-clock bound | Flake | Fixed since by X66, a deterministic operation bound |
| browser: `TestRadarCommandCenter/desk-normal-light` | Fail | Pass, Chrome stable | Ctrl-click opens the context menu on macOS | Test bug | Fixed before this proposal (G27): the test Cmd-clicks on macOS |
| browser: `TestRadarPhoneLandscape` native fullscreen | Fail | Pass, all 16 variants, Chrome stable | Not reproduced | Unknown | None |

### What the table shows

1. **The reported failures are platform assumptions in tests.** All five reported failures that still failed shared one shape: the test hard-coded something Linux gives, such as a systemd path, a real `/tmp`, a terminal that takes any line length, or a fixture captured on Linux. Code review on Linux cannot see these, and the Linux jobs pass them.
2. **None was shown to be a product bug.** The macOS code paths (launchd, `ps`-based process tables, polled discovery, `lsof`) behaved as specified in every reported test. The one open failure, the repeated scope stop, needs a decision on whether its fake or the stop is wrong.
3. **Load flakes are not macOS-specific.** The tests that failed only under load passed on an idle macOS machine. They wait on time, and CI7 converts them to condition waits on every platform.
4. **The macOS suite is slow on old hardware, not stuck.** The terminal package is serial and spawns tmux and fake CLIs. A 2016 Intel laptop takes five times the Linux runner's time (1119 s against 223 s), close to `make test-group`'s 20 minutes. That package needs a job of its own on macOS.

## Proposal

### The jobs

`macos (sqlite)` and `macos (terminal)` in `ci.yml`, alike except for their packages:

- **Runner:** `macos-latest` (Apple silicon). Public repositories run them at no cost. Their concurrency comes from the plan's macOS limit, separate from the Linux jobs.
- **Tools:** `actions/setup-go` from `go.mod`, and `brew install tmux`. No Docker: macOS runners cannot run service containers, so the jobs have no Postgres.
- **Packages:** `make test-group GROUP=macos DATABASE=db` (or `GROUP=macos-terminal`) on SQLite (`ATC_TEST_REQUIRE_DATABASE=1`, `ATC_TEST_DATABASE_URL` empty). `scripts/test-packages.sh macos` lists the system packages (tmux, fake CLIs, `atcd`, the console, the demo, setup) and every package with a `_darwin.go` file (today `internal/daemon`, `internal/daemon/localsock`, `internal/discovery/proc`). Unit packages without macOS code run the same Go on both platforms and stay Linux-only.
- **Race detector and deadline:** `-race` and `-timeout 20m`, as in every test group, with a 30-minute job limit. `internal/daemon/terminal` runs alone in `macos (terminal)` (`GROUP=macos-terminal`), and `macos (sqlite)` skips it, as the browser tests got shards.
- **Reports:** the same `go test -json` stream, job summary and artifact as the Linux jobs (`scripts/testreport`), so the ledger reads it unchanged.
- **Browser tests and Postgres:** not in the jobs. The one macOS-specific browser difference (Cmd versus Ctrl) is handled in the test. A weekly scheduled run of the browser package on a macOS runner can be added later if a second one appears.
- **Stress gate:** stays Linux-only. macOS runs of process and browser stress stall often, and the gate's job is to catch races, which the race detector finds on Linux too.

### When they run

On the same events as the Linux test jobs: every pull request, every push to `main`, and by hand. They do not wait on the Linux jobs, and the Linux jobs do not wait on them.

For their first period they are **not** part of `tests`, so they cannot block a merge or a release. They join `tests` once both have 30 consecutive green first attempts on `main`. That needs no change to branch protection, because `tests` stands for the required jobs.

### How failures are triaged

- **Recorded.** `ci-failures.yml` accepts the job names `macos (sqlite)` and `macos (terminal)` and records their failures like any other job's: one `CI failure: <test> in <package>` issue per test, labeled `ci-failure`, `untriaged` and `macos`. A failure on both platforms stays one issue, with a comment per job.
- **Classified.** The triager uses proposal 0008's classes, plus one check first: does the test assume something Linux gives? Look for paths under `/tmp` or `/var` compared without resolving symlinks, systemd or `/proc`, terminal line limits, keyboard modifiers, and fixtures chosen by `runtime.GOOS`. Such a test is fixed to hold on both platforms, as X57 did. It is never skipped on macOS without a quarantine entry.
- **Timing.** A test that fails only because the runner is slower waits on the wrong thing. It gets a condition wait (CI7's rule), never a longer deadline and never a macOS-only timeout.
- **Quarantine.** `scripts/quarantine.txt` takes an optional sixth field, `darwin`, which skips the test in the macOS jobs only. The entry keeps its owner, issue and seven-day expiry. Entries without the field apply everywhere, as today.
- **Product bugs.** A macOS-only product failure is a bug in a supported platform, and is fixed like any other.

## Decisions

1. **Add the jobs.** Recommended: yes, as above. Alternative: no jobs, and a manual macOS run of the system packages before each release. That catches the same bugs later, after they are merged, and depends on someone with a Mac remembering to run it.
2. **Package set.** Recommended: the system packages plus the packages with macOS code. Alternative: the whole module. The unit packages run the same Go on both platforms, so this adds minutes and catches little.
3. **Required after the trial.** Recommended: join `tests` after 30 consecutive green first attempts on `main`. Alternative: stay advisory for good. The ledger still records its failures, but nothing stops a macOS regression from releasing.
4. **Platform quarantine.** Recommended: the optional `darwin` field. Alternative: one quarantine for all platforms, which would skip a macOS-only failure on Linux too and lose coverage there.

## Not in this proposal

- Converting the load flakes above to condition waits: that is CI7's work.
- Postgres on macOS, and macOS browser runs on every pull request.
- Windows: no machine runs `atcd` on Windows.
