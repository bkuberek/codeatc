# X171 Approve and Deny from a push notification

Branch `feat/x171-approval-notification-actions`. Specs: notifications.md ("Answering from an alert", "Content and links", "Installed app"), owner-requests.md ("Checks", "Routes", "Events"), console-api.md ("Settings", approvals routes), data-model.md ("Settings", event catalog), security.md (the service worker).

## Scope

The owner asked to answer approvals straight from a push notification. A Web Push alert about one pending approval, or one owner request of kind `approval` whose two options mean approve and deny, now shows two buttons, **Approve** and **Deny**. A press runs in the service worker: it posts to the owner route the Approvals page already uses, with the owner's session cookie and the Origin check every owner route has, and replaces the alert with the outcome. Tapping the alert opens the Approvals page. No new route and no unauthenticated endpoint exist.

- The push payload carries `answer: {"kind", "id"}` only for one source, on Web Push, not Private alert, while the new owner setting `notification_actions` is on (on by default; Settings → Console, "Answer from notifications"). It carries no option label.
- The worker shows the buttons only where `Notification.maxActions` is at least 2.
- `POST /v1/approvals/{id}/approve` and `/deny` take `"source": "notification"`. `POST /v1/requests/{id}/answer` takes `{"choice": "approve"|"deny", "source": "notification"}`. The console maps the choice to the request's option itself.
- With `source: "notification"` the console refuses the answer `403 forbidden` while the setting is off. A stale alert gets the existing `409`, and the worker says "Already answered or expired. Nothing changed."
- `approval.decided` and `request.answered` carry `source: "notification"` for these answers.

## Decisions

- **The console maps the buttons.** The payload names the request, never its options, and the worker sends `choice`, not a label. The console maps the choice with `protocol.ApproveDenyOptions`: exactly two options, one a whole approving label (approve, yes, accept, go ahead, ok) and one a whole refusing label (deny, no, reject, decline), ignoring case. Anything else gets no buttons, and a `choice` on such a request is `400 invalid`. This keeps option text out of the push payload (notifications.md already keeps answer options from leaving the console), and the console never answers an option nobody mapped.
- **A private alert gets no buttons.** A private alert hides its kind and source, and Approve and Deny would give the kind away.
- **A batch gets no buttons.** The buttons answer one thing, so an alert that groups several sources has none.
- **One owner setting, not a device setting.** The worker cannot read a page's storage, so the console decides what each payload carries, as it does for `unread_badge`. The console also checks the setting on the answer, so turning it off disables the buttons of alerts already on a phone.
- **The toggle lives in Settings → Console**, beside the unread-count setting, with a note that the buttons can run from a locked phone and how to keep them off the lock screen.
- **The approval paths carry the source.** `approve`, `approveRelaunch`, `approveQueued` and `submitQueue` take an `ownerDecision` (login, note, source) instead of separate arguments, so every approval path records the source.

## Tests

- `internal/protocol`: `TestApproveDenyOptions` and `TestOwnerAnswerBodyCheck`.
- `internal/console/notifications`: `TestAnAlertAnswersOnlyOneApprovalOrApproveDenyRequest` covers each case: approval, mapped request, setting off, private, other provider, batch, message, decision, three options, two approving labels, a label that only starts like one. `TestDispatchPutsTheAnswerOnAWebPushAlert` checks dispatch: the approval's kind and ID only, and none with the setting off.
- `internal/console/requests`: `TestTheOwnerAnswersFromAnAlertsButton` checks that the choice maps to the right option in either order, the asker gets that option, and the event records the source (a page's answer records none). `TestAnAlertsAnswerIsRefusedWhenNothingMapsOrTheSettingIsOff` covers a choice on a decision or on three options, bad shapes, a stale alert (`409 request_closed`, answer unchanged) and the setting off (`403`, request still open, the page's answer still works).
- `internal/console/coordinators`: `TestAnApprovalIsDecidedFromAnAlertsButton` covers approve and deny from an alert with the source in `approval.decided`, a stale alert (`409 approval_closed`), another source (`400`) and the setting off (`403`, still pending, the page's deny works and records no source).
- `web/app/notifications.test.js` checks the buttons against `maxActions` (2, 3, 1, 0, missing), invalid answers, the posted route and body for an approval and a request, each outcome line (approved, denied, closed, not found, session required, refused with the console's message, HTTP error, network failure), and that a tap opens the page and answers nothing.
- Browser: `TestAnAlertsButtonsAnswerThroughTheWorker` uses the real service worker in Chromium. It delivers a push over the DevTools protocol and dispatches `notificationclick` in the worker's own target, because no protocol command presses a button. It covers Deny on a launch approval, Approve on a Yes/No approval request, a stale alert, the setting off, and an alert without an answer. It logs `Notification.maxActions = 2`. The headless shell has no notification service, so the test logs that reason and skips there only when browser tests are optional; with `ATC_BROWSER_TESTS=1` it fails and asks for full Chrome or Chromium. Chrome runs with its native notifications off (`NativeNotifications`, `SystemNotifications`), so the alerts stay in Chrome's own notification center. Handed to a desktop's notification service, they expired after a few seconds and dropped out of `getNotifications()` under load. The test gives the dispatched event its own `waitUntil` and waits for the listener's work, because an untrusted event's `waitUntil` throws. It watches what the worker shows by wrapping the registration's `showNotification`. It reads `getNotifications()` only to press an alert already shown, because that call reconciles the alerts with what Chrome displays. Polled while a show or a replacement was in flight, it dropped alerts under load. `TestAnswerFromNotificationsInSettings` turns the setting off and on from Settings on a desk and a phone viewport. Before the next toggle it waits for the panel Settings draws once the save's answer is in, because the store commits before the page has that answer.
- On the base, the node tests fail (6 of them) and the Go tests do not compile, because the fields, the setting and the choice do not exist yet.

## Review fixes

- Merged the current main branch, retaining both notification actions and the new-project economy and idle-stop settings.
- A button leaves its original alert visible until the outcome replaces it. An AbortController aborts after ten seconds, including response-body reading; network failures and timeouts show "Could not reach CodeATC. Tap to check." and open Approvals when tapped.
- A successful queued launch (HTTP 202) says "Approved, queued".
- Launch previews name the worker or role, project and machine; relaunch previews name the worker handle. They read only explicit metadata from the stored request and never include its prompt. Private alerts retain their exact fixed text and omit kind, project, sender and answer buttons.
- Regression tests failed before the timeout, queued wording and launch metadata fixes. Timer tests inject callbacks instead of waiting for wall-clock time. The dispatch test also checks that a detailed launch remains private at a private destination. The real-worker browser test reads the current launch source and checks that its alert names the worker, project and machine; on the pre-fix commit it fails because the alert still has only the fixed waiting text.

## Review validation

- Go 1.26.12 race checks covered protocol, store, console, console/coordinators, console/requests, console/notifications and console/webui on SQLite and Postgres 16 with tmpfs storage. All Postgres package checks passed. SQLite console, requests, notifications, protocol and webui passed as whole packages.
- The broad SQLite store and coordinators runs reached their 30-minute aggregate package budgets while tests were progressing. The store accounted for 348 of 396 cases before the limit; the focused run completed the remaining 48 (46 passed, two Postgres-only skips), yielding 375 passes and 21 skips overall. Coordinators passed 224 of 259 before the limit; the 35 uncompleted or failed cases passed in a focused run. The initial coordinator run also reported an HTTP request deadline in the existing `TestSwitchStopsCoordinatorLaunchInFlight/role_hands_off` case; all five cases of that test passed on the focused rerun. Test condition guards were unchanged. These are complete case-accounting results, not a claim that the original broad SQLite commands exited successfully.
- `node --test web/app/*.test.js`: 606 passed. The queued outcome and abort tests fail against the pre-fix worker; the real-worker launch-description test fails against the pre-fix merge.
- The two X171 browser tests and the existing notification Settings, project notification Settings and alert icon/badge tests passed on both backends using full Chrome for Testing 156.0.8078.4 on Linux, with `ATC_BROWSER_TESTS=1`. The browser reported two notification actions. Selecting the headless shell with browser tests required fails explicitly.
- Loaded stress: all 12 selected Go/browser tests passed 20 runs each on each backend, with `-race` and six busy loops pinned to two CPUs: 480 successful runs, none skipped. The notification Node test file also passed 20 repetitions under six busy loops.
- golangci-lint 2.15.0 reported zero issues; hygiene passed with the private denylist.

## Not done

- Chrome stable was not found on the worker; the browser checks used the full Chrome for Testing build above.
- No real-phone capture: this change sends no notification to a real device. Android's lock-screen behaviour is documented in the spec and the Settings note. It still needs a check on a phone at release.
