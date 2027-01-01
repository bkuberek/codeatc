# G39 The radar's counts row holds the attention count

Branch `feat/g39-radar-counts-row` (stacked on G44). Specs: console-api.md ("The radar": "Layout and panel", "The bar", "Keeping its place", "A row", "A rail", "Controls", "The readout", the radar's browser tests).

## Scope

The owner sent three problems from a phone held upright:

1. The toolbar wrapped onto a second line under the state counts, so the bar took two lines above the square.
2. The Needs attention count sat at the toolbar's right end as a bare number. It should sit with the state counts, with a mark that says what it is.
3. Tabbing through the bar, the counts' focus ring ran past the readout and the frame cut it off.

What changed:

- **The attention count leads the readout.** `.radar-attention-toggle` is now a count (`radar-hud-item`) and the readout's first child, no longer a control. It shows the waiting blip's glyph (a Beacon dot with two ping rings) and the number of rows Needs attention lists. Its name, its title, and what it does are the same as before: the button opens the panel, brings the first row to the middle and focuses it. It has the same two looks while rows wait: the readout's own style with a row on screen, amber with rows off screen. The controls' group is now Filters, Message sessions, Details and Full screen.
- **A row is one line.** Over the square in Below, the bar is one line B tall. The counts sit at its left (scrolling sideways with the more cue when they do not fit) and the controls at its right. It used to be a readout line plus a controls line. The row takes 36 to 44 px less above the square.
- **Focus outlines show whole.** A readout that scrolls (a row's or a rail's) now has 3 px of padding and scroll padding. A count the focus reaches scrolls wholly into view with its outline, through a `focusin` handler, because the browser stops scrolling at a partly visible count's edge.
- **The worst case counts the attention count.** `barModel` adds one count to the readout's column over the corners and the attention count's 42 px to a rail's column. The bar's place never depends on whether anything waits.

## Decisions

- **At 0 the attention count goes** (coordinator). This matches the readout, which never shows a zero count. Its room is reserved in the bar's model, so nothing moves when it appears or goes. Details reaches Needs attention when nothing waits, and the panel still says "Nothing needs attention." The dim-0 "Nothing waits" look is gone.
- **The glyph is the waiting blip's** (coordinator), not a warning triangle, so the count matches the radar's own drawing. It has no word: its accessible name carries it.
- **The column at the corners grows** (coordinator, option A over a two-wide top row). The smallest square whose corners hold the bar grows from about 1,077 px to 1,164 px on Sessions, and from 1,104 to 1,191 px on Work. The return threshold is now about 1,228 px. G47's smaller buttons will pull these back down, and its record recomputes them.
- **The attention count stays in the readout's scroll box** rather than pinned beside it. It comes first, so it shows at the readout's start. One rule then covers the corners, the row and the rail.

## Tests

- `node --test web/app/*.test.js`: 523 pass. The model tests now expect a column one count taller, a rail 42 + 6 px longer, and a row of B.
- `TestRadarCountsRow` (new, `radar_counts_row_test.go`). It runs at 360×740, 412×915, 480×860 and 480×990 with a coarse pointer, and at a desk's rail (1440×900) and corners (2560×1440), light and dark. It checks the one-line row, the attention count leading the readout with its glyph, Tab order, and that no clipping box or stage edge cuts a focus outline. On the base it fails on placement. With the placement checks left out it still fails on the focus outlines ("Spotlight 1 waiting's focus outline is cut by radar-hud"), which is the owner's third problem.
- Updated for the new place: `attentionControlIs` and `TestRadarAttentionControlOnAPhone`, `TestTheWorkViewInABrowser` (at 0, Details opens Needs attention), `radarRule` (a row of B), and `TestRadarControlsClearTheCircle` (controls end with Full screen, Tab runs attention, counts, controls).
- Every radar and Work browser test, lint and hygiene: see the report.

## Not done

- At 360 px with a coarse pointer, the four 44 px controls leave the readout room for about one count, so the more cue shows "+5". G47's smaller buttons give the readout more room.
