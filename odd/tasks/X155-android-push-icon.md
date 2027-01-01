# X155 Android alerts show the brand's icon and badge

Branch `fix/x155-android-push-icon`. Specs: notifications.md ("Installed app"), console-api.md ("Web UI": the routes, the installed app), security.md (the owner's session, the pages' policies).

## Scope

On Android, the console's Web Push alerts showed under "Chrome" with Chrome's logo in the header and a grey tile with the first letter of the host in place of the icon. The worker passed `icon: '/ui/brand/icon-192.png'` and no `badge`.

- The worker's policy gains `img-src 'self'`. This is the cause of the letter: the browser checks a notification's icon and badge against the policy of the service worker that shows it, and the worker's `default-src 'none'; connect-src 'self'` allowed no images. In a real Chromium, a worker served with that policy never requested the icon or the badge, and the same worker with `img-src 'self'` (or no policy) requested both.
- A 96 px monochrome badge, `badge-96.png`, drawn by `scripts/render-icons.sh` from the new `web/app/badge.svg`: the brand's mark as a white silhouette on transparent, which is what Android needs for its status bar and the alert's header (it reads the alpha only). The worker passes it as `badge`.
- `badge-96.png` joins the files of `/ui/brand/` that need the owner's identity and no session, beside the icons.
- notifications.md says what the alert looks like, why the policy and the route matter, and what the owner can do about the "Chrome" grouping.

## Decisions

- No new public route and no change of access. `/ui/brand/` already answers the owner's identity without a session, and the browser's fetch for the worker goes through the same proxy as the owner's other requests, which adds the identity header; an anonymous request without the identity header is refused with `403` as before, which is the answer a bare `curl` gets and not what the phone sees. The policy was the missing piece. The badge is the only new file the route serves.
- The badge is the mark's own geometry in one colour, not a separate drawing: the ring, the sweep, the hub and the flight all read as one shape at 24 dp, and the ring's stroke (8 of 64) stays thick enough there.
- The "Chrome" name in the alert's header is Chrome's, not the console's. Chrome on Android shows the app's own name only for an installed app (a WebAPK); a site opened in a tab or added as a shortcut stays under "Chrome". Whether Chrome installs a private tailnet host as an app or falls back to a shortcut was not checked on a device, so notifications.md states the rule and leaves the check to the owner.

## Tests

- `TestTheAlertsIconAndBadgeReachTheWorkersBrowser` (`internal/console/webui`): the worker's policy has `img-src 'self'`; the icon and the badge answer `200` with the identity and no session and `403` without the identity; a file under `/ui/app/` still needs the session; the badge is 96x96, every pixel white or transparent, with a transparent corner and a visible share between 10% and 70%.
- `an alert carries the brand icon and the monochrome badge` (`web/app/notifications.test.js`): the options the worker passes to `showNotification`, and that both files exist.
- `TestAnAlertFetchesItsIconAndBadge` (`internal/integration/browser`): delivers a push to the console's real worker through the protocol and waits for the console to answer the icon and the badge. It skips on the headless shell, which has no notification service and never fetches an alert's images; use Chrome or Chromium.

All three fail on the base (`origin/main`): the policy has no `img-src`, `badge-96.png` is a `404`, and the browser requests neither file after a push.

## Not done

- The grouping under "Chrome" on a device where Chrome only makes a shortcut. It needs an install by Chrome, not a change of the console.
