# G32 Unread count on the browser tab and the app icon

Branch `feat/unread-badge`. Specs: notifications.md ("The unread count outside the page"), console-api.md ("Settings", "Web UI", "Tests of the UI"), data-model.md ("Settings"), messaging.md ("Owner inbox").

## Scope

The owner asked to see the inbox's unread count outside the page: on the browser tab and, on a phone, on the app icon, behind one setting that is on by default.

- The title becomes `(N) <page> · CodeATC` while N > 0.
- The favicon links point at a `data:` SVG of the mark with a dot that holds the count (`9+` past 9), and get their own files back at 0.
- The installed app's badge is `navigator.setAppBadge(N)` / `clearAppBadge()`, feature-detected, with refusals ignored.
- A Web Push payload carries `unread`, so the service worker sets the badge while the app is closed, and 0 while the setting is off, so a push clears it.
- A Web Push payload carries `inbox: true` when every source of its batch is an inbox message. When the page reads a count of 0, it tells the service worker with the time its read began, and the worker closes the inbox alerts shown before then. That clears the dot Android draws on the icon while a notification is in the shade. Approval, request and failed-session alerts stay.
- Terminal tabs keep their own title, without the count.

The count is `unread` of `GET /v1/inbox`, the number the inbox badge already shows, and it is read on the same live-feed events (no new polling). The setting is read at start and on `console.settings_changed`.

Left to other tasks: a per-device override, and closing notifications for individual messages when only some of them are read.

## Decisions

- **The setting lives on the server, per owner, as the runtime setting `unread_badge`** (boolean, default `true`, Settings → Console, "Show the unread count on the tab and app icon"). The service worker cannot read a page's `localStorage`, and with the app closed it still has to know whether to badge. With the setting off, the console leaves `unread` out of the push payload, so a closed app stays clean. A row in `console_settings` needs no migration. Since the owner is one person, one setting for every device fits.
- **Only Web Push carries `unread`.** The signed webhook's version-1 envelope and the other providers' bodies stay as they were, and the synthetic Test carries no count. The console counts unread messages just before each attempt instead of freezing the count in the encrypted payload, so a retry carries a current number. A private alert carries the count too, because it is a number, not content.
- **Inbox notifications close at 0, whatever the setting.** A notification about messages that have all been read is stale either way. Payload batches don't map onto single messages, so "all read" is the one point at which every inbox notification is known to be stale. Requests, approvals and event notices stay active whatever the inbox's read state, so their alerts carry no `inbox` flag and never close this way. The flag is content-free and set for each attempt, like the count.
- **Only alerts shown before the read close.** The page posts each count with `since`, the time its read began, and the worker closes only inbox alerts whose `shown` time is at or before it. A new message's alert that arrives while the read is in flight stays.
- **The page sets the app badge on every read.** The service worker sets it from pushes too, so a page-side cache of the last value could leave a stale count from a delayed push on the icon.
- **Only the latest read of the setting applies.** `app.js` numbers its reads of `GET /v1/settings` and drops an answer that is not the latest, and a save from Settings applies its own answer at once (`atc:settings-saved`). A failed read keeps the last value; before any value, the default, on. Out-of-order answers of the inbox count are dropped the same way.
- **The Settings panel compares a change with the save's own answer.** Until the redraw after a save, the panel held the values it was drawn with, so a second change before the redraw (the setting turned back on) matched those old values and Save sent nothing. The panel now takes the save's answer as its values at once.
- **The favicon is built from `favicon.svg`**, fetched once, with the dot added in Ground stop 700 (`#c42b2b`) and white text. The page's policy already allows `img-src data:`, and the mark keeps following the colour scheme.
- **Platforms, written into the spec:** the Badging API shows a number on desktop Chrome and Edge installed apps on Windows and macOS, iOS and iPadOS 16.4+ home-screen web apps, and macOS Safari 17+ web apps. Each needs the notification permission, and a closed app's badge changes only on a push. Chrome on Android has no badge number, only the dot that appears while a notification is in the shade.

## Tests

- `node --test web/app/*.test.js`: 454 pass. `web/app/unread.test.js` covers the title, the dot's text, SVG and `data:` URL; the page setting the badge on every read, clearing it and the icon with the setting off, and posting each count with `since`; and `sw.js` with a fake registration and clock: badging from a push's `unread`, nothing more when the value is missing or bad or the API is missing or refuses, the `inbox` flag and `shown` time kept in an alert's `data`, and a count of 0 closing only the inbox alerts shown before the read. An approval's, a request's and a failed session's alert survive it, and so does an inbox alert shown after the read began.
- `go test -race` of `internal/console/notifications`: `TestUnreadCountRidesOnWebPushOnly` (the count on Web Push only, 0 with the setting off), `TestDispatchSendsAFreshUnreadCountAndTheInboxFlag` (dispatch puts `unread` and `inbox` into the sent push, and a retry of the frozen payload carries the count of its own attempt), `TestOnlyInboxSourcesAreAboutTheInbox`; the webhook test asserts it carries no `unread`. Also `internal/console`, `internal/console/webui`, `web` and `internal/store` (`TestUnreadBadgeSetting`, updated defaults) on SQLite.
- Browser: `TestTheUnreadCountShowsOnTheTabAndIcon` covers the title, both icon links and a spy on the Badging API. It checks that turning the setting off and on from Settings removes and restores all three while the messages stay unread, and that reading the inbox clears them. The header, inbox, Settings and notifications browser tests also ran.
- `golangci-lint` 2.15.0 and `make hygiene`.

## Not done

- Postgres for the store package: no Docker on the machine that built this. CI runs it.
- A read on another device closes this device's notifications only once this device's app is open, because the page sends the closing message.
