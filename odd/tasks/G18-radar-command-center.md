# G18 Radar command center

Branch `feat/radar-command-center`. Specs: messaging.md ("Conversation with a session", "Owner broadcasts", "Guards"), console-api.md ("Messages", "Broadcasts", "Action buttons", "The radar", "Tests of the UI"), data-model.md ("Messages", "Migrations", "Event catalog"), security.md ("Guardrails for agents", "Audit").

## Scope

The owner can message a session from the Sessions radar but cannot see its answer without leaving for the inbox, and cannot message several sessions at once. This task makes the radar, normal and full screen, a place to talk to the fleet:

- **Conversation in the panel.** A pinned session's conversation with the owner, both ways, newest at the bottom, with older pages, live updates from the existing event stream, a composer that sends to the session, and a link to the inbox. A new route serves it: `GET /v1/sessions/{lane_id}/messages`.
- **Open as an icon button.** The card's Open uses the standard icon button of the other card actions, in the Sessions and Work radars.
- **Owner broadcasts.** One message to every live session that matches a filter (role, project, machine, state) or to sessions chosen on the radar, with a live preview of recipients and skipped sessions, a confirmation that names the count, one message per recipient through the normal owner send, and a broadcast ID that groups delivery and replies. New routes: `POST /v1/broadcasts/preview`, `POST /v1/broadcasts`, `GET /v1/broadcasts`, `GET /v1/broadcasts/{id}`; new pages `#/broadcasts` and `#/broadcasts/{id}`; a Broadcast button on the Sessions page.
- **Chosen sessions.** Shift, Ctrl or Cmd click, Space, or taps while the composer is on Chosen pick up to 50 sessions for one broadcast.
- **Storage.** No migration; the event `message.broadcast_sent` records each broadcast.
- **Frame controls.** The radar's options fit the frame and the visible viewport (selects and chips wrap, the options scroll inside, bounded by the scope and the room in view), and where the right corner's controls would reach the circle, Filters stands alone in the top-left corner and the circle's radius keeps its rim clear of every group of controls.

Agents' `project:` messages, the inbox's existing flows and the daemon's send route are unchanged. An owner `project:` message that reaches the console through a machine route (the local socket or `atc`) takes the broadcast's cap and rate, as the first decision below under "Review fixes" says.

## Decisions

- **The conversation lives in the radar's existing panel.** It adds no layout: side panel on a wide desk, beneath the scope in portrait frames, the owner-toggled drawer otherwise, so it never covers the scope outside the drawer the owner opens. While a text field has the focus, the frame does not relayout on a height decrease, so a phone's keyboard does not flip the panel between layouts.
- **Only a pinned session shows its conversation.** A hover preview loads nothing, and a pin settles for 250 ms before reading, so moving across blips sends no burst of requests.
- **The conversation is owner and session only.** Peer messages and console notices stay in the threads. It needs no index: `messages_to_lane` and `messages_from_session` serve its two halves.
- **The panel's send replies to the newest message that waits for the owner,** so the conversation closes what it answers as the inbox's Reply does; the owner can turn that off for one send. It never replies to an approval's or an owner request's message.
- **Open takes a new `open` icon** (an arrow leaving a box) through `UI.action`, so it matches Message and Terminal.
- **Role filter values** map to `sessions.role`: `coordinators` is `coordinator`, `workers` is `worker`, `roles` is any project role's slug (planners, reviewers, folder managers), with `role_slug` to narrow to one, `driven` is the owner's own sessions, and `all` (the default) is `coordinator`, `worker` and every project role, and excludes `driven`. The owner's own sessions are selected only by `driven` ("My own sessions") or by naming them in `lanes`, chosen on the radar. Planners and reviewers share one filter because roles are per project and named by the project; the slug narrows it.
- **State filter** takes the live discovery states `starting`, `working`, `waiting_for_input` and `idle`; none selected is any live state. Nested sessions are left out unless asked for, as the Sessions page hides them. Project is one project or all.
- **Skipped sessions are listed with a code:** `not_started` (a pending launch), `no_route` (no delivery route), and, for chosen sessions, `ended` and `not_found`. Paused projects, hands-off and unreachable machines do not skip: owner messages are never held by a kill switch, and a message to an unreachable machine waits for it. The preview flags them.
- **The send names the confirmed recipients.** The console resolves the selection again and refuses with `409 recipients_changed` and a fresh preview when the set differs, so nobody is messaged whom the owner did not see.
- **Limits:** at most 50 recipients per broadcast (the inbox's limit for answering together) and 30 broadcasts in any 60 minutes, counted from the newest 31 `message.broadcast_sent` events so the check reads a bounded number of rows.
- **Smallest schema change.** The rows already carry `broadcast_id`; the selection and skipped sessions go into the event under subject kind `message`, which the events check already allows. No migration ships: broadcast lookups read `messages` by `broadcast_id` without a dedicated index. Each row's `address` is `lane:<recipient lane id>`.
- **Grouping:** a message that answers a broadcast's row carries `reply_to_broadcast_id` in every message view, and the broadcast's page lists each recipient's row and replies. The broadcast list reads the events, so it shows the broadcasts sent through the broadcast route.
- **Browser only:** the routes are owner routes behind the session cookie and the Origin check; no `atc` command, MCP tool, socket route or daemon route reaches them, because `atcd`'s socket can be fooled into taking an agent for the owner.
- **Multi-select gesture:** modifier clicks and Space choose at any time without moving the pin; on touch, the composer's Chosen mode turns taps into toggles. The set lives in memory, at most 50, and drops sessions that end.
- **Entry points:** a fourth frame control, Message sessions (with M), on Sessions Radar only, beside the Sessions page's Broadcast button, so the composer is reachable in full screen, where the page header is hidden.

## Review fixes

The review of the first version changed these things.

Messaging and specs:

- **Owner `project:` messages through a machine route are capped.** The local socket and `atc` cannot tell the owner from an agent that passes for the owner, so a `project:` message that arrives that way takes the broadcast cap (50 recipients) and the owner's 30 an hour, shared with browser broadcasts. It writes `message.broadcast_sent`, so it appears in `GET /v1/broadcasts`. A browser `POST /v1/messages` with a `project:` address and schedules are not capped. What remains is stated in messaging.md and security.md: a caller that passes for the owner at the local socket can send unlimited single messages, held only by a project's 300 an hour.
- **One path for both sends.** `sendIn` and `broadcastIn` share `outgoing`, `createRows`, `appendBroadcastSent`, `rateRefusal` and `capRefusal`, so the two cannot drift apart on the cap, the rate or the event.
- **Concurrent and repeated sends store once.** Broadcasts with one ID sent at once store one set of rows, and broadcasts racing for the last rate slot store exactly one. A retry with another body answers what was stored. A refusal for size (413) comes before the check for a reused ID.
- **Selection checks.** Recipients of the same size as a broadcast's other members are refused when the members differ, and a chosen session named twice is refused.
- **Partly purged broadcasts.** A broadcast whose rows are gone in part lists the bodies that remain, with `counts.purged` for the rest. Chosen sessions that were skipped are listed in the order the owner named them, and duplicate answers follow event order.
- **Spec text.** console-api.md documents `lanes` and `not_found`, the sort order and the order of refusals. messaging.md lists the `MessagesByBroadcast` partial index as an open question.

Web UI:

- A failed sessions read keeps the composer open and shows a toast. Send waits for the preview of a changed selection, and chosen rows and the source buttons update in place; Close returns the focus.
- Toasts mount inside the fullscreen element, so they show in full screen.
- The conversation stops watching the last message when the pin changes. A send in flight survives a cancel, text typed during a send is kept, and `loadOlder` uses tickets so a late page cannot replace a newer one.
- The message list is `role=log` without a live region of its own; a separate announce region speaks new messages. Send stays off until `retry_after_ms` passes after a rate refusal.
- `layoutHeight` freezes only while the viewport is shorter than before, so a phone's keyboard does not flip the layout and a taller viewport still relayouts.

## Integration with current main

Branch `g18-integrate` merges current `main` into the command-center feature without rewriting its history. The integration keeps both sides of the radar-selection test: G18's captured canvas rim and CI6's atomic button activation. Protocol errors retain both recipient-change and checkout-clone refusals. Styles and embedded assets retain the command center and repository checkouts.

The command-center and refusal tests, including fullscreen toasts, use CI6's shared predicate and atomic button helpers. Geometry predicates wait through navigation, while canvas selection, modifier clicks, touch gestures, and native fullscreen activation keep their input semantics. The Work view waits for its rendered cards and selected view instead of fixed sleeps. Existing seeded browser worlds and stable-name shards remain in use.

The owner's `project:` sends from a shell remain visible in `GET /v1/broadcasts`. G18 introduces no migration; main's SQLite baseline and subsequent migrations and all Postgres migrations remain unchanged.

## Tests

The task lands when these pass:

- `go test -race ./...`, with the messaging module's broadcast and conversation tests and the store's migration tests on SQLite and Postgres ([messaging.md, "Tests"](../../docs/specs/messaging.md#tests)).
- `node --test web/app/*.test.js`, with `conversation.test.js` and `broadcast.test.js`.
- `go test -tags browser ./internal/integration/browser/ -run 'TestRadarCommandCenter|TestRadarOptionsFitTheScreen|TestRadarControlsClearTheCircle|TestTheSessionsRadarInABrowser|TestRadarPhoneLandscape|TestRadarOperations'`, with screenshots in light and dark, desk and phone, normal and full screen. The browser tests run in the headless shell and in Chrome stable.
- The review fixes add or change these tests:
  - Go, in the messaging module: `TestOwnerProjectMessageFromAShellIsCappedAtFiftyRecipients`, `TestOwnerProjectMessagesFromAShellShareTheBroadcastRate`, `TestBroadcastAndConversationRoutesAreOwnerOnly` (changed), `TestBroadcastsWithOneIDSentAtOnceStoreOnce`, `TestBroadcastsRacingForTheLastRateSlotStoreExactlyOne`, `TestBroadcastRefusesRecipientsOfTheSameSizeWithOtherMembers`, `TestBroadcastRefusesAChosenSessionNamedTwice`, `TestBroadcastRetryWithAnotherBodyAnswersWhatWasStored`, `TestBroadcastWhoseRowsAreGoneInPartShowsTheRest`, `TestBroadcastRateIsThirtyAnHourOnTheStoreClock` (changed).
  - Browser, in `internal/integration/browser/radar_refusals_test.go`: `TestRadarKeepsTheComposerThroughAFailedRead`, `TestRadarBroadcastGuards`, `TestRadarComposerKeepsTheFocus`, `TestRadarToastsShowInFullScreen`, `TestRadarShowsHostileMarkupAsText`. `TestRadarCommandCenter` changed: it no longer retries a press.
  - Node: `web/app/toasts.test.js`, with additions to `broadcast.test.js`, `conversation.test.js` and `radar.test.js`.
- `make hygiene`.

The specification step ran `make hygiene`, which passed.

### Integration checks

The integration verified the affected packages rather than running the full Go suite:

- `scripts/test-packages.sh check`: 79 packages classified exactly once.
- `mise x golangci-lint@2.15.0 -- make lint`: no issues.
- `node --test web/app/*.test.js`: all 382 tests passed.
- `go test -race` for `cmd/atc`, `internal/console/messaging`, `internal/console/coordinators`, `internal/console/webui`, `internal/daemon`, and `internal/store`: passed on SQLite and Postgres. Protocol tests also passed on SQLite; the embedded web assets package compiled.
- The whole `internal/integration/browser` package with `-race -tags browser`: passed on SQLite with the headless shell and on Postgres with Chrome stable. All ten changed browser tests also passed on SQLite with Chrome stable. Screenshots cover command-center layouts, broadcast pages, and fullscreen toasts.
- All ten changed browser tests passed ten loaded repetitions each on Postgres with Chrome stable and `-race`, pinned to CPUs 0 and 1 beside two busy loops: 100 top-level passes, no failures or skips. When the browser gate was reduced from 20 to 10 repetitions, one complete passing round was preserved and followed by a successful nine-round invocation of `scripts/stress.sh`.
- Postgres used a disposable tmpfs container. Go tests used temporary home directories. SQLite migrations remain contiguous from the baseline 0020 through 0041, and Postgres migrations from 0001 through 0041; neither backend has migration changes from G18.

## Integration with notice replies

Merged current main into `feat/radar-command-center`, retaining G18's owner-only broadcast routes, cap of 50 recipients, shared budget of 30 broadcasts per hour, broadcast IDs, and audit events for owner `project:` sends from a shell. The four conflicted specs combine the broadcast and notice contracts. The messaging guard and send path retain structured owner notices and the console destination while sharing G18's message-row creation and broadcast recording. The broadcast path also uses structured owner notices when a project holds its messages.

G22's acknowledgement replies still go to the console, and owner replies to notices retain the same-project live-coordinator fallback. The interaction exposed two queries that treated every lane-less message as owner mail. Conversation and broadcast-reply queries now require `address = 'owner'`, so console acknowledgements stay in their threads without appearing in the owner's conversation or a broadcast's replies. The messaging spec states both exclusions. No migration is added; main's migration 0042 remains intact.

`TestBroadcastAndNoticeRepliesStayInTheirOwnDestinations` sends a broadcast reply and an acknowledgement reply in one thread. It checks their destinations, the inbox, broadcast grouping, the session conversation, and that the thread retains both replies.

Integration validation:

- Whole packages `internal/console/messaging`, `internal/store`, and `cmd/atc` passed with `go test -race` on SQLite and on a disposable tmpfs Postgres 16 database, under temporary home directories with Go 1.26.12.
- `TestRadarCommandCenter`, `TestRadarOptionsFitTheScreen`, and `TestANoticeOfTheConsoleTakesAReplyInTheInbox` passed once each with `-race -tags browser` on SQLite and Chromium headless shell. No browser test changed during this integration; no new screenshots were captured.
- The new interaction test passed 20 consecutive repetitions on each database with `-race`, pinned to CPU 0 beside a CPU loader, using `scripts/stress.sh`.
- `node --test web/app/*.test.js`: 384 passed. `mise x golangci-lint@2.15.0 -- make lint`: no issues. `make hygiene`: passed with the configured private denylist, also checked after the merge commit.
- The full Go suite was left to CI. The separate CI stress chunk budget fix is outside this merge.

## Not done

- A provider filter and a "No project" filter for broadcasts: the request named role, project, machine and state.
- Choosing several sessions in the Sessions list view: the list's dialog offers the filter only.
- A kind or expiry choice in the composer: the routes take them, and the UI sends an instruction with the default expiry.
- The owner's `project:` messages from the browser's New message dialog stay single sends of their own, not capped and not listed on the Broadcasts page; their rows still share a `broadcast_id`, and `GET /v1/broadcasts/{id}` shows them. Only `project:` messages that arrive through a machine route are counted as broadcasts.
- A caller that passes for the owner at the local socket can still send unlimited single messages, held only by a project's 300 an hour ([security.md](../../docs/specs/security.md)).
- A partial index on `messages (broadcast_id, created_at) WHERE broadcast_id IS NOT NULL`, for the broadcast pages and the retry check of every send. It goes in a later migration; this task ships no migration.
