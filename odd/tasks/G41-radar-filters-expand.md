# G41 Radar options fill the square

Branch `feat/g38-curved-sector-labels` (after G38). Specs: console-api.md ("Options toolbar", "Drawer", the toolbar browser tests).

## Scope

The radar's options (Filters) were a sheet sized to their content, at most S − 76 px tall, so a list opened inside them (Work's State) made the sheet scroll in a small box. The owner asked for the sheet to expand over the radar, translucent so the scope shows through, scrolling only past the radar's own height.

Expanded, the options now fill the square: 10 px in from its sides, from 8 px below its top (B + 8 px under a bar over the corners, clear of the controls) to 8 px above its bottom, and never past the room left in view, which still bounds them on a phone. They scroll only when their content is taller. Their background is Night at 78% with the blur they had, so the scope shows faintly and keeps turning underneath; taps on the sheet stay on it. A pure `optionsSpan(size, dock, thickness)` gives the sheet's top and height, which the frame passes to the style sheet as `--radar-options-height`.

## Decisions

- **The options cover a drawer instead of pushing it down.** A sheet that fills the square leaves a drawer that starts beneath it no room at all. The drawer now keeps its place (`drawerSpan` lost its options argument) and the options lie over it while they are open. A panel beside or below is still outside their bounds.
- **Focus.** Opening the options (Filters or T) focuses the sheet itself (`tabindex="-1"`), not its search field, so a phone's keyboard does not come up; Tab goes on to the first control. Closing them while the focus is inside gives it back to what opened them, or to Filters. Escape inside them closes them, unless an open list of theirs used it first (the multi-select already prevents its Escape).
- **Text contrast.** Text stays the toolbar's light ink on its own dark palette in both themes; over the translucent sheet it reads at AA or better over Night and over the sweep's teal seen through it (the test computes both).
- **Filter row top-aligned.** On a phone a list opens in place inside the row; the row's other selects now stay at its top instead of centring beside the opened list.

## Tests

- `node --test web/app/*.test.js`: `optionsSpan` (fills the square, under the controls over the corners) and `drawerSpan` (the options no longer move a drawer). Both fail on the base.
- `TestRadarOptionsFillTheSquare` (new): desk 1440×900, phone 480×860 and 1040×420, light and dark, both radars: focus in the sheet, its place and height, translucent with AA text, no scroll on a desk, Work's State list fitting without a scroll on a desk, Escape closing the list and then the options with the focus back on Filters. It fails on the base (the sheet does not reach the square's bottom).
- `TestRadarToolbarDoesNotCoverCaption`: a drawer now keeps its place under the open options, and the stage boxes include it.
- Every radar and Work browser test on the headless shell.

## Not done

Tapping outside the options never closed them and still does not: the owner's list says close works as today.
