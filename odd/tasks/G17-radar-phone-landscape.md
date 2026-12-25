# G17 Radar phone landscape

Branch `fix/radar-phone-landscape`. Spec: [console-api.md](../../docs/specs/console-api.md#the-radar), "Size and full screen," "Layout and panel," and "Frame controls."

## Scope

Full-screen landscape uses the available viewport height after safe-area padding, with the square scope against the safe left edge. Details fills the remaining width after the standard 16 px gap when its 22 rem minimum fits; otherwise it becomes a drawer. Sessions and Work share the layout in native full screen and the window-cover fallback.

## Decisions

Measure resolved frame padding instead of subtracting normal-page spacing in full screen. Choose a landscape side panel by the space remaining beside the height-sized square, rather than the desktop width breakpoint. Keep portrait frame padding at 12 px.

Short touch landscape frames use compact panel text and spacing while preserving interactive target sizes. Bound the circle radius against the corner controls with 8 px clearance, keeping the rim clear without reserving a control row. Existing sector and blip label avoidance remains active.

## Tests

- `go test -race ./...`: passed with exit code 0 under a disposable home.
- `go test -tags browser ./internal/integration/browser/ -count=1`: full suite passed with exit code 0 after the race suite, using the required Chromium binary and a disposable home.
- `make hygiene`: required after the commit, including the configured private denylist.
- `node --test web/app/*.test.js`: 290 passed.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: no issues.
- `TestRadarPhoneLandscape`: passed at 844×390, 915×412, 1040×480, and 1280×590 CSS px, DPR 3, both themes, Details shown and hidden, Sessions and Work, native full screen and window-cover fallback. Checks geometry, compact text, circle clearance, a narrower drawer, and nonzero resolved safe-area padding.
- Captured 64 release-base screenshots and 64 changed-layout screenshots outside the repository.

## Not done

Headless Chromium exercises the window-cover fallback and injected resolved safe-area padding; it does not substitute for a physical iOS device. Postgres server binaries are unavailable locally.
