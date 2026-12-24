# V12a Notification, console, and message review fixes

Branch `fix/v012-notify`. Specs: [notifications](../../docs/specs/notifications.md), [deployment](../../docs/specs/deployment.md), [console API](../../docs/specs/console-api.md), [messaging](../../docs/specs/messaging.md), and [worker protocol](../../docs/specs/worker-protocol.md).

## Scope

Address the notification keyring outage and notification delivery findings, the project Settings phone layout assertion, and attachment source-path header safety. Each area has its own commit and updates its original task record. Unrelated discovery, slash-command, and review-policy findings are assigned separately.

## Review fixes

Notification keyring failure now disables notifications while keeping the console available. Settings explains `key_unavailable` and offers confirmed destructive recovery. Device-registration preparation creates VAPID keys lazily; startup and GET create none. Network sends snapshot credentials under the mutex and release it during I/O. Provider text contracts, explicit console-link opt-in, exact host/port permission renewal, WNS push endpoints, and special-use address denial cover the delivery findings without a migration.

## Tests

Targeted notification and store tests pass before the regression additions. Final verification is recorded with each area below.

Notification review verification: notification and store tests pass with the race detector on SQLite and Postgres 16; all 269 Node tests pass; desktop and phone browser notification tests pass, including default link omission and both reset-confirmation outcomes; lint reports zero issues. The worker and synthetic Test route each have a blocked-network mutex regression. Browser screenshots include Settings, device lists, and degraded-key recovery on both viewports.

Console review fix: the project-notification browser assertion polls for layout readiness and tolerates one CSS pixel at phone navigation boundaries, matching fractional browser layout without a fixed delay.

Console review verification: the project-notification browser regression passes twice on both desktop and phone, using condition polling and no timing sleeps.
