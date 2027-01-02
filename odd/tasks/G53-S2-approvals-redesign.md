# G53-S2 Approvals redesign

Branch `feat/0016-s2-approvals`. Proposal [0016](../../docs/proposals/0016-messaging-and-approvals.md), slice S2. Specs: owner-requests.md ("The Approvals page"), console-api.md ("Web UI"), work.md ("The Work page", one sentence), demo.md ("The story").

## Scope

The Approvals page is rebuilt as a queue beside the decision, as the proposal and its prototype design it, on the console's real data and with no design flag:

- `web/app/approvals.js` (`LabApprovals`) and `web/app/approvals.css`, a stylesheet of its own so the parallel slices that touch `app.css` do not collide with it. The page reads the open requests and those closed in the last 7 days, the launch approvals, the sessions of the coordinators that asked for a launch, and the projects; no route changes.
- On a desk (1024 px and wider) one frame holds the queue (420 px) and the open decision; choosing a row opens it in the pane and changes the address (`?request=<id>`, `?approval=<id>`) without drawing the page again. The tabs Waiting on you, On coordinators and Decided carry their counts; the kind chips are All, Decisions, Approvals (with the launch approvals) and Checks; a search reads the question, the asker, the project and the item. The queue is sorted by expiry, soonest first.
- A row shows the kind tag, the project chip, the item chip, the expiry (red under an hour, amber under six), the question, the asker's mark (its role's shape in the project's colour) and handle, "via" an escalation, and thumbnails of its files.
- The decision shows the tags and expiry, the question, who asked (role, provider, machine), an escalation as a quote, the whole detail as markdown, and the files. Its answer sits in a footer that stays at the bottom of the pane: the comment, one button per option with its number, all of one weight, and a line that says what goes to whom. Once decided, the pane shows the outcome and, for an answered request, the answer message as the asker received it.
- A launch approval is a decision: the launch is its question, the coordinator its asker, what the owner approves under the asker (machine, provider, model and effort, role and the lane it serves, repository or directory, branch, permission mode, stream, including the one a role launch inherits, which X172 puts in the approval's request as `inherited_stream`, a display name), the prompt its detail, Approve and Deny its options, the comment its note.
- On a phone or tablet the queue is the page and a row opens the decision as its own page (`#/approvals/<id>`, titled Decision, with the back button), the answer at its end.
- The files show in today's inline view (`files.js`) until slice S3's viewer lands: the page calls `LabViewer.card` when `window.LabViewer` exists, and `LabApprovals.hooks.openFile` is where S3 opens a file beside the question. The item chip uses S5's `LabTaskConversation.chip` when it exists.
- `control.js` loses the old page (the project page keeps `approvalList` until S4); `requests.js` keeps the request card, which the Work page draws inline, and loses the page's filters and groups.
- The demo: the Tidewater worker's questions name its item and alternate a decision (with its HTML table) and an approval; a Lumen worker asks its coordinator a check with a markdown file, expiring within the hour, which stays with the coordinator.

X170 (Approvals before Machines), X171 (Approve and Deny on a push) and the badge are unchanged. X172 (`approvals_in_inbox`) changes the inbox, not this page.

## Decisions

- **Keys 1 to 6 (open question 7).** They move focus to an option while focus is anywhere in the decision but not in a field, and Enter presses the focused option. The decision is focusable (`tabindex="-1"`), so a click in it puts focus there. No single key answers.
- **Launch approvals decide with the comment as the note, both buttons of one weight.** Today's card had a primary Approve and a Deny that asked for a note in a dialog; the design puts every option at one weight and the comment in the footer, so Deny no longer opens a dialog.
- **The outcome stays in the pane's flow**, after the files, as the prototype's answered screen shows it; the decision the owner just answered stays open though its tab no longer lists it.
- **The coordinator of a launch approval** is named by its session's handle, read from `GET /v1/sessions` only when a launch approval waits; without it, by `coordinator:<slug>`.
- **The page's title on a phone** is the page's own heading with its line, as the design draws it, so the top bar does not repeat it.

## Tests

- `node --test web/app/*.test.js`: all pass. `web/app/approvals.test.js` is new (27 tests: the entries, tabs, order, kind chips, search, expiry, head, footer lines, outcome, answer body, keys, marks and address; and the page in a tiny DOM: the queue beside the decision, choosing a row, answering a request and a launch approval, a launch approval's facts, refusals, the comment's limit, keys, the coordinators' tab, Decided, an unknown request, the phone, hostile text). Each fails on the base, which has no `approvals.js`. The old page's tests in `requests.test.js` went with the old page.
- Browser: `TestApprovalsQueueBesideTheDecision` (new) at 1440x900 and 390x844, light and dark: the queue's order and counts, the footer not moving while a long detail scrolls, one weight of options, a digit in the comment staying a digit, 2 then Enter answering through the route, the launch approval, and on a phone the decision's page. It fails on the base (no queue). The existing browser tests of the area pass: `TestApprovalsComeBeforeMachines`, `TestTheThemeFollowsTheSystemScheme` (now waits for the decision), `TestAnHTMLArtifactCannotActAsTheOwner` (now in a desk's window, where `?request=` stays the address), `TestTheFilesTabInABrowser`, `TestABrowsedHTMLFileCannotActAsTheOwner`, `TestTheHeaderIsOneRowOnADesk`, `TestStreamForms` and `TestStreamSettingsShowLeads` (now open the launch approval to read its facts), `TestOwnerBlockersOnTheWorkPage`, `TestTheProjectPageBySlugInABrowser`.
- Stress: `scripts/stress.sh -tags browser -run '^TestApprovalsQueueBesideTheDecision$' ./internal/integration/browser` passed 20 runs with `-race` beside two busy loops (macOS, no `taskset`).
- `go test -race ./internal/demo/` passes except `TestTheDemoStartsAndStopsCleanly`, which times out waiting for the demo to be ready on the macOS machine this ran on, on the base too; CI runs it on Linux. `golangci-lint run --build-tags browser` on the changed packages: no issues. `make hygiene`: passes.

## Review fixes (round 2)

The review asked for changes; each item is fixed.

- **The Decided history is read newest first (must 1).** `GET /v1/approvals` takes `order=desc` and `closed_since`; the page reads the launch approvals settled in the last 7 days, newest first, up to 1000, so a console with more than a page of older approvals still shows its latest decision. A launch approval the lists do not hold (decided more than 7 days ago) is read from `GET /v1/approvals/{id}`, not `/v1/requests`; the address `?approval=` asks that route first, and `#/approvals/<id>` asks the request route, then the approval route. A failed read of the history shows its error.
- **Nothing that waits is hidden (must 2).** The open requests are read apart from the history, following `next` to the end (no page cap); `GET /v1/requests` takes `state=closed` (answered, expired and canceled, those closed since `closed_since` when it is set) for the history. A read that fails says so and the queue never reads as empty.
- **An unknown or gone decision says Not found (must 4).** The first draw always runs (the drawn signature starts null), so `#/approvals/<unknown>` ends on "Not found. It may already have been answered, or the console does not know it." instead of Loading, on a phone and in a desk's pane.
- **Expiry labels move every minute (should 5).** A phone's decision page and a desk's pane and queue update their expiry labels each minute, and on each unchanged read, without drawing the decision again.
- **The stream a role launch inherits (must 3).** X172 is on main and merged here: the approval's request carries `inherited_stream`, which the page shows as the launch's Stream. The test no longer supplies the field by hand (the page reads only the request's); `TestApprovalOfARoleLaunchNamesTheStreamItInherits` makes a real supervised `for_lane` role launch through the console and reads the fact in the browser, on a desk and a phone.

Tests: `web/app/approvals.test.js` grows by six tests (open requests across pages equal the badge's count, a failing read, a busy console's latest decision, a deep link to an old launch approval on a desk and a phone, Not found, the minute timer); each fails on the previous page. Go: `TestListApprovalsNewestFirstAndSettledSince`, the closed read in `TestAskerCountsAndOpenDeadlines`, and route checks in `TestSupervisedLaunchWaitsForApproval` and the requests route test. Browser: `TestApprovalsPageOnABusyConsole` (110 decided launch approvals and one 20 days old, on a desk and a phone).

## Task-link integration review

The merged task-conversation UI uses the shared task chip in both the queue row and decision pane. Preserve its item ID element and let chip clicks reach the Work sheet without selecting the queue row. The request API already supplies `item`; no inference from a session’s current work is needed. The Node harness now loads the shared chip implementation.

Task Conversation and Inbox links keep `#/approvals?request=<id>` on a desk and rewrite to `#/approvals/<id>` on a phone, matching the existing responsive page. The browser tests assert both addresses and navigate back through the queue chip on a desk and decision chip on a phone. The work, messaging, console API and owner-request specs describe the same behavior.

Validation for the task-link review: all 645 Node tests pass; `go vet ./...`, `make lint` and `make hygiene` pass; `go test -race ./internal/console/... ./web/...` passes on SQLite and Postgres. The browser selection `Approval|Request|Override|TaskConversation|ProjectPage|Inbox` passes with `-race` on both backends. The two fixed tests also pass in Chrome stable; screenshots cover desktop and phone in light and dark schemes. Stress uses Chrome stable, `-race`, 20 repetitions and CPU loaders on both backends.

## Not done

- The artifact viewer, files as cards, and the document beside the question: slice S3.
- A project's Approvals tab: slice S4. Notes and answering with notes: slice S6.
