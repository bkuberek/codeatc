# G27 C1 Radar blips by role

Branch `feat/radar-c1-blips`. Specs: console-api.md ("The radar": "The angle is the machine", "A blip", "Session roles", "Teams", "Context fill", "Chosen sessions", "The keyboard"; "Tests of the UI"), work.md ("The Work page", the radar's blip sentence).

## Scope

The first slice of the radar's command-center redesign: the blip system.

- One drawing function, `drawBlip` in `web/app/radar.js`, draws the scope's blips, and `LabRadar.glyph` draws one blip on a small Night tile with it for the legend and the card's head.
- The role is the shape: a worker is a dot, a project role (planner, reviewer, any role of the project) a hexagon, a coordinator a station (a disc with a dark core, a thicker project ring, four beacon arcs in the project's colour and a soft light behind it). A nested session whose parent is shown is a satellite on a tether round its parent.
- The provider is a small dot of its colour on the ring at the top right. Codex is no longer a diamond, and the P and R badges are gone.
- Starting and pending, done, and unreachable or stalled sessions are hollow; a lost one is dashed with a cross. Waiting pings, a starting blip turns a short arc, a working coordinator's beacon turns once every 25 s; reduced motion stills all of them.
- The selected blip has a lock-on reticle; a chosen one keeps its dashed Beacon ring, outside its outermost mark.
- Coordinators are always named on a plate in their project's colour. A plate that cannot sit beside its station moves along its column with a leader line, and is left out when no place is free, rather than piled at the edge.
- Labels follow the proposal's order, caps and cuts, never cover another label, another blip, a control or the band outside the rim where the sector names are, and sit flush right when they are left of their blip.
- Hovering or pinning a coordinator lights its team (its workers, the roles serving it and their satellites): the rest dims to 20% and only the team is named. The Teams display toggle is removed; team links show for the selected or hovered blip.
- No two blips overlap. `LabRadar.spread` places them after the distance rule: a blip whose place is taken moves along the angle within its sector to the nearest free place at its own distance, then to the nearest free place on a nearby row in or out (at most 8% of the radius or one spacing), and inside the inner ring the rows fan out round the tower. Placement is computed when the blips, their distances or the scope's size change, not per frame, so it is stable and deterministic.
- The legend ("Reading the radar") on Sessions and Work draws its keys with the glyphs, in three groups on Sessions (who, how it is doing, whose).

Left to later slices: the scope's rings, sectors, ticks, runways and sweep (C2), the layout and the bar with its readout (C3), the panel, Needs attention and the banners (C4), and the phone on its side (C5).

## Decisions

- **Placement order and bounds.** Blips are placed by tier (coordinators, project roles, the other live blips, then done and ended) and then by ID, so coordinators keep their place and the same input always gives the same picture. The angle within a sector is a hash and carries no meaning, so a crowded blip moves along it before it moves in or out; the distance moves at most 8% of the radius or one blip's spacing, whichever is more, so it stays in its band on a phone as on a desk. Inside the inner ring, where room is smallest, the rows fan out from the tower to the inner ring, in the blip's sector and then all round the tower. A blip with no free place within these bounds keeps its own place: past that, meaning wins over spacing.
- **Stability.** The places are worked out on an update, a resize, and once any drifting blip has drifted 2 px from where it was placed; in between a drifting blip keeps its offset from its own distance, and the scope's easing smooths every change. An update that changes no blip's input reuses the last places.
- **A disc.** The disc no other blip may enter is the body and ring (a station's beacon), with 3 px between discs, enough to keep the provider's dot clear; a parent's disc includes its satellites' orbit. Transient marks (the ping, the reticle, the chosen ring, a station's light) are not part of it.
- **Work radar.** Work items take the same drawing by tone, so an item in review is hollow Sky with the turning arc, and a done item hollow faint Radar; an owner item is a rounded square.
- **Test seam.** The scope answers `position(id)`, where a blip is drawn, so browser tests find blips without recomputing the placement, and sets `data-team-light` on the scope to the size of the lit team.
- **Performance.** The Items list restores its scroll only when the owner scrolled it (setting it lays out every row), and `drawBlip` sets each style it uses instead of a save and restore per blip, so a thousand blips cost what they did before. Placing 1,000 blips from scratch takes about 20 to 40 ms in Chrome on a slow host, and runs only when the blips change.
- **Tests on macOS.** The command center's desk run chooses a blip with Cmd-click on macOS, where Ctrl-click opens the context menu and clicks nothing; elsewhere it keeps Ctrl-click. The radar accepts either.
- The proposal's readout spotlight, Items open by default and the panel head are not part of this slice.

## Tests

On macOS with Chrome stable, SQLite, and a disposable `HOME`:

- `node --test web/app/*.test.js`: 392 tests pass, with new ones for the role shapes and the placement (40 blips of one sector never overlap and keep their band, a full arc spreads into rows, done blips fan out round the tower, the same input in any order gives the same places, a coordinator keeps its place, a blip that moves where nobody is moves nobody else).
- `go test -tags browser -run 'Test.*(Radar|Work)' ./internal/integration/browser/`: new `TestRadarBlipSystem` and `TestRadarCrowdedBlipsStayApart`; `TestRadarRolesAndProjectTeamColors`, `TestRadarOperations`, `TestRadarCornerControlsAvoidCanvasLabels`, `TestRadarShortLandscape`, `TestOwnerBlockersOnTheWorkPage` and `TestRadarCommandCenter` changed to the new design. All passed, but for the thousand blips on a loaded host (below).
- `TestTheRadarDrawsAThousandBlips` stays within its budget (twice the reference) and at parity with `main`: run in turn on the same host, the update's median was 242 to 281 ms on this branch and 248 to 252 ms on `main`, against budgets of 259 to 293 ms; on a host loaded by another stress run both failed alike (ratio 1.09 here, 1.17 on `main`).
- `go test -race -tags browser ./internal/integration/browser/`: the whole package passed (73 tests, no race), with the thousand blips at a median of 148 ms against 155 ms.
- `make stress` (`-race`, two loaders, every CPU on macOS) selected the 14 tests this change adds or changes, or that reach a changed helper: 279 of 280 runs passed: 13 of the 14 passed 20 of 20, every test this change adds or whose own lines change among them, and the 14th 19 of 20. The one failure was a page load of `TestRadarToastsShowInFullScreen` (unchanged; it reaches the command center's probes) refused with `net::ERR_CONNECTION_RESET` before the radar opened; `scripts/stress.sh -run '^TestRadarToastsShowInFullScreen$'` then passed 20 of 20.
- `golangci-lint run` (v2.15.0): no issues. `make hygiene`: passed with the private denylist.

## Not done

The slices C2 to C5 of the redesign. On a very small scope (a phone on its side, before C5 gives it room) a crowded sector can still run out of free places, and those blips keep their own; smaller blips for small scopes are left to that slice.
