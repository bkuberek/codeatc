# G23 Inbox attachment overflow

Branch `fix/g23-attachment-overflow`. Spec: [console-api.md](../../docs/specs/console-api.md), "Attachments in the UI."

## Scope

Keep long-line text attachments inside their cards instead of widening the phone page. The shared attachment component now bounds the file, header, body, and preview to their container and permits shrinking. Message cards also permit shrinking. The preview retains its formatting and horizontal scrolling.

Inbox and thread views render the same message card. Session and project pages link to those threads. Request cards use the same attachment component. File drawers already wrap plain text inside an internally scrolling body.

## Decisions

The browser regression seeds a 1.9 KiB TOML attachment with 150-character lines. It checks a 390 px mobile viewport and a desktop viewport in light and dark themes, opens the thread through the shared click helper, and waits using the shared condition poll helper. It checks document width, card containment, and usable horizontal scrolling. A separate mobile viewport check catches Chrome enlarging `innerWidth` to accommodate overflowing content.

## Tests

The original CSS failed the regression: the phone card ended at 374 px while the attachment extended to 1125 px and enlarged the mobile viewport. With the fix, the viewport remains 390 px and the preview scrolls inside the card.

- `make stress`: 20 consecutive runs of `TestAttachmentPreviewOverflow`, with `-race`, Chrome stable, Postgres in tmpfs, and one CPU loader on CPU 0.
- `node --test web/app/*.test.js`: all 330 tests passed.
- `go test -race ./web/... ./internal/console/webui/`: passed on SQLite; the web UI package also passed on Postgres.
- `mise x golangci-lint@2.15.0 -- make lint`: passed.
- `make hygiene`: passed, including the configured private denylist.

The complete browser package passed all 58 tests with the race detector on SQLite (headless Chromium) and Postgres (Chrome stable). Each package test binary was built with `go test -race -tags browser -c` and run without a test filter from its package directory; both exited 0. Go builds and test runs used a disposable home directory. Screenshots of both views at both widths and themes remain in the task's scratch directory rather than the repository.

## Not done

No API, attachment storage, or file-rendering changes.
