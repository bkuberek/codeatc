# X106 Inbox marks only what it shows, the live feed keeps reconnecting, the session list applies only its latest read

Branch `fix/x106-inbox-and-live-feed`. Specs: console-api.md ("Web UI": what the views read, the session table, the inbox), messaging.md ("Owner inbox").

## Scope

Three web UI bugs found by a hunt of the web UI.

1. **The inbox marked read messages it hid.** Under "Only what waits for me" the view draws only the messages that wait for the owner, but `markShown` in `web/app/messages.js` marked every unread message it had loaded. A notice that arrived while the filter was on was marked read without being seen, and the badge dropped. `markShown` now marks the unread messages of `shown()`, and turning the filter off marks what it then shows.
2. **The live feed stopped reconnecting after one failed session check.** When the browser gives up on the event stream, `web/app/live.js` asks `GET /v1/session` after 5 seconds and opens the stream again when it answers. A failure (the console restarting behind its proxy, a 502) scheduled nothing, so the page stayed on its fallback polls until a navigation or a reload. A failure other than `401 session_required` now asks again, the wait doubling from 5 seconds up to 60. A signed-out browser stops asking, since the API call already sends it to sign in, and a check that fails after a view has opened the stream again stops too.
3. **A stale `GET /v1/sessions` answer overwrote a newer one.** The machine filter and Show ended are applied only by the server, and `load()` in `web/app/sessions.js` applied every answer in the order answers arrived. An older, slower read (every machine, or with the ended sessions) could come back over the answer to the owner's latest choice, in the list and on the radar. Each read now has a number, and only the latest read's answer, or failure, is applied and drawn.

The task changes no route and no visible layout, so it has no screenshots.

## Decisions

- The reconnect backoff doubles from 5 to 60 seconds and has no limit on attempts: the installed phone app stays open for days, and a check a minute costs nothing.
- An older session read that fails is ignored like one that answers, so it neither replaces the drawn list with an error nor toasts on the radar.

## Tests

- `node --test web/app/inbox.test.js web/app/live.test.js web/app/sessions-reads.test.js`: the new tests failed on `main` (the inbox marked `N1` read; no second stream opened; the ended `S9` came back, and an older read's failure replaced the list) and pass with the fix. The signed-out case passes on both, as a control.
- `node --test web/app/*.test.js`: all pass.
- Browser tests of the inbox, sessions list and radar areas (`-run 'Radar|Inbox|Session|Nested|Notice|Message|Unread|Override|Header'`), which run at desk and phone sizes: pass.

## Not done

Nothing. No browser test was added: the three fixes are logic that the node tests drive directly, so the stress gate does not apply.
