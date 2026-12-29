# X34 Keep subscription and radar cards through refresh

Branch `fix/x34-kept-cards`. Spec: console-api.md ("Subscriptions in the UI", "The radar").

## Scope

Subscription refreshes reconcile provider cards by provider and account identity and displayed content. Unchanged cards retain their buttons and focus; checked ages and reset countdowns update in place. Retained controls read the latest account model. The inbox's ordered read queue serializes overlapping subscription reads and coalesces queued refreshes.

The radar retains the selected card and its actions when the rendered content is unchanged, excluding relative running time. Canvas glyph pixels participate in the comparison because markup alone does not describe their appearance. Items rows and their state sections are reconciled independently. Changed or removed cards and rows update without rebuilding unchanged neighbors.

## Decisions

A new observation timestamp alone does not replace a subscription card. Subscription identity, provider state, displayed windows and sessions, and login controls determine its signature. Subscription read failures leave existing cards usable and show the error beside them.

Radar card comparisons include action identity and destination as well as rendered content. Session generation changes invalidate the actions. Relative time has an explicit text node updated in place. Row signatures exclude placement and callbacks.

## Tests

Node coverage checks account and row signatures. Browser tests `TestSubscriptionsKeepsUnchangedCards` and `TestRadarKeepsUnchangedCardsAndItems` mark and retain nodes across refreshes, assert focus and relative-time updates, replace changed content, remove missing content, and exercise an overlapping subscription read.

`node --test --test-concurrency=1 web/app/*.test.js` passed all 418 tests during implementation. A later full run passed 417 and failed the existing markdown bounded-duration assertion under machine load; its threshold was unchanged. The account-specific Node tests passed. `go test -race ./web/app` passed (no Go test files).

The first focused browser run passed the radar identity test; Chrome startup timed out before the subscription identity test's setup. The area regression run was stopped when the coordinator confirmed machine overload and took responsibility for browser and stress verification on Linux. No browser timeout was increased. No screenshots were produced for this identity-only change.

The package inventory check passed. `golangci-lint run --allow-serial-runners --timeout 10m` with the pinned linter passed with zero issues; serial access avoids another worker's lint lock, and the budget accommodates compiler load. `make hygiene` passed with the private denylist.
