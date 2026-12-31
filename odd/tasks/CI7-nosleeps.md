# CI7 No sleeps, fake clocks, a forbidigo rule

Branch `ci/ci7-no-sleeps`. Proposal: [0008-testing-and-ci.md](../../docs/proposals/0008-testing-and-ci.md) ("Test layers", Rollout step 7). Specs: deployment.md ("CI", the `lint` job), console-api.md (markdown work bounds). CONTRIBUTING.md ("Stress gate").

## Scope

Rollout step 7 asks for a `forbidigo` rule on `time.Sleep` in tests, with the existing calls moved into a poll helper or replaced by `synctest` or an injected clock. The tree had 152 calls in 76 test files. This task lands the rule, the helper and the worst offenders, and lists the rest in `.golangci.yml`, so `make lint` passes with the rule on and with no `nolint` anywhere:

- **The rule.** `.golangci.yml` enables `forbidigo` with `analyze-types`, so `time.Sleep` is refused under any import name. It applies to `_test.go` files only.
- **The helper.** `internal/testwait.Until(guard, interval, done)` calls a condition until it holds, pausing between calls, and reports whether it held before the guard passed. It is not a test file, so the rule does not reach it: it is the one place a test pauses.
- **The delivery tests**, the package with the most sleeps (20 of 152) and the one whose 120 ms window the proposal names. Each sleep that preceded "nothing happened" (not typed, not admitted, not refused, written once) now waits for the delivery to make a number of passes: the test source counts the delivery's session snapshots, one at the start of every pass, and `env.passes(n)` waits until n more have begun, so n-1 whole passes ran over what the test changed. Under load a sleep can end before one pass ran, and then the assertion proves nothing; a pass count cannot. The package's `eventually` and the polls in `routes_test.go` go through `testwait.Until`. The check that a busy pane received no text needs no wait: the program reads exactly the text typed afterwards, and any earlier text would stand before it on the line.
- **The markdown test** in `web/app/markdown.test.js` asserted that seven pathological inputs parse in under 3 s of wall time, and failed on two loaded macOS workers. `parse` now takes the `scanStep` hook that `linkText` already had (X66): `markdown.js` counts each iteration of its block, inline, emphasis, backtick and link loops through it while a test passes one. The test asserts work, not time: at most 503 iterations per input character for each input at three sizes, and four times an input below the paragraph limit taking four times the work plus a constant (the lookahead the last 503 characters lose to the input's end). A quadratic parser fails both.

## Decisions

- **A file list, not `nolint`.** The files that still sleep are listed in `.golangci.yml`, one line each, under a comment that says to remove a line when its last sleep goes and to add none. The list is reviewable in one place and shrinks visibly; `nolint` comments would be spread over 72 files and are what the acceptance forbids.
- **`synctest` sleeps are allowed.** In a `testing/synctest` bubble `time.Sleep` advances the fake clock. `terminals_expiry_test.go` is the only such file; it has its own exclusion with that reason.
- **Absence is shown by passes, not time.** Where the code under test runs a loop, a test that asserts that something did not happen waits for the loop to go round a counted number of times. CONTRIBUTING.md says so.
- **Work, not wall time, in JavaScript tests.** A bound on elapsed time fails under load and passes a quadratic algorithm on a fast machine; a count of operations does neither.

## Tests

- `go test -race ./internal/daemon/delivery/ ./internal/testwait/`, under a temporary HOME: pass.
- `make stress` (20 runs of each selected test, `-race`, two CPUs beside busy loops): every test of `internal/daemon/delivery` (the changed `eventually` reaches all of them) and of `internal/testwait`.
- `node --test web/app/*.test.js`: 478 pass.
- `make lint` (golangci-lint 2.15): 0 issues. With one listed file taken out of the list, and with a probe test that calls `time.Sleep` through an import alias, the rule reports each call.
- Browser tests of the views that render markdown (`TestWork`, files and message files).
- `make hygiene`.

## Not done

129 calls in 71 files remain, listed in `.golangci.yml`. By kind:

- **Poll intervals in a hand-written loop** (66 calls; for example `internal/setup/manager_test.go`, `internal/discovery/lane_end_real_test.go`, `internal/daemon/login/login_test.go`, the `waitFor` and `eventually` helpers of `internal/console/coordinators`, `internal/console/terminal`, `internal/daemon/terminal`, `internal/tmux`). Mechanical: each becomes `testwait.Until`. Left out so that this change stays reviewable and its stress run covers what it changed: a changed helper selects every test that reaches it.
- **A sleep before asserting that nothing happened** (the `internal/console/coordinators` ticks, `internal/daemon/terminal` upkeeps, `internal/daemon` loop and epoch tests, `internal/daemon/terminal/files_test.go`, `internal/console/work/module_test.go`). Each needs the pass count of its own loop, as the delivery has now.
- **A product timer measured in real time** (`internal/daemon/loop_test.go` backoff, `desired_test.go` backoff reset, `epoch_test.go` window, `internal/daemon/work/serve_test.go` refresh limit). These need an injected clock in the product code.
- **Fake programs** that idle (`time.Sleep(10 * time.Minute)` in a `TestMain` child) or simulate a slow CLI (`internal/tmux/command_test.go`). Not waits; they can block on a signal or a pipe instead.
- **Browser tests** (9 calls). `make lint` does not build the `browser` tag, so the rule does not see these files yet; linting that tag today reports 6 unrelated issues, which are another task.

## Review fix

The review found that the closing-backtick search counted none of its inner run loop. Counted, it showed a real cost: in a text whose backtick runs all differ in length, every run looked for its closer to the end of the text, so 4n of input cost about 8 times n (43 million steps for 128,000 characters through `linkText`, which has no paragraph limit). `findBackticks` now looks the closer up in one index of the text's runs by length, built once per string within a `parse` or `linkText` call: 4n costs 4 times n. The markdown test gained a `tickRuns` input and a scaling check at sizes that show it, which the old search fails.
