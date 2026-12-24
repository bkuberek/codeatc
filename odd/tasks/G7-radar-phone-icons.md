# G7 Radar on phones and icon controls

Branch `fix/radar-phone-icons`. Spec: [console-api.md, The radar](../../docs/specs/console-api.md#the-radar).

## Scope

Sessions and Work share a radar frame that measures its available width and height. Portrait frames put the details panel beneath the width-sized square scope, filling the remaining height with internal scrolling. Wide landscape frames retain the side panel. Short, narrow landscape frames use a drawer.

The frame reserves space above the canvas for a single row of Filters, Details, and Full screen icon buttons. This prevents controls from covering ring labels. Filters includes an active-count badge; all buttons have accessible labels, tooltips, and state attributes, with 38 px targets and 44 px targets for touch. Details toggles and remembers panel visibility in every layout. T and F retain their existing behavior.

## Decisions

Shape uses the measured frame content width and the available viewport height below its top, after padding. Portrait means height exceeds width. Other frames use a side panel at 1100 px content width or more, reserving 22 rem plus a 16 px gap; narrower landscape frames use a drawer. The reserved control row is 52 px, or 58 px for coarse pointers. The spec records these rules before the implementation.

Browser assertions use measured panel width for the existing two-column panel behavior: the reserved row can make the scope shorter and leave a wider side panel on the same desktop viewport.

## Tests

Browser coverage compares scope, panel, and control-row bounds in portrait full screen, checks accessible button labels and target sizes, and captures panel and filter states. Portrait cases include 390×844 and the 480×1040 fallback at device pixel ratio 3, alongside desk and wide frames in both themes. Work exercises the same shared layout. Phone rotation checks the landscape drawer. The 1440×3120 DPR 3 run was terminated while processing the large captures, so verification uses the smaller portrait fallback.

Validation commands:

- `node --test web/app/*.test.js`: 258 tests passed.
- `ATC_BROWSER_TESTS=1 go test -tags browser ./internal/integration/browser/`: the full browser suite passed in 164 seconds.
- `make hygiene`: public-file checks with the configured denylist.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.
- `ATC_BROWSER_TESTS=1 go test -tags browser -run 'TestThe(SessionsRadarInABrowser|WorkViewInABrowser)/phone' ./internal/integration/browser/`: both radars passed, including portrait placement, accessible targets, and rotation.

Go checks use the pinned toolchain, a temporary home, and shared module and build caches. Screenshots are retained outside the repository.

## Not done

Other text controls remain unchanged. Candidates for a separate icon pass include Work’s Refresh button and Sessions’ Message, Rename, Terminal, Pane view, and Files actions. Their labels and discoverability need a separate review.
