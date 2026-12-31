# G47 Smaller buttons across the console

Branch `feat/g39-radar-counts-row`, after G39. Specs: console-api.md ("Web UI": the button scale; "The radar": "Measures", "Controls", "Zoom and pan", the card's Open, the browser tests).

## Scope

The owner found buttons too big across the app, including List | Radar | Broadcast and the radar toolbar's squares, and asked for them a little smaller. Touch targets had to stay usable.

- **One scale, in tokens.** `app.css` adds three tokens:
  - `--btn-h`: 34 px, or 40 px for a coarse pointer (was 38 px and 44 px).
  - `--btn-h-sm`: 28 px, or 36 px (was 32 px and 40 px).
  - `--hit`: 32 px, or 44 px.

  Buttons (`.btn`), the page head's view toggles (`.seg-btn`), icon buttons, and toolbar selects and searches take `--btn-h`. Small buttons and chips take `--btn-h-sm`. The duplicate coarse-pointer overrides are gone.
- **Hit areas larger than the button.** Every button, chip, toggle, icon button, and radar control or count has a transparent `::after` at least `--hit` square, centred on it. A coarse pointer still has a 44 px target while the drawn button is 36 or 40 px. The page head's view toggle no longer clips its buttons (`overflow: hidden` is gone, and the end buttons round their own corners), so their hit areas reach past them.
- **The radar.**
  - The bar's thickness B is 44 px, or 48 px for a coarse pointer (was 48 px and 56 px).
  - Controls are 32 px with a 2 px gap, or 40 px with a 4 px gap for a coarse pointer (was 36 px and 44 px). The 44 px hit areas of a coarse pointer then meet without covering each other.
  - Zoom buttons are 28 px, or 36 px (was 32 px and 40 px), with 4 px and 8 px gaps for the same reason.

  `barThickness`, `barModel` and `zoomModel` carry the same numbers, so the layout rule and the stylesheet agree.
- **Phone forms and the offline page.** Their full-width actions go from 48 px to `--hit` (44 px).

Fields (40 px), the terminal's keys, the phone's floating Launch and the tab bar keep their sizes. They are not buttons of the scale, or they are already a phone's own targets.

## Decisions

- **32 px on fine pointers is a hit-area floor, not a drawn size.** Small buttons, chips, zoom buttons and the readout's counts draw smaller than 32 px. Their hit areas make up the difference, as the task allows ("the hit area can exceed the drawn button").
- **Smaller controls do not lower the corner thresholds.** The binding rectangle is the readout's column in the top-left corner, not the controls' row. The count gaps above raise the thresholds instead.
- **Counts keep their height** (28 px, 36 px), and the readout spaces them so their hit areas never overlap (review). A hit area is only a target if a press on it lands on its own button. The first version gave a 36 px count a 44 px `::after` with no gap, so a press 18 to 21 px below a count's centre selected the next one (the review found this at 1040×420). Counts now lie 4 px apart (8 px for a coarse pointer), which is the hit area less the count. They are at least as wide as they are high. A scrolling readout's padding is at least half that gap (4 px for a coarse pointer), so the edge counts' hit areas are not clipped. The bar's model counts the gaps, so the corners need a larger square: about 1,248 px on Sessions and 1,276 px on Work, with a return at about 1,312 px.

## Tests

- `node --test web/app/*.test.js`: 523 pass. The model and layout numbers follow the new B, control and zoom sizes.
- `TestButtonScale` (new, `button_scale_test.go`). It runs on Sessions (List and Radar), Machines, Inbox, Settings and the Launch dialog, at 1440×900, 390×844 and 360×740, light and dark. It checks the hit areas, the head's buttons at `--btn-h`, and no page wider than the window. On the base (G39) it fails: 38 px head buttons on a desk, 40 px hit areas for small buttons on a phone, and 36 px counts.
- Updated to the scale: `radarRule` and `TestRadarCountsRow` (B), `radarControlSizes` (32 px or 40 px controls and their hit areas), the icon-button check in `icons_test.go`, the page head toggles in `view_header_test.go`, and the radar's display chips in `radar_test.go`. These checks measure hit areas through the shared `hitArea` helper. `hitEdges` (review) presses 1 px inside each edge of every radar control's and count's hit area with `elementFromPoint`, and checks that the press lands on that target. It runs in `TestRadarCountsRow`, now also at 844×390 and 1040×420 on a coarse pointer, and on the radar page of `TestButtonScale`. On the first version it fails at every size: "Spotlight 1 waiting at 0,21 lands on Spotlight 3 working" on a rail, and at 21,0 in a row.
- The radar, Work, header, icon, inbox, settings, machines, launch and sessions browser tests, lint and hygiene: see the report.

## Not done

- Fields stay 40 px. The task covers buttons, and a form's fields are a separate rhythm.
