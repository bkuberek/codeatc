# G27 The command center, phase 1: design and prototype

Branch `design/command-center`. Proposal: [0010-command-center.md](../../docs/proposals/0010-command-center.md). Specs read: console-api.md ("Web UI", "The radar", "Tests of the UI"), work.md ("The Work page"), demo.md.

## Scope

The owner asked for the radar (Sessions in Radar view, and the Work page's radar) to be redesigned on purpose, on desk and phone, with the blips, and coordinators above all, designed as a system. This task audits today's page, writes the design as proposal 0010, and prototypes it on the real app far enough to judge with `atc-tower demo`: the layout at every size, the blip system, the panel and the bar.

It is design work for the owner's approval, not a release. The specs and the tests move in the slices of the proposal's migration plan, once the design is accepted; until then this branch is not meant to merge.

## Decisions

- **The circle owns the square.** The bar (the readout and the controls) lies over the square's corners only when the square is 640 px or more; otherwise it is a row above the square (upright) or a rail at its side, so the circle never shrinks for a control and Filters never moves to another corner.
- **One layout rule.** Below when the frame is upright (H at least 0.85 W), beside when a square of at least 85% of min(H, 480 px) fits beside a 22 rem panel, a drawer otherwise; the same in normal and full-screen mode. A tablet on its side gets the panel beside instead of a drawer, and a phone on its side scrolls the page's bar away so the frame fills the screen.
- **One encoding per question.** Shape is the role (a worker's dot, a project role's hexagon, a coordinator's station, a nested session's satellite), colour, fill and motion the state, the ring the project and its context. The provider is a dot on the ring; Codex is no longer a diamond and the P and R badges are gone.
- **Coordinators are anchors.** Twice a worker, a turning beacon and a soft light of the project's colour, always named on a plate with the team's size, drawn last; hovering or pinning one lights its team and dims the rest.
- **One drawing for scope, key and card.** `drawBlip` draws every blip and `LabRadar.glyph` puts one on a Night tile, which the legend, Needs attention and the card use.
- **The readout spotlights.** One count per state over or beside the scope, which is the key to the colours; a press dims every other state.
- **The banners fold into the panel.** In Radar view the Sessions page's two banners become the first rows of Needs attention.
- **One stylesheet for the radar.** Every radar rule moved from `app.css` to `radar.css`, written as one design instead of layers of overrides.

## Tests

- `node --test web/app/*.test.js`: 384 pass. `radar.test.js` expects Items open by default; `theme.test.js` reads the display toggles' colours from `radar.css`.
- `go test -race ./internal/console/webui/` under a temporary home: pass (it serves the embedded files, `radar.css` among them).
- golangci-lint 2.15.0 on `./web/...` and `./internal/console/webui/...`: no issue. `make hygiene`: no match (generic rules; no private denylist on the machine that ran it).
- The radar's browser tests (`-run 'TestRadar|TestTheSessionsRadarInABrowser|TestTheWorkViewInABrowser|TestTheRadarDrawsAThousandBlips'`, headless Chromium, SQLite): eight fail on assertions of the old design, listed with their reasons in proposal 0010, "The prototype"; the others did not fail. `TestTheRadarDrawsAThousandBlips` failed at first (median 292 ms, ratio 1.26) and passes after the label grid, `content-visibility` on Items and reading the colours once (median 130 ms; main measured 175 ms on the same host).
- Screenshots of today's page and of the prototype at 390×844, 844×390, 768×1024, 1024×768, 1440×900 and 2560×1300, and at the real Android viewports 480×860, 480×990, 1040×300 and 1040×420, light and dark, normal and full screen, on Sessions and Work, from `atc-tower demo` under a temporary home, kept with the review material outside this repository. No Go or browser test changed, so the stress gate has nothing to run.

## Not done

- The specs: they change slice by slice (proposal 0010, "Migration in slices") after the owner's decision.
- The browser tests' new geometry and the stress gate: with each slice.
- The Teams toggle's removal and the sector names' long form: later slices, if the owner accepts them.
