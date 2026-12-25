# X12 Browser reload context

Branch `fix/browser-reload-wait`. Specs: console-api.md ("Tests of the UI"), work.md ("The `work` relay", "Tests").

## Scope

Make Work subscriptions recover when a reload cancels the first subscriber, and make browser readiness checks survive navigation replacing the execution context.

## Causes and decisions

The console published a new project hub before loading its sessions and owner requests. If that read failed or its request was canceled, acquisition returned before starting the relay. A second subscriber could join the published hub before its idle timeout and receive no items, no reading indicator, and no error. A controlled cancellation during the first session read reproduced that silent empty view.

Initialize the hub privately. Publish it only after the read succeeds, rechecking for a hub another subscriber initialized concurrently. Reuse that hub so concurrent initialization cannot create duplicate relays. Failed initialization leaves nothing for the next subscriber to join. Database reads stay outside the module mutex.

## Tests

The deterministic canceled-first-subscriber regression failed on the previous publication order. After the fix, that regression and a 16-subscriber concurrency check each passed 50 repetitions with the Go race detector.
