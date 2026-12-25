# G16 View toggles in page headers

Branch `feat/sessions-project-sectors`. Specs: [console-api.md](../../docs/specs/console-api.md), "The radar," and [work.md](../../docs/specs/work.md), "The Work page."

## Scope

Move Sessions' List | Radar toggle into the page header beside Launch, and Work's List | Columns | Radar toggle beside Refresh. The content no longer reserves a separate row for these controls. Both pages retain their accessible group names, pressed states, keyboard activation, and existing saved choices.

The phone header shows the title and view toggle on one compact line. Long titles truncate visually; controls can wrap at narrow widths. Launch retains its floating phone action. Work's view buttons keep their DOM nodes across snapshots and view changes, so activating them by keyboard preserves focus. The radar scope also has a stable focus key: Work detaches and reattaches its content during redraws, and the page restores focus to the scope before the next keyboard action.

## Tests

`node --test web/app/*.test.js` passes all 292 tests; golangci-lint reports no issues. `TestViewTogglesInPageHeaders` passes on desktop and phone in both themes, checking header placement, the absence of a separate toggle row, keyboard activation and retained focus, saved views, all three Work modes, and usable controls without horizontal overflow at 320 px. Screenshots cover both headers and radar modes in both themes, including the narrow phone layout. A focused-scope redraw check reproduces the lost-focus failure before the stable key is added and passes with it. Existing Work browser tests address the view controls through their new page-header location.

Final validation passes: all 292 Node tests, `go test -race ./...`, the full browser suite with `ATC_BROWSER_TESTS=1`, golangci-lint, and post-commit `make hygiene` with the private denylist. The full Postgres 16 suite passed for the preceding radar changes; this task changes header layout and focus restoration only. The full Go run uses the installed ShellCheck binary ahead of the broken environment shim.
