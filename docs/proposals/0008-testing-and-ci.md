# Proposal 0008: testing, CI and releases

- **Status:** accepted on 2026-12-26; decisions 1 to 4 accepted as recommended
- **Date:** 2026-12-26
- **Builds on:** the CI split and stress gate of X22 ([deployment.md, "Continuous integration"](../specs/deployment.md#continuous-integration), [CONTRIBUTING.md, "Stress gate"](../../CONTRIBUTING.md#stress-gate)) and the release workflow ([versioning.md](../specs/versioning.md))
- **Affects:** [deployment.md](../specs/deployment.md), [versioning.md](../specs/versioning.md), [console-api.md, "Tests of the UI"](../specs/console-api.md#tests-of-the-ui), [CONTRIBUTING.md](../../CONTRIBUTING.md), `.github/workflows/`, `scripts/`

**Recommendation in one paragraph.** The merged result is already what CI tested in 15 of 16 merges, so merging is not the main problem: flakes are, and the release trigger turns each flake on `main` into a stalled release, or, worse, into a release of a real race that a rerun hid. Keep merge commits and require up-to-date branches (a merge queue is not available to a repository owned by a personal account). Record every failed CI attempt automatically, in an issue per test, so no rerun is silent. Quarantine a test only through a dated entry with an owner and a task. Run the stress gate in CI on the tests a pull request adds or changes. Release on demand and once a day from the newest `main` commit that passed CI and has no untriaged failure, instead of from every push.

## Evidence

Window: the v0.10.0 release pull request (2026-12-24 04:27 UTC) to v0.19.0 (2026-12-26 23:59 UTC). 54 runs of the CI workflow, 16 pushes to `main`, 16 releases. Sources: `gh run list`, the jobs API per attempt, `gh run view --attempt 1 --log-failed`, and the records in `odd/tasks/`. "Bug (product)" means the product was wrong; "bug (test)" means the test used input that could not work (random data, a gesture the browser refuses); "flake" means the test raced an event it could have waited for.

### Every failed attempt

| Run (attempt) | Where | Job | Test | Class | Cause and record | Outcome |
|---|---|---|---|---|---|---|
| 51509180717 | PR, release/v0.10.0 | test (sqlite), test (postgres) | `TestTheWorkViewInABrowser/desk` | Bug (product) | A Settings deep link lost its section when the layout moved (X22) | Fixed before merge |
| 51689758739 (1) | PR, release/v0.12.0 | test (sqlite) | `TestFailingRoutesAreRetriedAndThenRefused` | Flake | A 120 ms scaled retry window (X1) | Rerun green |
| 51689758739 (1) | PR, release/v0.12.0 | test (postgres) | `TestABrowsedHTMLFileCannotActAsTheOwner` | Flake | The probe navigated away before the test read it (X1) | Rerun green |
| 51689758739 (1) | PR, release/v0.12.0 | test (postgres) | `TestOwnerBlockersOnTheWorkPage` | Bug (product) | A project hub was published before its first read (X12) | **Rerun green; v0.12.0 to v0.14.0 shipped it** |
| 51838891951 (1) | PR, release/v0.14.0 | test (sqlite) | `TestYouTrackSettings/phone` | Flake | An evaluation raced a reload (X12) | Rerun green |
| 51853863569 (1) | PR, release/v0.15.0 | test (sqlite) | `TestRadarPhoneLandscape` | Flake | A relayout moved the button between press and release (X14) | Rerun green |
| 51857089938 (1) | **main**, v0.15.0 | test (sqlite), test (postgres) | `TestTheDemoStartsAndStopsCleanly` | Bug (product) | SQLite contention, 503 "the database could not answer" (X13) | **Rerun green, released as v0.15.0** |
| 51864823465 | PR, release/v0.15.1 | test (sqlite), test (postgres) | `TestTheResourcesRouteAnswersFromTheRing` | Bug (product) | A read route ran a write (X13) | Fixed before merge |
| 51867104547, 51868103180, 51868481813 | PR, release/v0.15.1 | test (sqlite), test (postgres) | `TestRadarPhoneLandscape`, all 8 variants | Bug (test) | A DevTools gesture that Chrome stable refuses; reverted (X15) | Fixed before merge |
| 51872178707 (1) | **main**, v0.15.1 | test (sqlite) | `TestRadarPhoneLandscape` | Flake | As 51853863569 | Rerun green, released |
| 51883163679 (1) | **main**, v0.15.2 | test (postgres) | `TestTheDemoStartsAndStopsCleanly` | Bug (product) | A data race on an actor's hello (X18) | **Rerun green, released as v0.15.2** |
| 51972312802 (1) | PR, release/v0.16.0 | test (postgres) | `TestAZombieSessionEnds` | Flake | Waited for the leader's zombie state only (X20) | Rerun failed on the next row |
| 51972312802 (2) | PR, release/v0.16.0 | test (postgres) | `TestACLIThatDiesInItsStartWatchIsReportedOnlyAsALaunchFailure` | Bug (product) | The start watch and the upkeep both reported one death (X20) | Fixed before merge |
| 51979622440 | PR, release/v0.16.0 | test (postgres) | `TestATestServersPanesCarryTheTestRunMarker` | Bug (product) | An exec window read an empty environment (X17) | Fixed before merge |
| 51985663650 | PR, feat/machine-health | hygiene | (denylist) | Bug | Denylisted text | Fixed before merge |
| 51976994697 | Manual, ci/reliability | lint, browser (sqlite) | gofmt; `TestRadarClickPinsSelection` | Bug; bug (test) | Formatting; random IDs left no two blips apart (X22) | Fixed |
| 51987469952 | Manual, ci/reliability | unit (no database) | `TestARelayAnswersFromTheRegistryOnly` | Bug (product) | A files-relay slot freed after the write (X22) | Fixed |
| 51996700016 (1) | **main**, v0.17.1 | test (postgres) | `TestRadarClickPinsSelection/phone-sessions` | Bug (test) | As 51976994697 | Rerun green, released |
| 52014524360 | PR, ci/reliability | system (postgres) | `TestASignInThroughTheConsoleSignsTheProviderIn` | Unknown | Not reproduced; no record of a cause (X22) | Next commit green |
| 52022758145 (1) | **main**, v0.18.2 | browser (postgres) | `TestTheWorkViewInABrowser/desk`, `/phone` (`work_test.go:784`, kept scroll) | Open (X27) | Same tree passed on its pull request | Rerun green, released |
| 52026459140 (1) | **main**, v0.19.0 | browser (postgres) | `TestTheWorkViewInABrowser/wide` (`work_test.go:784`) | Open (X27) | Same test | Rerun green, released |

No failure was infrastructure: no runner, network, cache or service-container fault.

### What the table shows

1. **Most failures are bugs.** Of 19 distinct failures, 8 were product bugs, 2 were test bugs, 2 were lint and hygiene errors, 5 were timing flakes, and 2 are open or unknown. Of the 15 test failures with a known cause, more than half were in the product. Every timing flake was fixed by waiting on the right condition or by controlling the clock; none by a longer deadline.
2. **A rerun can ship a race.** 6 of 16 pushes to `main` needed a rerun before they released. Two of those six were product races: v0.15.0 shipped the SQLite contention (fixed in v0.15.1) and v0.15.2 the data race (fixed in v0.15.3). A third, the project hub race, passed its pull request on a rerun and shipped in v0.12.0 to v0.14.0. A rerun that turns green says the failure is intermittent, not that it is harmless.
3. **Merge skew is rare.** By timing, the last pull-request run of 15 of the 16 merges started after `main` reached the commit it merged into; only #42 was behind (by #41). X27's first failure on `main` (`adbfeb4`, tree `81fecd2`) ran on a tree identical to the one its pull request run (#41, merge `708d332`) passed: the same code passed once and failed once. An up-to-date requirement or a merge queue would not have caught it.
4. **Slowness is not the problem.** No browser failure above was a page that was merely slow: each waited, to its 20-second guard, for a condition that could no longer become true (a button that moved, a gesture Chrome refused, a node a rebuild replaced, a probe that had navigated away, a scroll position the page did not keep), or stopped on an error (a reload's lost context, blips that were never apart). A longer deadline would have fixed none of them; the one short window, the delivery test's 120 ms, was fixed with a controlled clock.

### Durations

Successful jobs since v0.10.0 (minutes). The old layout ran the whole suite, then the browser tests, in one job per database; X22 split it on 2026-12-26.

| Job | Runs | Median | p90 | Max |
|---|---:|---:|---:|---:|
| test (sqlite), old | 35 | 13.4 | 15.5 | 16.8 |
| test (postgres), old | 33 | 13.2 | 14.9 | 16.1 |
| browser (sqlite) | 22 | 9.3 | 10.5 | 11.2 |
| browser (postgres) | 21 | 7.2 | 8.3 | 8.9 |
| system (sqlite / postgres / no database) | 22–23 | 4.5–4.6 | 5.0–5.5 | 6.3 |
| unit (sqlite / postgres) | 23 | 3.8–4.3 | 4.5–4.6 | 4.8 |
| unit (no database) | 22 | 1.5 | 1.6 | 2.8 |
| lint, setup-local, hygiene | 67–68 | 1.1, 0.6, 0.2 | | |

| Whole run (wall clock) | Old layout | New layout |
|---|---|---|
| Green on the first attempt | median 13.7 min (22 runs) | median 9.8 min (10 runs) |
| Needed a rerun | median 32.8 min (8 runs) | median 28.7 min (3 runs) |
| Runner minutes per attempt | median 27.4 | median 41.1 (12 jobs) |

The browser job is the critical path: one test binary of 50 files and 57 tests, 335 to 474 s in the two latest green runs on `main`.

### Slowest packages and tests

Package times from the two latest green runs on `main` (52017079467, 52026459140), the larger of the two:

| Package | Job | Seconds |
|---|---|---:|
| `internal/integration/browser` | browser (sqlite) | 474 |
| `internal/integration/browser` | browser (postgres) | 335 |
| `internal/integration` | system (postgres) | 262 |
| `internal/daemon/terminal` | system (no database) | 223 |
| `internal/console/coordinators` | unit (sqlite) | 132 |
| `internal/tmux` | system (no database) | 127 |
| `internal/store` | unit (postgres) | 114 |
| `internal/demo` | system (no database) | 100 |

CI prints no per-test durations (`go test` runs without `-v` or `-json`), so the slowest tests come from a local `-race -json` run of the browser package and the six slowest Go packages, on a developer laptop with both runs at once. The seconds are inflated and only the ranking is meant; the failures of that loaded run are not counted as evidence above.

| Test | Package | Seconds |
|---|---|---:|
| `TestTheStatsPanelsInABrowser` | `internal/integration/browser` | 149 |
| `TestTheSubscriptionsPanelSignsAProviderIn` | `internal/integration/browser` | 105 |
| `TestTheSessionsRadarInABrowser` | `internal/integration/browser` | 103 |
| `TestRoleChoosesEligibleMachine` | `internal/console/coordinators` | 59 |
| `TestRadarOperations` | `internal/integration/browser` | 55 |
| `TestSendCommandConfirmsAWrappedComposer` | `internal/tmux` | 50 |
| `TestPermissionModesBecomeProviderFlags` | `internal/daemon/terminal` | 49 |
| `TestTheCheckoutsInABrowser` | `internal/integration/browser` | 49 |
| `TestTheTerminalPagesFilesInABrowser` | `internal/integration/browser` | 46 |
| `TestGitLabSupervisedCycleStartsAWorkerInRealTmux` | `internal/integration` | 46 |
| `TestQueuedLaunchStartsAfterCapacityAndExpiresWithANotice` | `internal/integration` | 44 |
| `TestUsageSubscriptionsAndNamingInABrowser` | `internal/integration/browser` | 44 |

In CI, the 8 variants of `TestRadarPhoneLandscape` took 175 s together when they failed. Seven of the twelve slowest tests are browser tests: sharding that one binary is the largest saving of wall time.

### Merge to release

From the push to `main` to the finished Release run, per release: median 18.5 min (16 releases). The 10 that passed CI on the first attempt took 13 to 20 min; the 6 that needed a rerun took 18 to 42 min (median 38), each waiting for someone to notice the failure and press Re-run. Every one of the 16 pushes released (v0.10.0 to v0.19.0 in 67 hours).

### What exists today

- **Jobs.** `unit`, `system` and `browser`, each on the backends that apply, with `-race`, a 30-minute limit and their own rerun; `tests` is the one required check for them, beside `lint`, `hygiene` and `setup-local`.
- **Stress gate.** `make stress` (`scripts/stress.sh`, `scripts/changedtests`) runs a branch's added and changed tests 20 times on two loaded CPUs. It runs locally only.
- **Branch protection.** `strict: false` (a branch need not be up to date), merge commits only, auto-merge off. The repository is owned by a personal account.
- **Release.** `release.yml` runs on every completed CI run of a push to `main`, and tags only when that commit is still the tip. A red or pending tip releases nothing until a rerun passes.
- **Browser waits.** `waitPredicate` (`wait_test.go`) retries a poll across navigations under one deadline. Most files define their own `poll` closure around `chromedp.Poll` with a local deadline (20 s in `work_test.go`); 33 direct `chromedp.Poll` calls. Two tests throttle the page's CPU 4×.
- **Sleeps.** 176 `time.Sleep` calls in 88 test files, most as poll intervals inside a condition loop. One package uses `testing/synctest`.

## Test layers

| Layer | What goes there | Clock | How it waits | What it may assert |
|---|---|---|---|---|
| **Unit** | One package, no child processes, no tmux, no browser. The store on SQLite and Postgres through `storetest`. | A fake clock: an injected `now` and timer, or `testing/synctest` for code that uses `time` directly. No test of a timeout waits for real time. | Never. Every wait is a channel receive or a fake-clock advance. | Return values, stored rows, emitted events, exact. |
| **System** | Real processes: tmux on a disposable socket, `atcd`, the console, fake agent and sign-in CLIs, the demo. | Real, but a test never measures elapsed time. Product timers that a test depends on are injected and shortened only through a hook that the test waits on, not by guessing a duration. | On an observable event: a journal entry, a log line, a frame on a socket, a process state. Each wait has a guard deadline (30 s or more) that means "never", and its failure prints the state it last saw. | End states: the event that came, the row written, the process that exited. Never an order between independent events unless the product guarantees it; read with `awaitEach` when it does not. |
| **Browser** | What only a page can prove: layout, focus, scrolling, navigation, live updates reaching the DOM. Behavior a unit or system test can prove belongs there instead. | Real. | On an app signal first (`LabLive.subscribe` events, a rendered marker that says the view settled), then on the DOM state. Through one shared helper that retries across navigations, uses one guard deadline and dumps the page state on failure. | A stable end state the user would see: text, ARIA state, the selected section, a position within a stated tolerance after the view settled. Not a transient (a frame mid-animation, a value between two rebuilds), not elapsed time, not a screenshot (screenshots are artifacts for review, not assertions). |

Rules for every layer:

- **No wall-clock sleep as a wait.** A `time.Sleep` in a test is allowed only as the interval of a loop that checks a condition, through a helper. A lint rule (`forbidigo` on `time.Sleep` in `_test.go`, with the helper exempt) makes each remaining one visible.
- **A deadline is a guard, not a measurement.** It is long (30 s or more for system and browser waits) and its expiry means "this will never happen". No change may raise a deadline to fix a failure; the evidence above shows none of them was slowness.
- **Deterministic input.** IDs, angles, names and ordering come from a seeded or fixed generator in tests (the X22 ULID generator for the browser world becomes the default for every browser test). A test that needs a geometry checks its precondition and fails with the data, not with a `TypeError`.
- **A failure explains itself.** The message names the condition and prints the state that was last read.

## Determinism

**Recommendation: run the stress gate in CI on every pull request, as a required check.** Locally it stays as it is.

- **Job.** `stress`, on `pull_request`, on SQLite and Postgres with Chrome stable, runs `scripts/stress.sh -direct -b origin/<base>`: each test whose own lines the pull request added or changed, 20 times with `-race` on two loaded CPUs. Browser tests run 10 times, since each of their runs is long. It counts under `tests`, so branch protection does not change.
- **Selection.** `-direct` in CI keeps the job bounded: release/v0.16.0 selected 85 tests with `-direct` and 361 without. A pull request that changes a shared helper or product code under a test names the tests with a `Stress-Tests:` trailer in its pull-request description, which the job adds with `-run`; the reviewer checks that it is there.
- **Budget.** Up to eight balanced chunks per backend, 25 minutes each (four until 2026-12-27, when a feature with ten changed browser tests needed about 4,800 loaded seconds; the owner raised the cap rather than split it). A selection that does not fit fails with the list, and the author splits the pull request or names fewer tests; the gate never samples silently.
- **New tests.** A new test file counts whole, as today, so a new test runs 20 times before it merges.
- **Nightly soak.** A scheduled run on `main` runs the `system` and `browser` jobs three times each on both backends. It finds the flakes the gate missed (X27's kept-scroll check passed its gate, then failed 2 of the 22 browser jobs that have run it, both on `main`). Failures go to the ledger below like any other.

## Merging

**Recommendation: require branches to be up to date before merging, with merge commits and auto-merge on.** This makes the merged tree the tree CI tested: with merge commits and an up-to-date branch, the merge commit's tree is the tree of the `pull/N/merge` ref the pull request's run tested (shown for #41 above).

- **Why not a merge queue.** GitHub offers it only for public repositories owned by an organization, and private ones under Enterprise Cloud; this repository belongs to a personal account. Moving it to a free organization would allow it, at the cost of a new module path (`go.mod`, every import, the install script, the Homebrew formula, release URLs) and a `merge_group` trigger in CI. With one merge behind in 16, a queue buys little that the up-to-date rule does not; reconsider it if merges become concurrent.
- **Cost.** One more CI run for each pull request that is behind `main` when it is ready: about 10 minutes of wall time and 41 runner minutes. Over the evidence window that was 1 extra run in 16 merges. Runner minutes on standard runners are free for a public repository; the real limit is the account's 20 concurrent jobs, and one CI run uses 12. Two runs at once already queue some jobs; the stress job and browser shards below add 3.
- **Who merges.** The coordinator enables auto-merge on a reviewed pull request; GitHub merges it when it is up to date and green. Updating a branch is the coordinator's step (`gh pr update-branch`), never a person's chore.

## Flakes

**Recommendation: every failed attempt is recorded automatically, and a test is quarantined only through a dated entry with an owner.**

- **The ledger.** A `ci-failures` workflow runs on each completed CI run that failed, on any branch. It reads the failed jobs' `go test -json` artifacts through the API (it checks out nothing, so a pull request's code never runs with its token, and it treats the artifacts as untrusted data: a test name must match Go's test-name pattern, and output goes into the issue truncated and fenced), extracts each failing test, its job, database, branch and commit, and opens or updates one GitHub issue per test, labeled `ci-failure` and, the first time, `untriaged`. The project's GitHub tracker brings those issues into the Work view, so each is a task on the board. A rerun is never silent: the failure it hides is already in an issue.
- **Triage.** The coordinator triages each `untriaged` issue within a working day, with the evidence: the log, the stress gate on the test, and its history in the issue. It labels it `bug` (product or test; a fix task) or `flake` (timing in the test alone; a fix task, and the test may be quarantined). Unknown stays `untriaged` until reproduced; the evidence above says assume a bug.
- **Owner.** The task that last changed the test owns it; when that is unclear, the coordinator assigns it. The owner is named in the issue.
- **Quarantine.** `scripts/quarantine.txt` lists each quarantined test: its package, its name, the issue, the owner and an expiry date at most 7 days ahead. The required jobs pass the list to `go test -skip`; a `quarantine` job, not required, runs exactly those tests on every CI run, so their history keeps growing in the ledger. Only `flake` issues may be quarantined, never `bug`, and never a whole package. `scripts/test-packages.sh check` fails on an expired entry, an entry without an issue, or one naming no existing test, so the lint job forces a decision at the deadline: fix it, or delete the test with a note in the spec it covered.
- **No silent retries.** No `-count` retry, retry wrapper or automatic job rerun anywhere in CI. A person may press Re-run, and the ledger has already recorded why.
- **Budget.** A first-attempt failure on `main` in no more than 1 run in 20 (it was 6 in 16). The ledger's open `ci-failure` issues are the measure.

## Releases

**Recommendation: release on demand and once a day, from the newest `main` commit that passed CI and has no untriaged failure, not from every push.**

- **Trigger.** `release.yml` runs on `workflow_dispatch` (the owner or the coordinator, for a fix that must ship now) and on a daily schedule. It no longer runs on each CI completion.
- **Candidate.** The newest commit on `main`'s first-parent history that has a successful CI run of a push (any attempt) and is no older than the current tag. A red or pending tip no longer blocks: the release takes the newest green commit behind it, and the next release takes the rest. This replaces "versions only while it is the tip".
- **Gate.** No open ledger issue labeled `ci-failure` AND (`untriaged` OR `bug`) whose failing commit is at or before the candidate. A green rerun is accepted only once its failure is triaged as `flake`: every earlier failed required job needs a flake ledger entry naming its commit and job; failures without entries block unless the owner supplies an explicit `rerun_reason`. The gate trusts the triage, not the rerun. Closing the issue (its fix merged) lifts the block. The run's summary names what blocked it; the owner can release past a named issue with a dispatch input, which the release notes record.
- **Batching.** The daily run releases every commit since the last tag in one version (svu already bumps by the largest change since the tag). Release branches (`release/vX.Y.Z`) stay as they are for a planned version; a feature pull request merged straight to `main` waits for the next daily or on-demand release instead of cutting its own.
- **Unchanged.** svu, GoReleaser, the Homebrew job, the website hook, the `production` environment and the token rules of [versioning.md](../specs/versioning.md). A manual run on a commit with no green CI still only republishes the newest tag.

## Budgets

| Measure | Now | Target |
|---|---|---|
| PR CI, green, wall clock | median 9.8 min, browser job up to 11.2 | p90 ≤ 10 min: the browser job in two shards per backend, each ≤ 6 min |
| Stress job | none | ≤ 25 min; most pull requests change no test and finish in under 2 |
| Runner jobs per CI run | 12 | ≤ 16 with the stress job and browser shards, under the account's 20 |
| First-attempt failures on `main` | 6 in 16 | ≤ 1 in 20 |
| Untriaged `ci-failure` issue | not tracked | triaged within 1 working day |
| Quarantine | none | ≤ 7 days an entry; ≤ 3 entries at once |
| Merge to release, on demand | median 18.5 min; 18–42 (median 38) after a failure | ≤ 20 min from the dispatch, whatever the tip's state |
| Merge to release, otherwise | every push | the next daily run, ≤ 24 h |

## Rollout

Each step is one small pull request, in this order. The ledger comes first, because every later step relies on failures being recorded.

1. **The ledger.** The test jobs run `go test -json` and upload it as an artifact, with a job summary of the failed and the 10 slowest tests; `.github/workflows/ci-failures.yml` reads those artifacts; deployment.md documents both. *Acceptance:* a manual CI run on a throwaway branch with one test that fails opens one issue with the test, job, database, branch and commit; a second failure of the same test adds a comment to the same issue; a passing run opens nothing; the workflow checks out no code; each job's summary lists its slowest tests.
2. **Quarantine.** `scripts/quarantine.txt`, the `-skip` list in `make test-group` and `make test-browser`, the `quarantine` job, the expiry check in `scripts/test-packages.sh check`; CONTRIBUTING.md and deployment.md document it. *Acceptance:* quarantining X27's test (if it is triaged `flake`) skips it in the browser jobs and runs it in `quarantine`; an entry dated yesterday fails `lint`; an entry naming no test fails `lint`.
3. **Up-to-date branches and auto-merge.** A settings change (`strict: true`, auto-merge allowed), recorded in deployment.md. *Acceptance:* the branch protection API reports `strict: true`; a pull request behind `main` shows "update branch" and cannot merge until its new run is green.
4. **The stress gate in CI.** A `stress` job under `tests`, the `Stress-Tests:` trailer, the 25-minute budget; CONTRIBUTING.md and deployment.md. *Acceptance:* a pull request adding a test that fails 1 run in 10 fails the job; a docs-only pull request passes it in under 2 minutes; a browser test is selected and runs in Chrome stable.
5. **The release gate.** `release.yml` on dispatch and a daily schedule, the newest-green-commit candidate and the ledger gate; versioning.md. *Acceptance:* with a red tip and a green parent, a dispatch releases the parent; an `untriaged` issue on the candidate blocks with its link in the summary; a day with no new commit releases nothing.
6. **Browser test rules.** One shared `poll` helper in `wait_test.go` with a state dump; the per-file closures and direct `chromedp.Poll` calls moved onto it; the fixed ID generator as the default world; two shards per backend; console-api.md, "Tests of the UI", states what a browser test may assert. *Acceptance:* no `chromedp.Poll` outside the helper; each browser shard ≤ 6 minutes over 5 runs.
7. **Sleeps and clocks.** The `forbidigo` rule on `time.Sleep` in tests, existing calls moved into the poll helper or replaced by `synctest` or an injected clock. *Acceptance:* `make lint` passes with the rule on and no `nolint` outside the helpers.
8. **Nightly soak.** A scheduled workflow, three runs of `system` and `browser` on both backends. *Acceptance:* a week of runs, each failure in the ledger.

## Decisions for the owner

Accepted on 2026-12-26, all four as recommended.

1. Up-to-date branches now, and no move to an organization for a merge queue.
2. Releases on demand and daily instead of on every push.
3. The ledger as GitHub issues, read into the Work view by the GitHub tracker.
4. A 7-day quarantine limit, after which the test is fixed or deleted.

Sources for GitHub's terms, read 2026-12-26: [managing a merge queue](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-a-merge-queue), [merge queue general availability](https://github.blog/changelog/2023-07-12-pull-request-merge-queue-is-now-generally-available/), [Actions limits](https://docs.github.com/en/actions/reference/limits), [Actions billing](https://docs.github.com/en/billing/managing-billing-for-github-actions/about-billing-for-github-actions).
