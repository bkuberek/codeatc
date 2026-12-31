# X104 Views left before their first read keep live work running; attention watches grow on every redraw

Branch `fix/x104-views-leak-live-work`. Specs: console-api.md ("Web UI", "Leaving a page"), notifications.md (attention acknowledgement).

## Scope

Two web UI leaks.

**A view left before its first read answers.** The router calls the view's stop and clears the page. Three views build their live parts only when their first read answers, and they did not check whether the owner had left in the meantime. Each quick visit leaked live work for as long as the tab stayed open:

- The pane view (`pane.js`). Its stop closed the pane stream only if it was already open. A late `GET /v1/sessions/{lane}` then opened `GET /v1/panes/{lane}`, and nothing ever closed that stream. The console keeps the relay (a `capture-pane` every 200 ms) for as long as a viewer exists. On HTTP/1.1, each leaked stream also takes one of the browser's six connections to the console.
- The session page (`sessions.js`). A late read drew the page and built the Messages panel, whose live watch reads `GET /v1/threads` on every `message.` event and every 60 s.
- The project page (`projects.js`). A late read built the Stats panel (an interval, a live watch and a visibility listener) and the Files panel (a visibility listener, and relay reads when the Files tab is remembered).

Each view now keeps a `gone` flag, which its stop sets. Every read's callback returns when the flag is set, on success and on error alike: it draws nothing and starts nothing. The pane view's stop also drops its closed stream.

**Attention watches on redraw.** `LabNotifications.observeAttention` added an `IntersectionObserver` and a `visibilitychange` listener on `document` for every request or approval card it was given. The Approvals page redraws every card on each refresh, at least every 20 s. Only `seen()` released a watch, and it returned early once its card was detached, so every redraw of an unseen card (one below the fold, or in a background app) left one observer and one listener behind for good. The function now keeps one watch per `kind/id` in a `Map`: a new call releases the previous watch for that request or approval, and `seen()` releases a watch whose card has left the page.

## Decisions

- One watch per request or approval, not one per card. If the same request shows twice on a page, only the card drawn last is watched. The pages draw each request once, and acknowledging any card of it acknowledges the request.
- A detached card's watch is released at the next visibility change, when `seen()` runs, or by the next redraw of the same request, whichever comes first. A browser does not report intersections for a detached element.

## Tests

- `web/app/leave.test.js` (new). Leaving the pane view before the session is read opens no pane stream. Leaving the session page before its first read starts no watch and draws nothing. Leaving the project page before its first read builds no Stats or Files panel. The first three tests failed on `origin/main` (one stream left open; one watch started and none stopped; `{stats: 1, browse: 1}`). Three control tests, where the owner leaves after the read, check that the views still open their stream, watches and panels and that leaving stops them.
- `web/app/notifications.test.js`. 90 redraws of an unseen card leave one listener and one observer, where `origin/main` left 90 of each. A detached card's watch is released at the next visibility change and is not acknowledged. A card in view on a visible page is acknowledged once and is not watched again.
- `node --test web/app/*.test.js`: 493 pass. The new tests also passed 20 runs in a row.
- `go test -race ./internal/console/webui/` passes. `golangci-lint run`: 0 issues.
- Browser tests (Chrome headless shell) of the pages touched, at the desk and phone sizes each test covers, all pass: session page and inbox (`TestTheOverrideDialogAndTheInboxInABrowser`, `TestConsoleIconActions`, `TestTheTerminalPageInABrowser`, `TestRadarContextAndActions`, `TestMessageFileDrawer`, `TestMessageLinksOpenInANewTab`), project page (`TestTheStatsPanelsInABrowser`, `TestTheFilesTabInABrowser`, `TestTheRolesPanelInABrowser`, `TestTheFoldersPanelInABrowser`, `TestLaunchQueueInBrowser`, `TestTheCheckoutsInABrowser`, `TestProjectNotificationsBelongToSettings`), request and approval cards (`TestOwnerBlockersOnTheWorkPage`, `TestANoticeOfTheConsoleTakesAReplyInTheInbox`, `TestInboxCardKeepsFocusAndPressAcrossARemoval`, `TestRadarAttentionControlOnAPhone`, `TestRadarKeepsUnchangedAttentionRows`, `TestTheUnreadCountShowsOnTheTabAndIcon`, `TestTheSessionsRadarInABrowser`, `TestRadarCommandCenter`, `TestNotificationsSettingsAndDevices`, `TestAnHTMLArtifactCannotActAsTheOwner`, `TestTheHeaderIsOneRowOnADesk`, `TestTheThemeFollowsTheSystemScheme`, `TestViewTogglesInPageHeaders`).

## Not done

- No browser test was added or changed. The leaks depend on the order of a read and a navigation, which node tests control exactly, and nothing visible changed. The browser stress gate does not apply.
- The finding names a third caller of `observeAttention` in `work.js`, but `work.js` on `origin/main` does not call it. The callers are `requests.js` and `control.js`, and the fix covers every caller.

## Review fix

A review found the same leak on the machine page, and a weak spot in the new tests.

- **The machine page** (`machines.js`). Its first read's callback built the Health panel (an interval and a listener) and the Stats panel (an interval, a live watch, a visibility listener and an observer) with no check that the owner had left, and the page's stop only stops panels that exist. Leaving `#/machines/{id}` before its reads answered left both panels running for as long as the tab stayed open. `machineView` now keeps a `gone` flag, which its stop sets; the success and the error callback of its read return when it is set. The spec's "Leaving a page" paragraph lists the machine page.
- **Other views.** Every other view in `web/app` was checked for a panel or watch built in a first-read callback. The work page and the project settings page already keep a `gone` flag. The list and detail pages of broadcasts, threads, schedules, settings, switches and usage build no live panel from a read: their only watch starts with the page and their stop releases it. The Accounts and Checkouts panels of the machine page start timers only on an action of the owner, and the machine page no longer builds them after leaving.
- **Tests** (`leave.test.js`). A machine page left before its read builds no Health, Stats, Accounts or Checkouts panel and draws nothing; it failed before the fix (`origin` code built them). A control test checks that a page read before it is left builds the panels once and stops both. The negative tests no longer drain a fixed count of turns: `landing()` makes a read that records when the view's chain took its answer, and `settle(read)` waits for that condition before the assertion, failing if the view never took the answer.
- `node --test web/app/*.test.js` passes.
