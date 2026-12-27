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

- Chrome stable 159 on macOS: `go test -race -tags browser ./internal/integration/browser/ -run '^TestRadarShortLandscape

## Not done

Desktop broadcast panel changes belong to a separate task. No provider or store behavior changes.
 -count=1` passed at both requested sizes, in both themes, on Sessions and Work. Sixteen screenshots, including the deliberately crowded edge-label fixture, are kept outside the repository.
- `go test -race ./web ./web/app` and `go test -race ./internal/console/webui` passed (the app asset directory has no Go tests).
- The package inventory check and default golangci-lint 2.15.0 passed. The installed lint used `--allow-parallel-runners` because another runner held its lock; mise's installation attempt failed artifact attestation. Optional browser-tag lint reported six existing findings in unchanged files, none in this task's test.
- `node --test web/app/*.test.js` passed all 384 tests after the load gate finished. Two earlier runs (including a serial retry) failed only the unchanged markdown pathological-text timing assertion under concurrent compilation; no timeout or test was changed.
- `scripts/stress.sh -tags browser -run '^TestRadarShortLandscape the generic rules; no private denylist was configured.

## Not done

Desktop broadcast panel changes belong to a separate task. No provider or store behavior changes.
 ./internal/integration/browser` passed 20 consecutive runs with `-race` and two CPU loaders in 930 seconds. On macOS, without taskset, the tests and loaders share all CPUs.
- The whole browser package was attempted with `go test -race -tags browser -timeout 20m ./internal/integration/browser/`. It did not pass: unchanged `TestOwnerBlockersOnTheWorkPage/phone-dark` failed Chrome allocation, then the package hit its 20-minute limit while `TestRadarCommandCenter/landscape-full-light` was running. These failures were not investigated as part of the normal short-screen layout fix.
- No local Docker daemon socket was available; Postgres browser verification is left to CI. No store code changed.
- `make hygiene` passed the generic rules; no private denylist was configured.

## Not done

Desktop broadcast panel changes belong to a separate task. No provider or store behavior changes.
