# G11 Keep radar options clear of the panel

Branch `feat/board-links`. Specs: console-api.md ("The radar"), work.md ("The Work page").

## Scope

Prevent the expanded radar options from covering the panel caption or its first rows in Sessions and Work, in normal and full-screen layouts on desktop and phone.

## Decisions

Reserve the measured expanded-toolbar height below the frame controls, moving the scope and panel beneath it. This keeps the same filter nodes and remembered expansion behavior, avoids overlay collisions with side panels, and puts drawer captions below the controls too. Observe the toolbar's size so wrapping, font loading, refreshes, and viewport changes update the reservation. Tall controls scroll within their own row; short frames retain the minimum scope and can scroll.

## Tests

Browser assertions check that the expanded toolbar has positive size, stays within the viewport width, sits above the scope, and does not overlap the visible panel caption. The matrix covers Sessions and Work, side panels, panels below the scope, phone and desktop drawers, short windows, normal and full screen, both themes, and close/reopen behavior. Screenshots cover every case. The shared capture helper uses PNG output to match its filenames. The existing phone regression now accepts a drawer when the expanded toolbar leaves insufficient room for a below-scope panel and checks caption clearance in either layout. The existing Work regression sums state counts across swimlanes instead of assuming one board row; its phone case passes. The Node suite (282 tests) and lint pass. The full browser suite passes after these regression updates. The full Go race suite has only the known local shellcheck-shim failure; no race failure is reported.
