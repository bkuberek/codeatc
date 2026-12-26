# X22 CI reliability

Branch `ci/reliability`. Specs: deployment.md ("Continuous integration", new; "Database migrations"), data-model.md ("Tests"), architecture.md (the `scripts/` line), files.md ("Limits": when a request stops being in flight), console-api.md (project Settings: what positions the page).

## Scope

Make CI dependable: find every recent red run, fix each remaining flaky test at its cause, split the suite into jobs that fail and are rerun on their own, and add a stress gate that runs a branch's new and changed tests many times under CPU load before they merge. Tests that only exist on a release branch are fixed there by the tasks that added them; this task inventories them.

## Inventory

Every failed job of the CI workflow from its first run (2026-12-23) to 2026-12-26: 33 failed jobs in 23 runs (first attempts later rerun green included), on `main`, `release/*` and feature branches. No failure was infrastructure: no runner, network or service-container fault.

| Test | Failed jobs | Branches (runs) | Class | Cause | Fixed by |
|---|---:|---|---|---|---|
| `TestRadarPhoneLandscape` (browser) | 9 | release/v0.15.1 ×6, main, release/v0.15.0 (51867104547, 51868103180, 51868481813, 51872178707, 51853863569) | Timing flake, and a test bug | One variant: a relayout moved the Full screen button between the press and the release. All variants on v0.15.1: an interim test change used a DevTools user gesture that Chrome stable refuses | X14 and X15 (trusted input, one remeasured retry); the interim change was reverted |
| `TestTheDemoStartsAndStopsCleanly` (demo) | 4 | feat/demo ×2, main ×2 (51236005306, 51857089938, 51883163679) | Real bugs | Three: seeding 30 days of usage one row a statement took over 3 minutes under the race detector; SQLite contention from refreshing owner sessions under the events lock (503 "the database could not answer"); a data race reading an actor's hello | D3 (`b84a3e53`), X13 (`3901e1a7`), X18 (`75bac574`) |
| `TestOwnerBlockersOnTheWorkPage` (browser) | 3 | feat/owner-blockers, main, release/v0.12.0 (51472997721, 51480710492, 51689758739) | Timing flake and a real bug | A viewport inherited another's cached snapshot; a project hub was published before its first read, so a second subscriber could join it empty | `8a947b6e`, X1 (`121ab95e`), X12 (`2bcd5be4`) |
| `TestAdoptAndReleaseAStandingRole` (coordinators) | 3 | main ×3 (51256040216, 51392397614, 51392421027) | Timing flake | The owner's notice is stored after the transaction that clears the role commits; the test read it in between | `216b1ea5` |
| `TestABrowsedHTMLFileCannotActAsTheOwner` (browser) | 2 | feat/machine-worker-cap, release/v0.12.0 (51440403188, 51689758739) | Timing flake | The probe navigated away 1.5 s after writing its results, sometimes before the test read them | X1 |
| `TestTheWorkViewInABrowser/desk` (browser) | 2 | release/v0.10.0 (51509180717) | Real bug | A settings deep link lost its section when the layout moved under it | `4c14ff47` |
| `TestTheWorkViewInABrowser/desk` (browser) | 0 | Found here, 1 in 20 loaded runs on main | Timing flake | See [Fixes](#fixes) | This task |
| `TestTheWorkViewInABrowser/wide` (browser) | 0 | Found here, 1 in 20 loaded runs after merging v0.17.0 | Real bug | See [Fixes](#fixes) | This task |
| `TestTheResourcesRouteAnswersFromTheRing` (metrics) | 2 | release/v0.15.1 (51864823465) | Real bug | A read route ran a write: the owner-session refresh, with its advisory lock | X13 (`3901e1a7`) |
| `TestYouTrackSettings/phone` (browser) | 1 | release/v0.14.0 (51838891951) | Timing flake | An evaluation raced a reload that replaced the page's execution context | X12 |
| `TestFailingRoutesAreRetriedAndThenRefused` (delivery) | 1 | release/v0.12.0 (51689758739) | Timing flake | A 120 ms scaled retry window | X1 (a controlled clock) |
| `TestTheSignInDelay` (console) | 1 | feat/terminal-upload (51426208178) | Timing flake | An elapsed-time assertion | X1 |
| `TestSendToEachAddress` (schedules) | 1 | feat/demo (51236005306) | Timing flake | The rig's timer loop fired the schedule the test was about to fire | D3 (`b84a3e53`) |
| `TestADeadPaneIsClosedAfterItsTimeAndItsWorktreeCleaned` (daemon/terminal) | 1 | main (51401365001) | Real bug | The reaper and the start watch both clean the worktree of a launch that dies at start: two `worktree_removed` events, and the test waits for one | X20, on release/v0.16.0 (the reaper leaves a launch in its start watch alone) |
| `TestAPaneRelayFindsTheSessionAfterARenameAndSurvivesOne` (daemon/terminal) | 1 | chore/funding (51387963155) | Timing flake | See [Fixes](#fixes) | This task |
| `TestRadarClickPinsSelection/phone-sessions` (browser) | 2 | ci/reliability (51976994697), main after v0.17.1 (51996700016) | Timing flake (random data) | See [Fixes](#fixes) | This task |
| `TestAZombieSessionEnds` (discovery) | 1 | release/v0.16.0 (51972312802) | Timing flake | `waitZombie` checks only the leader's state; the fake agent is a multi-threaded Go binary, and after SIGKILL a thread can still run while the leader is a zombie, which discovery rightly reads as running. Measured: right after the wait, the probe said "alive" 7 times in 50 on four loaded CPUs | The X20 task, on release/v0.16.0 |
| `TestATestServersPanesCarryTheTestRunMarker` (tmuxtest) | 1 | release/v0.16.0 (51979622440) | Timing flake | Not investigated here | The X17 task, on release/v0.16.0 |
| `TestACLIThatDiesInItsStartWatchIsReportedOnlyAsALaunchFailure` (daemon/terminal) | 0 | release/v0.16.0, reported outside CI | Timing flake | Not investigated here | The X20 task |
| `TestARelayAnswersFromTheRegistryOnly` (daemon/browse) | 1 | ci/reliability (51987469952) | Real bug | See [Fixes](#fixes) | This task |
| `TestSendCommandUsesTypedBytesAndARealEnter` (tmux) | 0 | Another machine, outside CI | Unknown | Seen once at extreme load (load average about 28) on another machine; no log was kept. Not reproduced in 35 loaded runs here (20 on two CPUs beside two busy loops, 15 on one CPU beside three), about 3 s a subtest against its 15 s guard | Open: the output is kept the next time it fails |
| `TestAWorkerKilledFromOutsideIsReportedWithItsSignalAndWorktree` (daemon/terminal) | 0 | Another machine at load average about 24; here 1 in 20 loaded runs | Timing flake | See [Fixes](#fixes) | This task |
| `TestRealTmuxOneWorkerExitEndsOnlyItsLane` (discovery), `TestServeMigratesListensAndStopsOnItsContext` and `TestServeSettlesTheTimeZone` (console), `TestASignInThroughTheConsoleSignsTheProviderIn` (logins) | 0 | Another machine at load average about 24, in full SQLite runs; the last also 1 in 15 there on main | Unknown | Not reproduced here: 20 loaded runs each, the sign-in test 50; no log was kept | Open |
| Data race in `internal/demo` | (with the demo row) | main (51883163679) | Real bug | See the demo row | X18 |
| `hygiene` | 3 | chore/funding, docs/readme-homebrew, feat/machine-worker-cap | Real | Denylisted text in new files, fixed before merge | Each branch |

## Fixes

**`TestAPaneRelayFindsTheSessionAfterARenameAndSurvivesOne`.** After the second input the test awaited its ack, then a screen showing the echoed line. `await` drops every frame it is not waiting for, and the relay sends a screen only when it changes: when the echoed screen came before the ack, the test dropped it and waited 10 s for a screen that would never come again. A new helper, `awaitEach`, reads frames until each expected one has come, in any order. Regression control: a temporary overlay that sends the ack 1 s late made the old test fail 3 times in 3 with CI's message, and the new one pass.

**`TestRadarClickPinsSelection`.** The radar places a blip at an angle the hash of its ID fixes, and the sessions' lane IDs were random. The test needs two blips 45 px apart; a Monte Carlo over the real page's geometry found none in 1% of runs on a phone and 0.25% on a desk, about 2.5% of CI runs. The world of this test now takes a store ID generator that gives the same ULIDs in every run (a fixed time plus a counter, mixed into the entropy so neighbouring IDs do not hash to neighbouring angles); the chosen blips are 72 px apart on a desk and 275 px on a phone. A geometry with no two blips apart fails with the points instead of a JavaScript `TypeError`.

**`TestTheWorkViewInABrowser`.** The test sets the project's autonomy twice, then opens Settings and clicks Test connection. On a loaded host, with the page's CPU throttled 4×, the two `project.autonomy_changed` events reached the page after Settings subscribed to `project.*`: its refresh rebuilt the form under the running test, whose result went into the replaced node. The test now counts those events with `LabLive.subscribe` and waits for both before it leaves the Work page. Regression control: a page script that held the two events until the click and slowed the test's response by 2 s made the old test fail in all four viewports with `waiting for .tracker-seen`, as in the loaded run. With the events 4 s late the new test passes.

**`TestTheWorkViewInABrowser`, again: Settings jumped back to the linked section.** Every rebuild of project Settings (a live `project.*` event, the fallback poll, Save, Discard) positioned the page at the section its `?section=` names. The test saved a limit, scrolled to the top, and its own late `project.updated` event rebuilt the page and scrolled it back to Limits; an owner saw the same jump on any background project event. As the owner chose, only opening a deep link or a section link positions the page now: Settings remembers the section asked for until the page reaches it, a rebuild before that positions it, and a later rebuild keeps the owner's scroll and highlighted section (console-api.md). The test checks it: scrolled into the middle of a panel, a refresh leaves the page where it was, which fails on the old code in every viewport. The test also waits, after a section link and before scrolling, until the page has settled (a section of its navigation is current), as an owner cannot act within those few frames. Rebuilding the whole form on every event, which drops transient state such as a Test connection result, is left to a later task.

**`TestAWorkerKilledFromOutsideIsReportedWithItsSignalAndWorktree`.** `atcd` journals a killed worker's exit report, then logs the end; the test checked the log as soon as the report's event arrived, and once in 20 loaded runs the line was not written yet. It now waits for the line. Regression control: a 300 ms pause between the journal and the log made the old test fail 3 times in 3 and the new one pass; the new one then passed 50 loaded runs.

**`TestARelayAnswersFromTheRegistryOnly` and the files relay.** `atcd` carries 2 requests at once on a files relay and refuses a third `busy`. It freed a request's slot after writing its last frame, so a console that read the answer and asked again at once could find both slots still held: the test, which sends each request after the answer to the one before, was refused `busy` on its third. A request's slot is now freed once its last frame (its result, its error or its last chunk) holds the socket, just before the write: freed any earlier, before the frame waited for the socket, a socket that does not drain would let every new request in, each with an answer waiting. files.md says so. `TestALastFrameWaitingBehindAStuckWriteKeepsItsSlot` holds the socket in a write that does not finish and checks, at each step, that the answers waiting behind it keep their slots and that the next request is refused `busy`; with the slot freed before the wait it fails at the first waiting answer. Regression control: a temporary overlay that paused 50 ms before freeing the slot made the old code refuse every request after the second, as in CI; with the same pause after the answer, the new code passes the package. The loaded stress did not reach the window in 500 runs.

**`scripts/ci-setup-local.sh`.** Under `pipefail`, `printf ... | grep -q` fails when `grep` quits at its first match before `printf` has written everything (SC2337). Five checks now read a here-string.

## The CI jobs

The `test (sqlite)` and `test (postgres)` jobs ran the whole suite, then the browser tests; a failure of one test hid the browser tests and was rerun with everything. They are now these jobs, each with `-race`, a 30-minute limit and its own rerun ([deployment.md, "Continuous integration"](../../docs/specs/deployment.md#continuous-integration)):

| Job | Packages |
|---|---|
| `unit (no database)` | 43: `cmd/atc`, `deploy`, `internal/compat`, `internal/console/access`, `internal/daemon`, `internal/daemon/{agentenv,attachpath,browse,discover,fakeconsole,journal,localsock,usage,work,work/files,work/github,work/gitlab,work/jira,work/linear,work/remote,work/youtrack}`, `internal/demo/actor`, `internal/discovery/{claude,codex,merge,proc,watch}`, `internal/fixtures/capture`, `internal/health`, `internal/localapi`, `internal/mcpserver`, `internal/otel`, `internal/pricing`, `internal/protocol`, `internal/protocol/link`, `internal/redact`, `internal/toolpath`, `internal/version`, `scripts`, `scripts/changedtests`, `web`, `web/app`, `web/usage` |
| `unit (sqlite)`, `unit (postgres)` | 12: `internal/console`, `internal/console/{coordinators,files,messaging,metrics,notifications,requests,schedules,webui,work}`, `internal/store`, `internal/store/storetest` |
| `system (no database)` | 14: `cmd/atcd`, `internal/daemon/delivery`, `internal/daemon/login`, `internal/daemon/login/{loginhost,logintest}`, `internal/daemon/terminal`, `internal/demo`, `internal/discovery`, `internal/discovery/tmux`, `internal/fakeagent`, `internal/setup`, `internal/setup/setuptest`, `internal/tmux`, `internal/tmuxtest` |
| `system (sqlite)`, `system (postgres)` | 4: `cmd/atc-tower`, `internal/console/logins`, `internal/console/terminal`, `internal/integration` |
| `browser (sqlite)`, `browser (postgres)` | `internal/integration/browser`, build tag `browser` |
| `tests` | None: passes when every job above passed |

The 73 packages of `go list ./...` (after merging v0.17.0) are each in one group; the packages that use the store run on both backends, as before, and the others now once instead of twice. `scripts/test-packages.sh check`, in the lint job, prints this list and fails if a package is in no group or a listed system package does not exist.

## Decisions

- **A package list, not build tags.** The system packages are listed in `scripts/test-packages.sh`; whether a package uses the database is computed from `go list -test`, so a new package lands in the right jobs without an edit. Build tags would have needed an edit to every real-process test file, and a test without its tag would silently run nowhere.
- **One required check.** `tests` stands for the test jobs, so branch protection does not change when a job is added or renamed.
- **Manual runs.** `workflow_dispatch` lets CI run on a branch without a pull request; the release workflow versions only CI runs of pushes to `main`, so a manual run releases nothing.
- **The browser job does not wait for the Go jobs**, and runs with `-race` like them.
- **The stress gate selects by test function.** `scripts/changedtests` reads the diff since the merge base, maps the changed lines to the test functions around them, and adds the tests that reach a changed helper in their package's test files. `-direct` leaves out the latter, for a branch that changes a shared rig: against `main`, release/v0.16.0 selects 361 tests in 17 packages, and 85 with `-direct`. Changes outside test files are not traced; `-run` names those tests. A package whose runs pass no test, because the pattern matches none or every run skips, fails the gate.
- **The race detector and two loaded CPUs** are the gate's load: CI's runners have four CPUs and run several test binaries at once.

## Tests

- **Before, under load.** Every inventoried test still on `main`, 20 runs each with `-race` on two pinned CPUs beside two busy loops: all passed except `TestTheWorkViewInABrowser/desk`, 1 failure in 20 (the browser tests ran in the headless shell). `TestTheResourcesRouteAnswersFromTheRing`, `TestFailingRoutesAreRetriedAndThenRefused` and `TestTheSignInDelay` also passed 200 runs each. `TestTheDemoStartsAndStopsCleanly` passed 20 runs (35 minutes).
- **After merging `main` (v0.17.1).** `scripts/test-packages.sh check` places the 73 packages; the sign-in packages, which run fake provider CLIs in a PTY, joined the system group. The 139 tests v0.16.0, v0.17.0 and v0.17.1 added or changed (`-direct` against the old base) passed 20 runs each under load, apart from the Settings race above. A long `TMPDIR` made the tmux and atcd tests fail at first: their Unix socket paths passed the 108-byte limit.
- **Release/v0.16.0.** The 85 tests the branch added or changed (`-direct`), without the two X20 tests and with `TestADeadPaneIsClosedAfterItsTimeAndItsWorktreeCleaned`: 20 runs each under the same load, all passed.
- **After.** `make stress` with `-direct`, which selects every test this task changed (`TestAPaneRelayFindsTheSessionAfterARenameAndSurvivesOne`, `TestRadarClickPinsSelection`, `TestTheWorkViewInABrowser` and the tests of `scripts/changedtests`): 20 runs each under load, all passed, the browser tests both in the headless shell and in Chrome stable 159, as CI runs them.
- **Regression controls** as described in [Fixes](#fixes); the overlays are not part of the change.
- `go test -race ./...` on SQLite and on Postgres (16, in tmpfs): every package passes. `TestInstallScriptShellcheck` needs the shellcheck binary first on `PATH` under a temporary `HOME`, and passes with it.
- `node --test web/app/*.test.js`, `golangci-lint run` (v2.15), `shellcheck` on every script, `actionlint` on the workflow (one older warning in `setup-local`), `make hygiene`.
- **CI with the new layout.** Four green runs in a row, the last three full reruns of one commit (run 51983402050, attempts 1 to 3): 8 m 42 s to 10 m 50 s of wall time, against 13 to 15 minutes for a green run of the old layout and 33 to 35 minutes for one that needed a rerun. The browser jobs are the longest (7 to 10.5 minutes); the unit and system jobs take 1.5 to 4.5 minutes.

## Not done

- Settings still rebuilds its whole form on any `project.*` event or reconnect, even when nothing it shows changed, which drops a Test connection result or other transient state: left to a later task. The product changes here are the files relay's slot and what positions the Settings page.
- The stress gate runs locally, not in CI.
- `TestAZombieSessionEnds`, `TestACLIThatDiesInItsStartWatchIsReportedOnlyAsALaunchFailure` and `TestATestServersPanesCarryTheTestRunMarker` are fixed by the tasks that added them, on release/v0.16.0.
