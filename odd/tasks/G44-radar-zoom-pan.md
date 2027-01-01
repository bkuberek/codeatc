# G44 Zoom and pan the radar

Branch `feat/g44-radar-zoom-pan` (stacked on G38 and G41). Specs: console-api.md ("The radar": "Zoom and pan", "Labels", "The keyboard", the radar's browser tests).

## Scope

The owner asked for zoom on the radar: + and − at the scope's bottom left, and click-and-drag to pan. Both radars (Sessions and Work) now zoom from 1x to 4x and pan, in normal and full-screen mode.

- **A transform, not a layout.** The blips keep their places at 1x (No overlap, groups), and the scope draws each place at `c + pan + (x − c) × z`. Pure helpers in `radar.js` (`zoomStep`, `clampView`, `zoomAbout`, `viewPoint`, `scopePoint`, `zoomRect`) hold the arithmetic. Blips, labels and plates keep their screen size, so zooming in spreads them apart, and the label cap grows with the zoom. Rings, rim, ticks, runways and sector names are redrawn about the view's centre only when the view changes (at most once a frame during a gesture), so an animation frame costs what it did at 1x. Hit areas, the group list, `position()` and `groups()` all answer in screen coordinates.
- **Controls.** A "Zoom" group 10 px in from the square's bottom-left corner: Zoom in, Zoom out and, while zoomed, Fit. They step through 1x, 1.5x, 2x, 3x and 4x about the centre. The keys + (or =), − and 0 do the same on the scope.
- **Gestures.** On a zoomed scope, a press that moves more than 4 px (8 px for a touch) drags the view, with the mouse or one finger. The pan is clamped so the zoomed square always covers the square. The click that ends a drag selects nothing. A press that does not move still selects. Two fingers pinch about their middle. The wheel zooms only with Ctrl or Cmd (a trackpad pinch), so the page still scrolls. `touch-action` is `pan-x pan-y` at 1x and `none` while zoomed.
- **Keeping it.** The view is kept per page for the session (`sessionStorage`, next to the page's toolbar key) with the square's side. A layout that changes the side (full screen, rotation, resize) starts again at 1x. Pinning a blip pans a zoomed view just enough to bring it 32 px inside the square.

## Decisions

- **Fit shows only while zoomed.** With three buttons, the column cut the name of a lower-left sector on a phone-sized square ("SECTOR ZE…" in `TestRadarCornerControlsAvoidCanvasLabels`, which needs whole names). With two buttons at 1x the name fits again, and a reset that only appears when there is something to reset reads as a map's control. Fit hands the focus to Zoom in when it hides.
- **Sector names and labels keep clear of the zoom group**, the same way they keep clear of the bar over the corners (4 px margin), in every place of the bar.
- **Blips keep their screen size** rather than scaling with the zoom. Zooming in then makes room between them, which is what lets more labels fit, and No overlap still holds.
- **The blip the focus selects does not pan.** A mouse press focuses the scope and selects its first blip, so that selection must not pan the view at the start of a drag. The click that ends a drag also takes that selection back.
- **The tap that stops a fling.** Chrome drops the click of a tap that stops a fling. The test's touch drags therefore end at rest (timestamped moves that hold still for 400 ms), the way a finger that stops does.

## Tests

- `node --test web/app/*.test.js`: 499 pass, including the new zoom test (steps, clamp, zooming about a point, the controls' rectangle).
- `TestRadarZoomAndPan` (new, `radar_zoom_test.go`), desk and phone. It covers: controls in place; Zoom in to 1.5x and 2x with every blip drawn where the view puts it at its own size; a mouse drag and a one-finger drag that pan and select nothing, and a long drag that stops at the clamp; a click or tap that selects a blip at zoom; the view kept across leaving the page and coming back; Fit; the keys; Ctrl and the wheel; a pinch to 3x on the phone. It fails on the base, which has no zoom group.
- `TestRadarCornerControlsAvoidCanvasLabels` now counts the zoom group among the rectangles no sector name or label may cross.
- Every radar and Work browser test on the headless shell, the new test in Chrome stable, and the stress gate for the new test (see the report).

## Not done

- Panning with the keyboard: the arrow keys already move between blips, and pinning a blip brings it into view.
- A pinch that starts while the page is already scrolling with one finger at 1x is the browser's scroll: the second finger has to land before the first moves.
