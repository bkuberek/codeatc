# G21 A tap on a radar row while typing lands on that row

Branch `fix/g21-radar-tap-blur`. Specs: console-api.md ("The radar", "Typing on a phone"; "Tests of the UI").

## Scope

On a phone, a tap on a row of Items while a text field of the radar's panel had the focus could miss the row: the frame laid out again in the middle of the tap. The task finds the cause in a browser test at a phone's size, makes the frame keep its layout until the tap's click has landed, and adds the test. The canvas and the composer's Chosen taps are left as they are: Items is hidden while the composer is open, so no row can be tapped from its field.

## Cause

A tap's press takes the focus and its click follows in the same task. With the conversation's field focused and the window shrunk as a phone's keyboard shrinks it:

1. The press moves the focus to the row. The panel's `focusout` cleared `typing` at once, which ended the hold on the frame's layout ("Typing on a phone").
2. The row's `focusin` pins it: `select` redraws, and a radar that is not animating (reduced motion, or paused) draws a still frame, which calls `resize` and so `fitLayout`. With `typing` cleared, `fitLayout` laid the frame out at the keyboard's height, before the click.
3. Chrome hit-tests the release again after the press. The rows had moved under the finger (at 360×340 the tapped row rose 25 px, at 1040×200 17 px), so the release fell on another row or a group's heading, and the click went to the common ancestor (the list or the group) instead of the row.

A call stack captured on the frame's `--radar-height` write showed `fitLayout < resize < still < redraw < select < selectItem` between `focusout` and `mouseup`. The pin itself held, because the row's `focusin` pinned it before the click; a click that misses its row is what the owner sees as the tap missing, and anything that acts on the click alone loses the tap.

## Decisions

- **The hold ends after the event that took the focus.** The panel's `focusout` no longer clears `typing` itself: it schedules the release (`typing` off, then a layout) for the next task, and a text field of the panel that takes the focus again first cancels it. A tap's press and click run in one task, so nothing is laid out between them. The spec's "Typing on a phone" says so.
- **The test taps near the row's bottom edge.** A tap at the row's middle still fell on the row after the 17 to 25 px shift; 4 px above the bottom edge is where a finger lands on a row and where the shift shows.
- **`pin` still blurs first.** The command center's flow leaves the field as a person who is done typing does; the new test covers the tap with the field focused.

## Tests

- New `TestRadarTapWhileTypingLandsOnTheRow` (`internal/integration/browser/radar_tap_test.go`), at 360×640 shrunk to 360×340 and 1040×420 shrunk to 1040×200 with a coarse pointer at a device scale of 3: three taps, each 4 px above the bottom edge of a row of a different group with the conversation's field focused; each click lands on the row tapped, which is the one pinned and the scope's active session. Before the fix all six clicks landed on `div.radar-items-list` or `section.radar-item-group`.
- `node --test web/app/*.test.js`: 478 pass.
- `make lint`: 0 issues.
- Every radar browser test (`-run 'TestRadar|TestARadar'`) on the headless shell: pass (681 s).
- Stress: `scripts/stress.sh -tags browser -run '^(TestRadarTapWhileTypingLandsOnTheRow|TestRadarKeyboardKeepsTheFrame)$' ./internal/integration/browser`, 20 runs of each with `-race` on two CPUs beside two busy loops: 40 runs passed (891 s).
- The new test and `TestRadarKeyboardKeepsTheFrame` pass on a full Chromium build as well as the headless shell; CI's stress runs the new test on Chrome stable.
