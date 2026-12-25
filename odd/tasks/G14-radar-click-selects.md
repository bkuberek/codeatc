# G14 Radar clicks select and pin

Branch `feat/sessions-project-sectors`. Spec: [console-api.md](../../docs/specs/console-api.md), "The card" and "The keyboard."

## Scope

Sessions and Work radar clicks select a blip and pin its card without opening a page or item sheet. Repeated phone taps keep that selection. Clicking another blip changes the pin; clicking empty scope or pressing Escape clears it. Hover previews an unpinned blip and clears when the pointer leaves. A pinned card stays selected while the pointer moves elsewhere.

Open and Enter open the selected session or work item. Space no longer opens it. The visible legend explains these actions, and clearing the selection also clears the accessible option's selected state.

## Tests

`node --test web/app/*.test.js` passes all 290 tests. `TestRadarClickPinsSelection` and `TestSessionsProjectFilterAndSectors` pass together. The click regression checks Sessions and Work on desktop and phone, hover and pointer leave, pinning across hover, repeated clicks, another blip, empty scope, Escape, Space, Open, and Enter on the work sheet. Conditions determine readiness; the test uses reduced motion for stable canvas hit positions. Screenshots show pinned selections on each page and size.

Final combined-branch validation passes: all 292 Node tests; `go test -race ./...` on SQLite; `go test ./...` on disposable Postgres 16 with tmpfs storage and a required database; the full browser suite with `ATC_BROWSER_TESTS=1`; and golangci-lint. The full Go checks use the installed ShellCheck binary ahead of the broken environment shim. Post-commit `make hygiene` passes with the private denylist.
