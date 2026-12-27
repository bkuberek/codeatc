# G25 Radar Broadcast panel

Branch `fix/radar-broadcast-panel`. Spec: console-api.md ("The radar", "Broadcast composer").

## Scope

The desktop radar recipient list uses the available panel column height instead of a fixed 12 rem cap. It scrolls only when the rows exceed that space. The header Broadcast button toggles the panel, exposes its state through `aria-pressed`, and restores focus on close. Close and Escape return focus to the opener.

## Decisions

Keep the existing list height limit in the dialog and one-column panel. Size the two-column panel body from the radar frame height, leaving room for its padding and borders.

## Tests

Desktop browser coverage at 1920×1080 and 2560×1300 checks twelve visible recipient rows, toggling, pressed state and focus return in Chrome stable. Validation results are recorded with this commit.

## Not done

No changes to broadcast delivery or selection rules.

Validation results:

- Go 1.26.12 under a temporary HOME: focused desktop test passed on SQLite and Postgres using Chrome stable.
- Stress gate: 20 consecutive passes with `-race` and two CPU loaders. macOS has no taskset; the repository script used all CPUs.
- `node --test web/app/*.test.js`: 384 passed without load. Under stress load the existing markdown URL performance assertion exceeded its bound.
- `mise x golangci-lint@2.15.0 -- golangci-lint run --timeout 10m`: zero issues. The initial loaded lint run exceeded its default timeout.
- `make hygiene`: passed with the private denylist.
- Whole browser package with `-race`, SQLite and Postgres: both reached the 20-minute package timeout before completing, while running idle-worker settings and message-link tests respectively. These checks are incomplete.

## Review fix

A Codex review found that closing with the header button after opening from the radar's Message sessions control sent the focus to that control. The header button now passes itself to `broadcast`, which closes the composer and keeps the focus on it; X and Escape still return the focus to the opener. The browser test covers this cross-opener case and bounds the list by the viewport.
