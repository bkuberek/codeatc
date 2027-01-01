# G50 Radar on a phone: zoom clear of the circle, the whole card in the panel, short centred sector names

Branch `feat/g50-phone-zoom-and-panel`. Specs: console-api.md ("Layout and panel": Below; "The angle is the machine"; "Runways"; "Zoom and pan": Controls; the radar's browser tests).

## Scope

The owner reported four problems with the radar on a phone:

1. **The zoom buttons covered the circle.** Zoom in and Zoom out were a boxed column in the square's bottom-left corner, and they covered the rim and its runway.
2. **The details panel clipped the selected card's actions.** On a phone the panel under the radar was 20 rem tall and scrolled inside. With the page scrolled to its end, a selected session's card ran past the panel's bottom, and its Open, Message and Terminal buttons showed as empty stubs.
3. **Sector names were too long.** The long forms ("9 SESSIONS · 6 OF 12 WORKERS") overlapped each other on a phone.
4. **Some sector names sat off their sector's centre.**

What changed:

- **Zoom** (`zoomPlace`, `zoomModel`, `radar.css`). A coarse pointer (a phone, a tablet) has no zoom buttons at all. Two fingers pinch and one finger drags (G44), the keys still zoom and fit, and the square keeps all its room. A fine pointer keeps the group in the square's bottom-left corner, 10 px in, now as a row of round buttons 24 px across. They sit 8 px apart, so their 32 px hit areas meet, with no box behind them. On a desk's squares that row lies more than 8 px outside the rim.
- **The panel** (`layoutFrame`'s `panelRoom`, `fitLayout`). A Below panel is at least as tall as the room the window gives it once the page is scrolled to its end. That room is the window's height less a sticky top bar, less 8 px, less what the page keeps after the frame (the room for the tab bar and the floating Launch). The card therefore shows whole, with every action, above the tab bar and the Launch. While the owner types, the room stays as it was. Full screen keeps its old rule, so the panel stays within the window there (`TestTheWorkViewInABrowser` checks this).
- **Sector names** (`sectorNames`, `sessionBucket`, `sectorDescription`, `machineSectors`). There is one form, the short one, on every square: `ALPHA · 6/12 W · 3 C · +2`. That reads as the runway's workers over the cap (W), the live coordinators (C) and the other live sessions (+N). A part that is 0 is left out. A project sector is `HARBOR · 4`. The legend ("Reading the radar") explains the numbers, and each sector's description spells them out in words: "alpha: 6 of 12 workers, 3 coordinators, 2 other sessions — available". The description is the scope's title, part of the caption, and in the screen reader's sector list.
- **Centred names.** At 1x a name is placed only on its sector's middle bearing. Where it would meet a control or leave the square there, it is cut with an ellipsis where it stands. Only a zoomed view still steps a name along the visible part of its arc.

## Decisions

- **Which sessions count as W, C or +N.** W is what the worker cap counts. The console counts it as `live_workers`, and the store's `CapCounted` filter selects it: live managed sessions that are neither a coordinator nor driven and that are not nested. Workers and project roles (planner, reviewer) both count. C is the coordinators. +N is every other live session: ones the owner started (driven), observed ones and nested ones. Ended sessions count in none of them. Each session is in exactly one bucket (`sessionBucket`, tested). W comes from the runway, so it is the machine's count whatever the filters, the same as the arc. C and +N count the sessions the page shows. The separate session count is gone, as the owner asked.
- **No zoom buttons on a touch screen.** This is the owner's final call. I first built a reserved row under the square (upright) and a column at the rail's foot (small squares on their side), following earlier answers. The owner then chose to drop the buttons on a coarse pointer altogether and to add no new gesture: pinching out returns to the full view, and the 0 key fits. The place depends on the pointer alone, so the layout never moves when Fit appears.
- **The glyph-edge allowance is now 0.05 px (was 0.01 px).** A side sector's middle glyph lies exactly 1 px in from the square's edge, and rounding puts it up to 0.02 px past. Names used to step aside from this. Now that they stay centred, the old allowance cut them short.
- **"Over fair share" leaves the rim's name.** It stays in the description ("over its fair share of 2.0") and in the Beacon arc.

## Tests

- `node --test web/app/*.test.js`: every radar, sessions and other test passes. The one failure is `schedules.test.js` "the timing in words". It depends on the date: since 2027-01-01 it prints "Dec 21, 2026" with the year, and it fails on `main` too. New or updated tests cover:
  - `sectorNames` (short form only, each part dropped when 0), `sessionBucket` (worker, project role, coordinator, driven, observed, nested, ended), `machineSectors`' coordinators and others, and `sectorDescription`.
  - `zoomRect` (a row), `zoomPlace` (none for a coarse pointer, the corner otherwise), and `layoutFrame`'s zoom place and `panelRoom`.
- `TestRadarZoomClearOfTheCircle` (new), in light and dark:
  - For a coarse pointer at 360×740, 390×844, 412×915 and 480×990 upright and at 844×390, 1040×420, 1040×300 and 667×375 on its side, no zoom button shows, at 1x or zoomed with the keys.
  - For a fine pointer at 1440×900, 1280×480 and 2560×1440, the corner row is 8 px outside the rim, each button is round and 24 px, every hit area lands on its own target (`hitEdges`), and focus outlines show whole.
  - At every size, the sector names are the short form.

  On the base it fails at 390×844 and 1040×300.
- `TestRadarPhonePanelShowsTheWholeCard` (new). At the four upright sizes, light and dark, it selects the tallest card with the keyboard, scrolls the page to its end, and checks each action: inside the window and the panel's box, under the top bar, above the tab bar and the Launch, and not covered. On the base it fails at 360×740 and 390×844 ("Open is clipped: 664..704 in 341..659", and the same for Message and Terminal), which is the owner's screenshot.
- `TestRadarSectorNamesCentred` (new). It draws one to five sectors with names of unequal lengths on squares from 300 to 1000 px, and measures each name's run from the glyphs drawn. Each must lie within 0.5° of its sector's middle. On the base it fails on the phone squares.
- Updated tests:
  - `TestRadarScope`: the short form on a desk and a phone.
  - `TestRadarZoomAndPan`: a coarse pointer has no buttons and zooms with the keys.
  - `TestRadarBlipSystem`: its click helper brings the satellite back into view while it waits. After the test centres the canvas, something scrolls the page to its end, on the base too. With the taller panel the page is longer, and the satellite left the window.
- The existing radar browser tests (`-run 'TestRadar|TestButtonScale|TestTheWorkViewInABrowser|TestViewToggles'`, headless shell) pass, except `TestRadarOnAndroidViewports` at 844×390, 1040×300, 1040×420 and 667×375. That test fails on this Mac at the same line on the base too (scrollY after the window grows 60 px).
- The changed and new tests also pass in Chrome stable. The focus checks reach each zoom button with the keyboard so that Chrome shows its ring. `TestTheWorkViewInABrowser/phone` flakes in Chrome stable at the board check, on the base too (2 of 3 runs).

## Not done

- A desk window narrower than about 300 px would put the corner row over the rim. None of the tested desk sizes comes close.
