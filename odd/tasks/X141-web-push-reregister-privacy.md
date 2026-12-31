# X141 Preserve Web Push device policy on re-registration

Branch `fix/x141-web-push-reregister-privacy`. Spec: notifications.md, "Web Push".

## Scope

Re-registering a browser subscription endpoint retains its saved destination policy instead of replacing it with registration defaults. Only the label, encrypted subscription, and enabled state change. New endpoints retain the existing defaults.

## Decisions

Preserve the existing destination record, including its identity, primary selection, fan-out selection, Private alert, and link inclusion. The spec now states this behavior explicitly. Repeated registration refreshes subscription keys without creating another destination.

## Tests

- The new `TestRegisteringExistingDevicePreservesPolicy` failed against unchanged `origin/main` before the fix: Private alert became false, links became enabled, and a nonprimary device's fan-out opt-out became enabled.
- `go test -race ./internal/console/notifications` passed on SQLite and Postgres.
- `make stress STRESS_ARGS='-run TestRegisteringExistingDevicePreservesPolicy ./internal/console/notifications'` passed 20 consecutive runs with the race detector under CPU load on SQLite and Postgres.
- The existing browser test `TestNotificationsSettingsAndDevices` passed for desktop and phone with the race detector and headless Chromium.
- `mise x golangci-lint@2.15.0 -- make lint` and `make hygiene` passed.

## Not done

No UI or provider delivery changes; no external push service was contacted.
