# G32 Unread count on the browser tab and the app icon

Branch `feat/unread-badge`. Specs: notifications.md ("The unread count outside the page"), console-api.md ("Settings", "Web UI", "Tests of the UI"), data-model.md ("Settings"), messaging.md ("Owner inbox").

## Scope

The owner asked to see the inbox's unread count outside the page: on the browser tab and, on a phone, on the app icon, behind one setting that is on by default.

- The title becomes `(N) <page> · CodeATC` while N > 0.
- The favicon links point at a `data:` SVG of the mark with a dot that holds the count (`9+` past 9), and get their own files back at 0.
- The installed app's badge is `navigator.setAppBadge(N)` / `clearAppBadge()`, feature-detected, with refusals ignored.
- A Web Push payload carries `unread`, so the service worker sets the badge while the app is closed.
- When the page reads a count of 0, it tells the service worker, which closes every notification it showed. That clears the dot Android draws on the icon while a notification is in the shade.

The count is `unread` of `GET /v1/inbox`, the number the inbox badge already shows, and it is read on the same live-feed events (no new polling). The setting is read at start and on `console.settings_changed`.

Left to other tasks: a per-device override, and closing notifications for individual messages when only some of them are read.

## Decisions

- **The setting lives on the server, per owner, as the runtime setting `unread_badge`** (boolean, default `true`, Settings → Console, "Show the unread count on the tab and app icon"). The service worker cannot read a page's `localStorage`, and with the app closed it still has to know whether to badge. With the setting off, the console leaves `unread` out of the push payload, so a closed app stays clean. A row in `console_settings` needs no migration. Since the owner is one person, one setting for every device fits.
- **Only Web Push carries `unread`.** The signed webhook's version-1 envelope and the other providers' bodies stay as they were, and the synthetic Test carries no count. The console counts unread messages just before each attempt instead of freezing the count in the encrypted payload, so a retry carries a current number. A private alert carries the count too, because it is a number, not content.
- **Notifications close at 0, whatever the setting.** A notification about messages that have all been read is stale either way. Payload batches don't map onto single messages, so "all read" is the one point at which every notification is known to be stale. The page posts each count it reads, and the worker acts only on 0.
- **The favicon is built from `favicon.svg`**, fetched once, with the dot added in Ground stop 700 (`#c42b2b`) and white text. The page's policy already allows `img-src data:`, and the mark keeps following the colour scheme.
- **Platform limits, written into the spec:** the Badging API shows a number on an installed app of desktop Chrome or Edge, and wherever else a browser supports it. Chrome on Android has no badge number, only the dot that appears while a notification is in the shade.

## Tests

- `node --test web/app/*.test.js`: 451 pass, including the new `web/app/unread.test.js` (title, dot text, SVG and `data:` URL; `sw.js` badging from a push's `unread`, nothing when the value is missing or bad or the API is missing or refuses, and closing every notification at 0).
- `go test -race` of `internal/console/notifications` (new `TestUnreadCountRidesOnWebPushOnly`; the webhook test asserts it carries no `unread`), `internal/console`, `internal/console/webui`, `web`, and `internal/store` (new `TestUnreadBadgeSetting`, updated defaults) on SQLite.
- Browser: the new `TestTheUnreadCountShowsOnTheTabAndIcon` covers the title, both icon links and a spy on the Badging API. It checks that turning the setting off and on from Settings removes and restores all three while the messages stay unread, and that reading the inbox clears them. The header, inbox, Settings and notifications browser tests also ran.
- Stress gate: `scripts/stress.sh -tags browser -run '^TestTheUnreadCountShowsOnTheTabAndIcon$' ./internal/integration/browser` passed 20 runs with `-race` beside two busy loops (macOS, no `taskset`).
- `golangci-lint` 2.15.0: no issues. `make hygiene` passes.

## Not done

- Postgres for the store package: no Docker on the machine that built this. CI runs it.
- A read on another device closes this device's notifications only once this device's app is open, because the page sends the closing message.
