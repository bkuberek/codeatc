# X172 Approvals show on the Approvals page, not also in the Inbox

Branch `fix/x172-approvals-not-in-inbox`, merged with `main` through migration 0061. Specs: owner-requests.md ("Messages of a request", "Escalation", "The Approvals page", "Data", "Tests"), coordinators.md ("Autonomy", "Approval notification attention"), messaging.md ("Owner inbox", "Owner requests in the inbox"), notifications.md ("Sources and attention"), console-api.md ("Settings", "Web UI"), data-model.md ("Settings", "Approvals").

## Scope

A launch approval and an owner request that waited on the owner each also wrote a message to the owner's inbox. The owner had to look in two places and dismiss the message after deciding on the Approvals page.

- **The setting.** `approvals_in_inbox`, a runtime setting (a row of `console_settings`): a boolean, off by default and after a reset. It is in the store's registry, the memory copy, `GET` and `PATCH /v1/settings` (with its default in `defaults`), `console.settings_changed` and the Settings page as "Also show approvals in the Inbox".
- **Off, the default.** A launch or relaunch approval, a request asked to the owner, and a request escalated to the owner (by its coordinator or by the console) write no message to the owner's inbox; the request's `owner_message_id` stays empty. The Approvals page, its badge and the decisions are unchanged. The coordinator's message of a request, the asker's notices, the answers and the coordinator's notice of how an approval ended are unchanged. Notices of the console, a session's plain messages and a coordinator's instructions stay in the inbox.
- **On.** Every message is written as before the setting existed.
- **Copies that wait.** The store settles the messages of the owner's inbox that wait on a pending approval or a request at the owner when the setting is off: `replied` with "Moved to the Approvals page.", marked read, never deleted, the approval and request untouched. The `PATCH` that turns the setting off does it before answering, and each expiry sweep does it for what is left, so an upgraded console's inbox is clean after its first sweep.
- **Approval notices.** The coordinator's notice of an approval's end was owed while the approval's inbox message still waited. An approval can now have no message, so migration 0062 (`0062_approval_noticed.sql`, both dialects) adds `approvals.noticed_at`: the notice is owed until it is set. The migration sets it for the approvals that are over and whose message does not wait.
- **Needs attention.** The Sessions page's banners and the radar's Needs attention counted a request that waited on the owner only through its inbox message (`awaiting`). With no message they would show nothing, so they gain a row "<n> requests wait for your answer" (to `#/approvals`) from `at_owner` of `GET /v1/requests`, read again on each `request.` event (`LabRadar.inboxRows` takes the count as a third argument). With the setting on the same request is also in the Inbox row, as a launch approval already is in both rows.
- **Push notifications.** A request's and an approval's push job is written with it and never needed a message. Reading an inbox message ended the push of the request or approval it carries; that check now applies only when the message exists (a request with no `owner_message_id` no longer falls back to the coordinator's message of the same ID). Acknowledgement, decision and expiry end the push as before. The service worker is untouched.

## Decisions

- **Off by default, with no migration of the setting.** The owner asked that approvals leave the inbox; the row's absence is off. Owners who want the copies set the setting.
- **Hide, do not delete.** Settling keeps the message as history and ends its waiting and unread counts; deleting would break the thread and the event log's subjects.
- **The setting is read in the writing transaction**, from the row, not the memory copy, as `project_worker_cap_max` is, so a setting change and a request cannot cross: the events lock serializes them.
- **A copy keeps its state when the setting flips on**: none is written for an approval that already has none.
- **A settled copy is marked read.** The inbox's unread count reads `read_at`, not the state; a settled copy left unread would still count. The push of a request or approval whose copy was settled and not yet sent is suppressed as a read message's is; this touches only the items open at the moment the setting is turned off or the console upgrades.
- **Migration 0062**, renumbered without changing its contents after merging migrations 0057 through 0061 from main. Both dialects remain contiguous.

## Tests

- `internal/store`: `TestApprovalsInInboxSetting`, `TestARequestAtTheOwnerHasNoInboxMessageWithTheSettingOff`, `TestAnEscalatedRequestHasNoInboxMessageWithTheSettingOff`, `TestHideApprovalCopiesSettlesOnlyWhatWaits`, `TestAnApprovalWithNoInboxMessageOwesItsNoticeUntilItIsRecorded`, `TestAnApprovalsPushStaysActiveWithoutAnInboxMessage`; the existing request tests that asserted the copy set the setting on.
- `internal/console`: `TestApprovalsInInboxRoute` (GET, PATCH, refusals, events, reset).
- `internal/console/coordinators`: `TestASupervisedLaunchHasNoInboxMessageByDefault` (no message, inbox empty, the pending list, a deny tells the coordinator once), `TestTurningTheSettingOffSettlesAnApprovalsInboxMessage`; the existing supervised launch, relaunch, role launch, redaction and reply tests set the setting on.
- `internal/console/requests`: `TestRequestsAtTheOwnerStayOutOfTheInboxByDefault` (asked and escalated, the answers reach the askers), `TestTurningTheSettingOffMovesOpenRequestsOffTheInbox`.
- `web/app/radar.test.js`: `inboxRows` with the requests count.
- Browser: `TestApprovalsShowOnTheApprovalsPageAndNotInTheInbox` (both on the Approvals page with a badge of 2, none in the Inbox, the Settings check box on and off); `TestARadarPressSurvivesARedraw` and `TestTheSessionsRadarInABrowser` set the setting on or count the request row, because they needed an owner item.
- Each new Go test failed before the change: on the base the test packages do not compile (the setting and the store methods are missing), and with the setting forced on in the code (the old behaviour) the tests of the off case fail.
- Commands: `go test -race` of `internal/store`, `internal/console`, `internal/console/{coordinators,requests,messaging,terminal}`, `internal/integration` on SQLite, and of `internal/store`, `internal/console`, `internal/console/{requests,coordinators,messaging}` on Postgres 16 in tmpfs; the other `internal/console/...` packages, `cmd/...` and `internal/mcpserver` on SQLite; `node --test web/app/*.test.js`; the browser tests of the new page, Settings, the Sessions radar, its presses and the Files tab on Chrome; `golangci-lint run --build-tags browser`; `make hygiene`.


### Linux integration review

- Merged main through migration 0061. Renamed the approval migration to 0062 in both dialects, with byte-for-byte identical SQL; migration numbering remains contiguous (SQLite starts at baseline 0020). Migration-version assertions read the embedded migration list, so no fixed count needed changing.
- Kept the economy defaults and Settings panels alongside `approvals_in_inbox`, the budget-guard alerts alongside the request attention row, the stream context in launch approvals, and the current Approvals navigation wording.
- Updated the command-center and radar-stage browser fixtures' settling conditions to count owner requests from the API as well as messages and launches. The stream and lead approval fixtures explicitly enable Inbox copies because they assert on their text.
- All seven requested packages passed with `go test -race` on SQLite and Postgres 16 in tmpfs: store, console, requests, messaging, coordinators, webui and integration.
- JavaScript: 598 tests passed. Lint passed with zero issues; hygiene passed with the private denylist.
- The broader radar regression selection passed all 51 tests after the shared fixture corrections.
- The five requested browser tests passed on Linux; the command-center test also passed all ten viewport/theme cases in Chrome stable.
- The full command-center browser test passed 20 consecutive loaded runs with `-race` in Chrome stable: all ten viewport/theme cases each time, 200 cases total.
- The four radar-stage fixture tests also passed 20 consecutive loaded runs each with `-race` in Chrome stable.
- The approvals browser test passed 20 consecutive runs with `-race`, six busy loops on two pinned cores. The two updated coordinator fixtures passed 20 consecutive loaded runs each on SQLite and Postgres.
- `TestTheDemoStartsAndStopsCleanly` passed on Linux in 146 seconds, including writing usage history and setting the fleet fixtures.

## Not done

- The demo recording script (`scripts/demo-record`) still describes the Inbox as holding the questions that wait for an answer; its world asks the owner with the setting off, so its Inbox shot shows fewer waiting messages. It was not changed or run.

- The notification actions from X171 are included by the later main merge and retain their independent runtime setting.

## Approval review fixes

Merged the notification actions from main, preserving both runtime settings and making the notification record conditional on an inbox copy existing.

- The Approvals card now shows the repository, role, served lane, permission mode beside the project default, and inherited stream, in addition to machine, provider, model and launch options. A role approval stores `request.inherited_stream` as the inherited stream's display name. The coordinator tests cover the stored approval with the default setting off; the browser checks all the card's facts with no inbox copy.
- A hidden inbox copy still clears its inbox unread badge, but its `replied` state and fixed settling reply distinguish automatic hiding from owner attention. Notification dispatch ignores the automatic read for both requests and approvals. Regression coverage includes turning the setting off during collection, the default-off upgrade sweep, and pending pushes of direct and escalated owner requests.
- Outcome settlement claims `noticed_at` once and sends the coordinator's notice only when exactly one approval row changed. A concurrent decision-handler and supervisor test holds both notice snapshots before either claim and asserts one notice.
- Migration 0062 adds a partial index for the default-off inbox sweep in both dialects. Its migration test covers admitted copies, replied copies, retention-deleted copies and a pending approval.
- Turning the inbox setting off settles copies inside the settings hooks transaction. A later hook refusal rolls back both the setting and the copies; a successful PATCH answers only after they settle.

### Review validation

- All eight requested packages passed with `go test -race` on SQLite and Postgres 16 in tmpfs: store, console, requests, messaging, coordinators, notifications, webui and integration. The successful broad suites used task-owned scratch directories on disk after the shared temporary filesystem's user quota blocked earlier builds.
- All 606 JavaScript tests passed. Lint passed with zero issues; hygiene passed with the private denylist.
- The approvals page, Approvals navigation and both notification-action browser tests passed on both database backends in full Chrome. The approvals page and notification-action browser tests each passed 20 consecutive loaded runs with `-race` on both backends.
- Every new or changed Go regression test passed 20 consecutive loaded runs with `-race` on SQLite and Postgres, including the concurrent decision-handler/supervisor notice test, the pending-push dispatch test, the settings rollback test and the migration backfill test.

### Atomic outcome notice settlement

The decision handler and supervisor can settle the same approval concurrently. Claiming its outcome before writing the notice let a decision return while the winning supervisor still owed its message, and a crash in between lost the notice permanently.

Settlement now claims the approval and inserts the coordinator's outcome notice in one store transaction, using the existing system sender sequence. A missing requester or a requester that is no longer live commits only the claim. A failed notice write rolls back the claim; a competing caller that changes no row inserts nothing. The winner pokes delivery after commit. The existing watch poll reads persisted desired state again, recovering a lost poke.

A deterministic regression holds the decision handler after its snapshot, lets the supervisor win, and holds the supervisor immediately after commit before its delivery poke. It asserts that the claimed approval and exactly one notice are already visible, then releases both callers and verifies another supervisor pass writes no duplicate. The immediate decision tests wait for one notice and check again after supervisor work, with no fixed sleep.

Validation of atomic settlement:

- All seven packages passed with race detection on SQLite and Postgres 16 in tmpfs: store, console, coordinators, requests, notifications, messaging and integration. The coordinator package passed again after the final test edits on both backends.
- All five outcome tests passed 50 consecutive runs each on each backend with race detection, six busy loops pinned to two cores (500 passing executions total): the three reported failures, the existing concurrent settlement test and the new supervisor-winner regression. No skips or race reports.
- Lint passed with zero issues, including browser-tag compilation. No web code or browser tests changed; the existing browser fixture correction is retained.
