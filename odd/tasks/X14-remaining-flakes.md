# X14 Remaining test flakes

Branch `fix/remaining-flakes`. Specs: [console-api.md](../../docs/specs/console-api.md#tests-of-the-ui), [files.md](../../docs/specs/files.md#tests), [messaging.md](../../docs/specs/messaging.md#lifecycle), and [metrics.md](../../docs/specs/metrics.md#rollups).

## Scope

Investigate five reported intermittent failures under CPU contention. Change the landscape radar interaction and the shared HTML probe reader. Keep production behavior unchanged and retain native full-screen and sandbox-isolation assertions.

## Decisions

The landscape test changes the emulated viewport before clicking Full screen. A coordinate click has separate layout measurement, mouse press, and mouse release operations; document and font readiness do not guarantee that its coordinates remain on the button throughout that sequence. Activate the button directly with a DevTools user gesture, then wait for the actual full-screen element in native mode or the window-cover state in fallback mode. This removes a scheduling dependency without retrying the click, sleeping, or extending its timeout. The original test reproduced the exact `.radar-max` timeout at line 46 once in 50 repetitions, with 49 passing. The event timeline was not captured, so relayout remains a source-based explanation; direct activation removes the coordinate dependency while preserving the native full-screen assertion.

The artifact reader could capture an initial `about:blank` content document and wait on it for 20 seconds while Chromium moved the real document to a separate target. A second stale query could consume the remaining 30-second outer window. Poll the current frame tree alongside out-of-process targets instead. For an in-process artifact, read its `data-done` marker and results through a DevTools isolated world belonging to that frame. The probe itself still runs under the original sandbox and CSP. Read results before triggering its explicit navigation handshake. The initial-document race is present in the old helper; the reported timeout has not reproduced locally.

The base already includes the delivery retry's controlled clock and the telemetry test's complete input, output, and request-total predicate from X1. Preserve those fixes and stress-test them rather than adding timing margins. The retry window cannot advance merely because the process is descheduled, and a rollup row alone cannot satisfy telemetry readiness.

The setup/join report has no retained failure log. Limit investigation to a short concurrent stress pass, as requested; no speculative product change is justified without a reproduction.

## Tests

- Delivery retry: 100 race-enabled repetitions pinned to CPU 0 with a concurrent CPU-bound process passed.
- Postgres telemetry: 50 race-enabled repetitions each of the discovered-session and late-project variants under the same CPU contention passed; the existing complete-total predicate held.
- Original radar landscape native case: 1 of 50 race-enabled repetitions failed at line 46 waiting for `.radar-max`; 49 passed.
- Original browsed-HTML probe: 50 race-enabled repetitions under contention passed; its reported timeout did not reproduce.
- Changed browsed-HTML and attached-HTML probes: 50 race-enabled repetitions each under contention passed.
- An additional browsed-HTML run with site isolation disabled and a single renderer passed. A test-only overlay asserted that the reader used the in-process frame-world path; all sandbox assertions remained enabled.
- Changed radar landscape native case: the first 50 race-enabled repetitions pinned to CPU 0 under contention passed. An extra 50-repeat run failed once before radar interaction while waiting for the Sessions view toggle. Failure-only page and JavaScript diagnostics were added to distinguish this startup failure from full-screen entry failures. The final diagnostic version passed 100 consecutive race-enabled repetitions under single-CPU load.
- Full `go test -race -tags browser ./internal/integration/browser -count=1` passed, including all 16 landscape variants and both artifact tests. Screenshots cover Sessions and Work, both themes, native and fallback full screen, and Details shown and hidden.
- Console join/register tests: 50 race-enabled repetitions under the same contention passed.
- Setup live-machine-name refusal: 50 race-enabled repetitions passed while the join/register and full console suites ran concurrently. The unidentified join-token failure did not reproduce.
- Two full console runs passed concurrently with the targeted setup/join stress jobs.
- `go test -race ./internal/daemon/delivery ./internal/console ./internal/integration` passed on SQLite.
- All 296 Node tests passed.
- An initial original-radar stress run reached Go’s ten-minute aggregate suite limit without an assertion failure. The completed repeat used a longer runner limit; no individual readiness timeout was extended.
- `make lint` with the pinned installed linter and Go toolchain passed with zero issues. An additional browser-tag lint pass reported four existing findings in untouched files: imports in `launch_queue_test.go`, `message_files_test.go`, and `nested_test.go`, and an unused handler parameter in `notifications_test.go`. None concerns an X14 file. Browser-tag lint restricted to changes since `HEAD` passed with zero new issues.

## Not done

No production change is justified by the evidence collected. The unidentified setup/join failure has no recorded test name or diagnostic output. The separate startup-toggle timeout did not recur in the final 100 repetitions; its cause remains unconfirmed and is not claimed as fixed.
