# G6 Radar toolbar and workspace

Branch `feat/radar-toolbar`. Specs: console-api.md ("The radar"), work.md ("The work page").

## Scope

Both radars use one overlay toolbar containing the page's existing filter nodes and persisted Sweep, Titles, Details, and Sector names toggles. Filters remain shared with List and Columns. The collapsed button shows the active-filter count, and T toggles the toolbar while the scope has focus. Normal and full-screen expansion are remembered independently and default to collapsed.

The scope sits at the left and measures the available viewport below the actual page head. A side panel uses the remaining desk width for the caption, selected or hovered item, Needs attention, and a remembered Reading the radar disclosure. The Items section lists the shown items or sessions by state, with full titles, progress bars, and provider dots. Hovering, focusing, or selecting rows and blips keeps their selection synchronized. Panels at least 48 rem wide put Items in a second column; narrower panels remember a collapsed-by-default disclosure after Needs attention. The panel scrolls within the scope height. Work's tracker and view controls share a compact line. Narrow screens place the panel below the scope, collapsible on phones; narrow full screen opens it as a drawer.

## Decisions

The scope owns controls, display preferences, and panel behavior so Work and Sessions follow the same rules without duplicating filters. Existing filter nodes move into the toolbar and return when leaving Radar. A lifted frame contains the scope, toolbar, and panel, preserving full screen when page data redraws. Display preferences use separate per-page storage keys, preserving existing page preferences.

Attention rows select their blips. Work cards reuse the existing request Answer action and item detail sheet. Legend visibility uses a disclosure rather than another toolbar toggle, keeping the collapsed toolbar unobtrusive. Display controls distinguish on with a filled tint and check mark from off with a muted outline and circle; both states retain accessible contrast on the Night toolbar in both themes.

## Tests

`node --test web/app/*.test.js` passes all 253 tests. `go test -race ./...` passes on SQLite under a temporary home, with the installed shellcheck binary directly on PATH to avoid the local mise shim's trust error. `mise x golangci-lint@2.15.0 -- golangci-lint run` reports no issues. The complete browser suite passes, followed by targeted checks of the final radar changes. `make hygiene` runs after the commit.

The follow-up radar and Work browser checks pass at 2560×1300, 1440×900, and 390×844, in normal and full-screen modes. Toggle text measures 9.66:1 off and 10.50:1 on in both themes, with borders at least 4.98:1 against the toolbar. The 1,000-blip/row update takes about 30 ms and retains 62 frames per second in the local check.

The toggle drawing check samples canvas calls over four consecutive rendered animation frames after each change, resetting counters between Titles off/on and Sweep off/on. Frames without a canvas draw do not count as evidence that a toggle is off. The observer restores the canvas methods and cancels its animation-frame callback afterward. This replaces a synchronous click-and-read assertion that could run before the next redraw. `TestTheSessionsRadarInABrowser` passes with `-count=10` at the default CPU rate and again with `ATC_BROWSER_CPU_THROTTLE=4`, covering 60 viewport/theme cases in each mode. `ATC_BROWSER_CPU_THROTTLE` sets a positive integer CPU slowdown for repeated Sessions radar checks.

Browser validation covers state-group order, all shown rows and their progress/session indicators, bidirectional row/blip selection, remembered Items expansion, two panel columns, bounded scrolling with 1,000 items, distinct toggle states, display preference defaults and restoration, actual canvas draw calls for Sweep and Titles, shared filters and counts, control placement and restoration, full-screen redraws and persistence, attention selection, responsive layout, and screenshots at wide desk, standard desk, and phone sizes.

## Not done

No new filter types, framework, build step, or database change.
