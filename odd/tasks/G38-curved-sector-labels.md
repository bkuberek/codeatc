# G38 Curved sector names

Branch `feat/g38-curved-sector-labels`. Specs: console-api.md ("The radar": "The angle is the machine", the immersive canvas labels, the scope's browser test).

## Scope

A sector's name on the radar sat outside the circle as one straight, rotated line, tangent at the sector's middle, so a long name left the rim at both ends. The owner asked for each name to follow the circle's contour.

The scope (`web/app/radar.js`, shared by the Sessions radar and the Work radar) now draws each sector's name glyph by glyph along a circle outside the runways, each glyph turned to the circle's tangent and the run centred on the sector's middle bearing. Names on the upper half run clockwise; names on the lower half run anticlockwise along the inside of their arc, with the glyphs' tops towards the centre, so every name reads left to right and none is upside down. The forms (long, fraction, short, cut with an ellipsis) and their order are unchanged; the room a form needs is now its run's length along the circle.

Three pure helpers carry the layout and are tested in node: `arcGlyphs` (the bearing, place and turn of each glyph), `glyphWidths` (each character's width, measured once per font and character), and `glyphBox` (the upright box of a turned glyph, for the checks against the controls and the square).

## Decisions

- **Same circle as before.** Each glyph's middle sits on the circle the straight name's middle used: 13 px outside the rim under a 420 px square, 16 px at or above it. Every glyph therefore lies inside the square by geometry, at least 1 px in, and the runways stay clear.
- **Glyph widths cached per font.** The scope keeps `{font: {character: width}}` and clears it with the label measurements, when the fonts load or the square's size changes. Drawing a name costs one `fillText` per glyph and no measurement once its characters are known. The canvas's own letter spacing is off while names are drawn; the gap between glyphs (0.5 px under 420 px, else 1 px) is added along the arc, which keeps the run's length exact.
- **Clear of the controls glyph by glyph.** A run that would put any glyph on the controls' rectangles steps along the arc by a tenth of its sector, up to four steps each way, as the straight name did. A straight name with no clear place used to drop below the controls; a curved name has no such place, so it is cut further and, with no clear place even at three characters, left out. The corners are checked with the controls' rectangles and a 4 px margin, as before.
- **Sides.** A name centred exactly at the left or right side follows the upper half's rule (as the straight name did): it reads along the side, and its end glyphs tip past the vertical by up to half the run's angle. Any curved run centred on a side has this; the test counts as upside down only a glyph turned more than 45° past upright.
- **`data-sector-names`.** The canvas no longer draws a name as one string, so the browser tests cannot read it from a `fillText` hook. The scope sets `data-sector-names` on `.radar-scope` to the names as last drawn (a JSON array in sector order), written only when it changes. The tests that need the names' text read it; the tests that need where text lies read each glyph's box from the hook, as before.

## Tests

- `node --test web/app/*.test.js`: four new tests (the run on the circle, centred and turned to the tangent; the lower half anticlockwise and never upside down round the whole circle; widths measured once per font and character; a turned glyph's box). All four fail on the base, where the helpers do not exist.
- `TestRadarScope` now checks that every glyph of the names lies on one circle 16 px (desk) or 13 px (phone) outside the rim, turned to its tangent, in many turns, none upside down. On the base it fails: six whole-string draws, four turns.
- Probes updated for glyph-by-glyph drawing: `TestRadarOnAndroidViewports` and `TestRadarScope` read the names from `data-sector-names`; `TestRadarCornerControlsAvoidCanvasLabels` checks every glyph's box against the bar's groups and reads the names' case from the attribute; `TestRadarShortLandscape` checks every glyph lies inside the square. `TestRadarBlipSystem` already compares blip labels against each drawn sector text box, now per glyph.
- Every radar and Work browser test, on the headless shell; the new and changed ones on Chrome stable too.

## Not done

Sector names are not tappable, so there are no hit areas to keep.
