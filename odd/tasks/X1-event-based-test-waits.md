# X1 Wait for events in timing-sensitive tests

Branch `fix/terminal-clear`. Specs: [terminal.md](../../docs/specs/terminal.md), [security.md](../../docs/specs/security.md#sign-in-and-sessions), [messaging.md](../../docs/specs/messaging.md#lifecycle), [metrics.md](../../docs/specs/metrics.md#rollups), [work.md](../../docs/specs/work.md#tests), [files.md](../../docs/specs/files.md#tests), [deployment.md](../../docs/specs/deployment.md#tests).

## Scope

Replace scheduling assumptions in the reported detach, sign-in, delivery retry, telemetry, Work browser, HTML isolation, and setup tests. The production sign-in wait remains a context-cancelable timer; tests may replace its wait to observe admission and release delayed requests explicitly.

## Decisions

A tmux client count does not prove input readiness. The detach test waits for tmux's `client_prefix` flag before sending the detach binding, retrying a prefix lost during terminal setup. Sign-in tests hold all sixteen admitted failures before checking the next rejection and a valid sign-in, without elapsed-time assertions.

The delivery test's scaled retry window was only 120 milliseconds; a scheduler pause could exhaust it before the test repaired the route. Its controlled clock advances only after observed attempts. Telemetry tests wait for complete input, output, and request totals before checking labels and series.

Each Work viewport owns its console, tracker, and request, so it cannot inherit another viewport's cached snapshot. The fake daemon retries failed relay opens and can reopen a relay after it ends. A diagnostic failure releases its error mutex before failing, allowing browser cleanup to finish. Browser assertions poll for the specific request and preference state.

The hostile HTML probe previously navigated away 1.5 seconds after writing its results. It now retains results until the test reads them, then an explicit click triggers frame navigation. The test waits for that recorded request.

Setup unit tests used a shared fixed port, and the end-to-end test scanned from the same starting port in every run. They now ask the OS for ephemeral loopback ports, holding both end-to-end listeners while choosing distinct ports. Sandbox paths were already unique. The sandbox also verifies tmux cleanup with the shared helper.

## Tests

- Initial `go test -race -p 4 -count=200` with two CPU-bound processes sharing two CPUs reproduced three detach failures. The original sign-in test passed all 200 attempts; its scheduling assumptions were identified from the test.
- The final detach, sign-in, and delivery retry tests each passed 200 race-enabled attempts under the same CPU contention.
- Setup tests passed five race-enabled repetitions. The original setup join-token failure had no retained log; the fixed ports and deterministic port scan were confirmed in source, and the final suites exercised setup concurrently on both backends.
- The isolated Work browser test passed all desktop/phone and light/dark variants. Both HTML isolation probes passed with their explicit navigation handshake.
- Full `go test -race -p 4 ./...` runs on SQLite and Postgres pass every package except `scripts/TestInstallScriptShellcheck`, which fails because the existing local shellcheck shim has no installed executable. No toolchain change is part of this task.
- The full Chromium suite passes. Three additional repetitions of both HTML probes and all four Work viewport/theme variants pass. Ten Postgres telemetry repetitions pass.
- All 270 Node tests pass, lint reports zero issues, and the final process audit finds no marked fake agents or surviving servers owned by these runs. Screenshots cover terminal controls and the Work board at desktop and phone sizes in both themes.
- Hygiene is checked after the commit and before pushing.
