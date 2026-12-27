# X49 Radar toolbar caption

Branch `fix/x49-radar-toolbar-caption`. Spec: `console-api.md`, "The radar" and "Tests of the UI".

## Scope

Fix the toolbar browser test's size-invariance check, not the product layout. Keep the existing viewport, theme, Sessions/Work, and normal/full-screen matrix, caption separation, and one-pixel size tolerance.

## Root cause and evidence

Work redraws insert replacement filters into the page before `radar.update()` measures the frame. `setControls()` then moves those filters into the overlay, and `syncToolbar()` schedules the final fit on an animation frame. Caption separation can already be true between those two fits. The old test captured that intermediate scope width as its permanent baseline.

A temporary diagnostic harness forced this ordering on Chrome stable with Postgres, `-race`, and CPU loaders: activate the current Work Radar view to redraw it, capture the width immediately, close Filters, and allow the pending animation-frame fit to finish. Holding subsequent snapshot callbacks prevents a later redraw from accidentally matching the intermediate width again. The original predicate timed out with:

- Filters hidden: `true`.
- Captured scope width: `737px`; settled width: `783px`.
- Viewport height: `1000px`; frame top: `192.296875px`, unchanged.
- Fonts: `loaded`.

The 46-pixel difference was the replacement filter row, not space reserved by the closed toolbar. Ordinary loaded repetitions did not reliably reproduce the timeout; the controlled harness isolated the event order. The same controlled delivery passed after the fix. The delivery gate and diagnostic harness are not shipped.

## Decisions

- Use the shared `poll` guard to observe loaded fonts and unchanged viewport, frame, and scope geometry across consecutive animation frames before measuring the baseline.
- Capture and close Filters in the same browser task after that readiness condition. A redraw cannot intervene between the measurement and activation.
- Compare settled geometry after both closing and reopening, so an intermediate fit cannot falsely satisfy the invariant. Exercise a Work redraw explicitly rather than depending on snapshot timing.
- Include hidden state, baseline/current dimensions, viewport, previous/current boxes, and sampling counts in failures. Keep the existing deadline; add no sleeps or larger timeouts.

## Tests

- Controlled Postgres reproduction: original predicate failed with the values above; fixed readiness passed.
- `scripts/stress.sh -n 20 -tags browser -run '^TestRadarToolbarDoesNotCoverCaption$' ./internal/integration/browser`: 20 consecutive full-matrix runs passed on each backend with `-race`, Chrome stable, and CPU loaders (SQLite: 2474 seconds; Postgres: 2469 seconds). macOS uses the stress helper's all-CPU fallback with two loaders per invocation. Docker was unavailable, so Postgres used the existing disposable native-cluster fixture.
- `node --test web/app/*.test.js`: 332 passed. An initial run alongside overlapping browser/load jobs hit the unchanged Markdown elapsed-time budget; the isolated rerun passed.
- `make lint` with golangci-lint 2.15.0: passed. An additional browser-tagged lint run reports five existing findings in other, unchanged browser files; those unrelated findings are not changed here.
- The whole browser package was attempted on macOS Chrome with `-race`: the unchanged landscape test's native-fullscreen assertions failed, and the package reached its 20-minute limit. Linux CI owns whole-package verification; the two passing 20-run gates are the evidence for this change. The macOS fullscreen difference was not investigated or changed.

## Not done

No product, shared polling helper, CI, or timeout changes. Unrelated browser-tagged lint findings and macOS native-fullscreen behavior remain outside this task.
