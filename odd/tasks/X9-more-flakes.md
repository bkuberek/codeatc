# X9 More timing flakes

Branch `fix/more-flakes`. Specs: worker-protocol.md ("Event upload"), console-api.md ("Tests of the UI"), and work.md (the radar performance budget).

## Scope

Make the event-burst and thousand-blip radar tests reliable under host load. Keep the daemon's production settle duration and upload behavior, and the radar implementation, unchanged. Add a private timer factory to the daemon's timing dependency so a test can control expiry.

## Root causes and decisions

The burst test gave 25 journal writes a real 400 ms window. Under load the writes outlasted that window, legitimately producing more batches. Waiting for the fake console to receive the first heartbeat also did not prove the daemon had processed its response; that response could interrupt settling and upload part of the burst. Allowing two uploads concealed this second race without removing the disk-speed assumption.

The replacement exercises the real upload loop and a disposable journal, with a fake upload link and no heartbeat goroutine. It waits until the settle timer is armed, journals all 25 events, proves no upload happened, releases expiry, and requires one batch containing the exact events in order and confirmation through event 25. It waits for the next timer arm to prove the first drain completed. Timeouts only bound failure, and cleanup cancels and joins the upload goroutine before closing the journal. Existing integration tests still cover heartbeat-triggered uploads and end-to-end event ordering.

The radar test averaged ten updates inside one long JavaScript task. Startup layout, allocation and collection pauses, and CPU contention could distort that average. Warmed per-frame medians alone still exceeded the absolute budget under sustained load, so the test now uses an independent reference: fixed plain DOM options and button rows plus canvas circles, without calling radar code or UI helpers. After three warm-up pairs, 21 matched pairs alternate measurement order, one pair per animation frame. The radar median must fit `max(100 ms, 2 × reference median)`. Medians are computed before division: dividing individual noisy reference samples amplified estimator variance. The fixed 21-pair sample set reduces the influence of allocation pauses without retrying measurements. All samples and their maximum are logged; a slow result is never retried until it passes. The reference's element counts are checked too.

The sweep's frame-rate check also needs to separate rendering overhead from a saturated host. Three warmed pairs each measure 30 rendered frames with and without the sweep. The median sweep rate must retain half the independent no-sweep baseline, capped at the original 30 FPS requirement. Readiness checks poll conditions, and sampling advances on animation frames rather than sleeping.

## Tests

The repeatability runs use four continuously runnable CPU worker processes on a host with eight CPUs visible to the test. Each run gets fresh test resources; the Go race detector is enabled for the daemon proof.

- `go test -race ./internal/daemon -run '^TestABurstOfEventsIsOneUpload$' -count=100 -timeout=10m -v`: 100 passes under CPU load.
- Regression control: a temporary Go overlay bypasses settle expiry. The burst test fails with `uploaded before the settle timer expired`.
- `ATC_BROWSER_TESTS=1 go test -tags browser ./internal/integration/browser/ -run '^TestTheRadarDrawsAThousandBlips$' -count=100 -timeout=30m -v`, with Chromium configured: 100 passes under the same CPU load. The final 21-pair estimator has a maximum budget ratio of 0.906. Raw update medians range from 66.1 to 359.6 ms, demonstrating why a load-aware comparison is needed.
- Regression control on the final sampler: a temporary Go overlay doubles every radar update without changing the reference. It fails with a budget ratio of 1.385, above 1. Overlays are not part of the implementation.
- Full browser suite: passes. The final sampler is additionally verified by the 100 loaded runs above.
- `go test -race -timeout=20m ./...`: 52 packages pass; only `TestUsageScriptsPassTheirNodeTests` fails because the Node mise shim refuses its configuration under the temporary `HOME`. Its targeted race rerun passes with the installed Node 24 binary on `PATH`; no trust configuration is changed.
- `node --test web/app/*.test.js`: 286 passes.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues, including after the final sampler change.

All Go commands use Go 1.26.12 and a temporary `HOME`. The load supervisor and all four CPU workers are stopped and verified absent after the proofs. Test contexts and cleanup functions dispose of browser, journal, and daemon resources.

## Not done

No product scheduling or rendering optimization, database change, migration, or unrelated flaky-test fix is included. There is no UI change requiring a screenshot.
