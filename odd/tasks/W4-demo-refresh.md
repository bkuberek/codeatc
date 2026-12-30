# W4 Demo refresh for the radar command center

Branch `feat/demo-refresh`. Spec: [demo.md](../../docs/specs/demo.md) ("Fleet feature fixtures", "Recorder").

## Scope

Bring the recorder's storyboard to the current product, after the radar's redesign into a command center (blips by role, the stage with its bar and readout, the panel with Needs attention, the phone on its side) and the features since: the unread count on the inbox's tab and a project's colour picker. The demo's scenario already had every fact the new scenes need, so it is unchanged.

- New stills: a coordinator lighting its team (`team-light`), the radar's Needs attention with a waiting session's card (`attention`), the radar on a phone on its side (`radar-side`, 844×390 only), and a project's colour in its settings (`project-colour`).
- New clips: the Work radar (`work-radar`) and the radar on a phone on its side (`phone-radar-side`).
- The `radar` clip now shows the command center: the Harbor coordinator lights its team, a waiting session is picked from Needs attention, the bar spotlights the working sessions, then the keyboard steps through three cards. It and `coordinator-launch` are the featured clips; `live-sessions` no longer is.
- Captions name the radar command center, Work in columns with its filters, and the inbox's unread count on its tab.
- The default `--out` is the website clone under `~/development/codeatc-workspace`, its current place.
- The README's two Sessions posters (`docs/assets/demo-sessions-*.webp`) come from the new recording.

The website's media, copy and home simulation are the website repository's part of the task.

## Decisions

- The `teams` still is gone: the radar no longer has a Teams display chip; team lines show for a selected session or a lit coordinator. `team-light` hovers the coordinator's row in the panel, which lights its team as hovering its blip does, and waits for the scope's `data-team-light`.
- The phone on its side is a size of its own (`side`), taken only by the scenes that name it, under the phone's file suffix, so the website's loader groups it as a phone item with no change to the media contract.
- The `runway` still no longer waits for kepler's cap of two to be full, which holds only early in a run, so a long recording timed out on it at every later size and scheme. It waits for kepler's sector, and its caption describes the runway arcs without claiming the cap is full.
- `radar` and `radar-side` wait until Needs attention lists a waiting session, so the command center's still shows one.
- `attention` picks the first session row of Needs attention (not an inbox or approvals row) and puts the panel's scroller back at its top, where the session's card is.

## Tests

- `node --check scripts/demo-record/record.mjs`: passes.
- The new scenes, run with `--only` against a running demo in both schemes, and the whole storyboard recorded from `main` into the website's media; every still and clip checked by eye on a contact sheet.
- `make hygiene`: passes.

## Not done

- Run the recorder with `PLAYWRIGHT_BROWSERS_PATH` pointing at the real Playwright cache when `HOME` is a temporary directory: Playwright's video encoder lives there, and without it every clip fails. This is noted here rather than in the README because only an isolated run needs it.
- Claude Code's folder trust for the project's own worktrees and the Work board's multi-select filters were not on `main` when this was recorded.
