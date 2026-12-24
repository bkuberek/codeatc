# V12a Notification, console, and message review fixes

Branch `fix/v012-notify`. Specs: [notifications](../../docs/specs/notifications.md), [deployment](../../docs/specs/deployment.md), [console API](../../docs/specs/console-api.md), [messaging](../../docs/specs/messaging.md), [worker protocol](../../docs/specs/worker-protocol.md), and [files](../../docs/specs/files.md).

## Scope

Address the notification keyring outage and delivery findings, the project Settings phone layout assertion, and attachment source-path header safety. Each area has its own commit and updates its original task record. No schema migration is needed.

## Review fixes

Notifications keep the console available when the keyring is missing, corrupt, or too permissive. Settings explains `key_unavailable` and offers confirmed recovery that discards encrypted configuration, queued jobs, and destination selections. VAPID creation moves to the first device-registration gesture. Both worker and synthetic Test sends snapshot credentials under the mutex and release it during network I/O.

Provider-specific text handling neutralizes Discord formatting, masked and automatic links, spoilers, headings, and mentions without literal backslashes in Slack or Google Chat. HTTP destinations default to omitting the console link and explain hostname disclosure. Changing a destination host or effective port requires renewed private-network confirmation. The push allowlist includes WNS for Edge. Special-use addresses remain denied, failed delivery logs contain bounded codes, database-copy help mentions the separate keyring, and JWT moves to v5.2.2.

The project-notification browser assertion polls for layout readiness and tolerates one CSS pixel at phone navigation boundaries. Source-path metadata is omitted before multipart construction when it contains controls, invalid UTF-8, or exceeds 2,048 bytes. The console stores NULL for overlong legacy metadata without rejecting the upload. Heading DOM IDs gain `user-content-` while ordinary fragments still resolve, and authentication failures keep file links retryable.

## Tests

- `go test -race ./...` runs on SQLite and disposable Postgres 16. Both runs pass every package except the known local `TestInstallScriptShellcheck` environment failure: mise cannot resolve the shellcheck shim under a temporary HOME. Changed packages pass on both backends.
- Targeted notification tests cover existing encrypted rows with missing, corrupt, and 0644 keyrings, confirmation before reset, lazy/stable VAPID keys, owner/Origin gates, host/port permission renewal, provider text, WNS endpoints, and blocked-network mutex availability for both send paths.
- Multipart wire tests cover CR/LF injection, every ASCII/C1 control character, invalid UTF-8, valid Unicode, and the 2,048-byte boundary. Raw legacy uploads verify the console independently of the writer.
- `node --test web/app/*.test.js`: all 270 tests pass, including resolver/preview authentication retry and duplicate heading IDs.
- The full browser suite passes. Focused desktop/phone notification, project Settings, and file-drawer regressions pass; the project-notification test also passes twice. Screenshots cover Settings, devices, degraded-key recovery, phone containment, and file drawers. Browser waits use conditions.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues. `make hygiene` passes with the private denylist after each area commit. The excluded commit is absent from branch ancestry.

## Not done

Real-provider and real-device delivery acceptance remains separately authorized release verification. Unrelated discovery, slash-command, and review-policy findings belong to other workers.
