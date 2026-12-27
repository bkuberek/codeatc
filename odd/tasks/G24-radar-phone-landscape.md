# G24 Radar on a landscape phone

Branch `fix/radar-phone-landscape`. Spec: console-api.md, "The radar".

## Scope

Make normal Radar view usable on short landscape phones, on Sessions and Work. Keep fullscreen and the desktop broadcast composer behavior unchanged.

## Decisions

- At a touch viewport no taller than 500 CSS pixels in landscape, put the controls in a reserved row above the plot. Compact the shell and heading; size the square from the remaining height rather than enforcing a 240 px minimum.
- Use the actual remaining width, not the desktop breakpoint, to decide whether the independently scrolling details panel fits beside the square. Retain the 16 px gap and the drawer when space is narrower.
- Clamp canvas text positions to all four edges and ellipsize text wider than the square. Include the rotated sector label's project marker in its bounds.
- Cover normal landscape separately from existing native-fullscreen tests, using 844x390 and 915x412 touch viewports at 3x scale, in both themes, on both pages. Inspect transformed glyph bounds using long coordinator and sector labels.

## Tests

- Chrome stable 159 on macOS: `go test -race -tags browser ./internal/integration/browser/ -run '^TestRadarShortLandscape$' -count=1` passed at both requested sizes, in both themes, on Sessions and Work. Sixteen screenshots, including the deliberately crowded edge-label fixture, are kept outside the repository.
- `scripts/stress.sh -tags browser -run '^TestRadarShortLandscape$' ./internal/integration/browser` passed 20 consecutive runs with `-race` and two CPU loaders in 930 seconds. On macOS, without taskset, the tests and loaders share all CPUs.
- `go test -race ./web ./web/app` and `go test -race ./internal/console/webui` passed (the app asset directory has no Go tests).
- The package inventory check and default golangci-lint 2.15.0 passed. The installed lint used `--allow-parallel-runners` because another runner held its lock; mise's installation attempt failed artifact attestation. Optional browser-tag lint reported six existing findings in unchanged files, none in this task's test.
- `node --test web/app/*.test.js` passed all 384 tests after the load gate finished. Two earlier runs (including a serial retry) failed only the unchanged markdown pathological-text timing assertion under concurrent compilation; no timeout or test was changed.
- The whole browser package was attempted with `go test -race -tags browser -timeout 20m ./internal/integration/browser/`. It did not pass: unchanged `TestOwnerBlockersOnTheWorkPage/phone-dark` failed Chrome allocation, then the package hit its 20-minute limit while `TestRadarCommandCenter/landscape-full-light` was running. These failures were not investigated as part of the normal short-screen layout fix.
- No local Docker daemon socket was available; Postgres browser verification is left to CI. No store code changed.
- `make hygiene` passed.

## Not done

Desktop broadcast panel changes belong to a separate task. No provider or store behavior changes. The tests cover two landscape sizes where the panel fits beside the square; a narrower landscape size with the drawer, and transitions between normal, fullscreen and portrait, are a follow-up.

## CI fix

The existing landscape toolbar tests exposed two regressions after the controls moved above the plot. The circle-clearance test still expected split controls in normal landscape, contrary to the short-screen rule. It now expects no split in that mode and verifies that every button stays outside the plotting square, while preserving split and circle-clearance checks for portrait and fullscreen. The spec makes that exception explicit.

The short-mode options popover starts at the plotting square’s top, so its height now uses that square’s remaining height without subtracting the reserved control row again. Its viewport bound uses the actual room below its top, without a minimum that can exceed the available space. Work’s search field can also shrink inside the options: its list-view minimum width otherwise overflows the narrow square. The existing options test retains all edge, scrolling, and final-toggle visibility checks.

A loaded Chrome stable stress run also exposed a fullscreen-entry timeout in the control-layout test before any geometry assertion. That test now resolves and focuses the current fullscreen button in the page, then sends trusted Enter. This avoids both retaining pointer coordinates across a later layout change and the stale protocol node ID seen when the first keyboard attempt used protocol-based focus. Native fullscreen and all geometry checks remain required; the dedicated fullscreen interaction tests retain pointer activation coverage.

The full Postgres browser run also exposed a thousand-blip update-budget failure (ratio 1.086), reproduced in isolation (1.083). An isolated `origin/main` baseline at `05800f4` passed on the same machine and browser (0.737). Each blip now caches its fitted title and sub-line by source text, font, and available width, instead of repeating ellipsis measurements every animation frame. Resize and font loading clear the cache; removed blips release entries. Position clamping remains unchanged. Unit tests cover reuse, source/font/width changes, and empty labels.

The CI fix verification includes:

- All radar tests: `go test -race -tags browser -run 'TestRadar' ./internal/integration/browser/` passed on SQLite and Postgres, including `TestRadarShortLandscape` on both pages.
- Chrome stable 159: the focused short-landscape, options-fit, and control-clearance tests passed; screenshots are kept outside the repository.
- Options-fit stress: 20 consecutive Chrome stable runs passed with `-race` on one pinned CPU beside a CPU loader, on Postgres (809 seconds).
- Control-clearance stress: 20 consecutive Chrome stable runs passed with `-race` on CPU 0 beside a CPU loader, on SQLite (1,392 seconds).
- Before label caching, the full browser package passed on SQLite (2,496.8 seconds). The pre-cache Postgres run had 69 passing tests and the one performance failure described above. After caching, `TestTheRadarDrawsAThousandBlips` and `TestRadarShortLandscape` passed together on Postgres with the headless shell; the update-budget ratio was 0.879.
- `node --test web/app/*.test.js` passed all 387 tests.
- `mise x golangci-lint@2.15.0 -- make lint` passed with zero issues.
- After caching, the same performance and short-landscape tests also passed together in Chrome stable 159 on SQLite; the update-budget ratio was 0.878, and refreshed screenshots are kept outside the repository.
- `go test -race ./web ./web/app ./internal/console/webui` passed after the cache change; web UI tests also passed on Postgres.
- `make hygiene` passed with the generic rules and private denylist.
