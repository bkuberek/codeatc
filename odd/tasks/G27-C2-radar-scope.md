# G27-C2 The radar's scope

Branch `feat/radar-c2-scope`. Specs: console-api.md ("The radar": "The scope", "Display controls", "The angle is the machine", "Runways", "Ground stop", "Motion", "Size"; "Tests of the UI"). Proposal: [0010, the command center](../../docs/proposals/0010-command-center.md), slice C2.

## Scope

The scope's drawing in `web/app/radar.js`, ported from the proposal's prototype:

- Sectors are alternating faint bands split by hairline spokes, in place of dashed spokes.
- Three range rings (the inner and outer rings dotted, the idle ring solid) and a stronger rim with bearing ticks every 5°, 10° and 30° in three lengths and widths (0.75, 1 and 1.5 px), in place of four rings at one weight and ticks every 10°.
- Runways move outside the rim: a 3 px rounded arc 4 px beyond it, over a faint track of the cap, so starting blips at the edge no longer sit on them.
- Sector names are upper case with letter spacing, and name their counts' units where the sector has room (`sectorNames`): `ALPHA · 3 SESSIONS · 2 OF 6 WORKERS`, then `ALPHA · 3 SESSIONS · 2/6 WORKERS`, then the short `ALPHA · 3 · 2/6`.
- The tower is a Beacon light in a faint ring, Ground stop red under hands-off, like the sweep.
- The sweep is quieter (a 13% trail, a 1.25 px line at 70%) and no longer dims blips by their position: each blip keeps its state's opacity, and the sweep lights the blips it has just passed with a soft halo (`sweepLight`), none on a crowded scope.

The blips and their labels (C1), the layout and the bar (C3), the panel (C4) and a phone on its side (C5) are other slices.

## Decisions

- **Units in the sector names.** The proposal left this open and kept the short form. The scope now draws the longest of three forms that fits its sector, keeps clear of the controls and stays inside the square, so a desk shows the units in words and a crowded phone the short form. The sector's tooltip, caption and screen-reader list are unchanged.
- **A name is never pushed onto the runway.** The old placement clamped a name that ran past the square's edge back inside, which moved diagonal names inwards across the runways that now run outside the rim. A name that does not fit inside the square takes a shorter form, then is cut with an ellipsis, and the clamp is only a last resort.
- **The sweep's light is a halo, not an opacity.** "Brightens what it passes" is drawn as a halo of the blip's own colour, at 30% fading over 2.4 radians, under the blips, so no blip's opacity depends on where the sweep is, with Sweep on or off.
- **Contrast of the lines.** The prototype's rings (14%) and runway tracks (18%) were barely visible. The lines are Ink 300 over Night at opacities chosen for a hierarchy of contrast against Night (`SCOPE_LINES`): hairline spokes, the dotted rings about 1.8:1, the idle ring about 2.3:1, and the rim, the 30° ticks and the runway tracks 3:1 or more, the level WCAG 1.4.11 asks of a graphic that carries meaning. The scope is Night in both themes, so one set serves both.
- **Finding the rim in the tests.** The tests that find the rim on the canvas took the largest centred arc; the runways outside the rim are now larger, so they take the largest full circle (the runways are arcs).

## Tests

- `node --test web/app/*.test.js`: new tests for `sectorNames` (the forms, singular and no session, projects without runway) `sweepLight` (lit under the line, fading, never ahead, wraps), and `SCOPE_LINES` (the contrast of each line on Night and on the lighter centre, the hierarchy, and the ticks' three weights).
- New `TestRadarScope` (desk and phone, light and dark): the runways are 3 px arcs 4 px outside the rim, the names upper case with the long form on a desk and the short on a phone, the rim and tracks drawn at 3:1 or more on Night with three fainter rings, ticks and spokes in widths 0.75, 1 and 1.5, the blips' bodies at their state opacity while the sweep turns, halos under them, none with Sweep off.
- Changed: `TestRadarCornerControlsAvoidCanvasLabels` (finds the names whatever their case and asserts upper case), `TestRadarShortLandscape` (finds the cut upper-case names), and the rim probes of `TestRadarCommandCenter`, `TestRadarClickPinsSelection`, `TestRadarControlsClearTheCircle` and `TestRadarPhoneLandscape`.
- Every radar and Work browser test (`-run 'Test.*(Radar|Work)'`) passes in headless Chromium, and the changed ones in Chrome stable too; `TestTheRadarDrawsAThousandBlips` stayed within its budget (ratios 0.42, 0.53, 0.68 and 0.72, the last beside a stress run).
- `make stress` over the selected browser tests, 20 runs each under load with `-race`.

## Not done

- Blip labels can still cross a sector name: keeping labels off the band of the names is C1's.
- On a short landscape phone (1040×300, 1040×420) the scope stays small; that is the layout of C3 and C5.
