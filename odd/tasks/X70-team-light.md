# X70 A coordinator lights its whole project, and a toggle turns the light off

Branch `fix/x70-team-light`. Specs: console-api.md ("The radar": "Display controls", "Session roles"; "Tests of the UI").

## Scope

- **The cause.** Hovering or pinning a coordinator on the Sessions radar lit only the sessions linked to its lane: workers through `coordinator_lane_id` and role sessions through `for_lane`. The light showed only when that set held more than the coordinator. A link goes stale when a coordinator restarts after its roles or workers launched (their `for_lane` or `coordinator_lane_id` names the old lane), and sessions the owner launches have no link. So a new project, whose coordinator had been restarted after its planner launched, lit nothing.
- **The light takes in the project.** A coordinator now lights every shown session of its own project (the same `project_id`), the sessions linked to it from any project as before, and the satellites and nested sessions of all of them, however deep (`LabRadar.lightSet`). Team lines still come from the links alone.
- **A lone coordinator lights itself.** A coordinator with nothing else to light still lights itself and dims the rest, so a press always shows something. The scope says the light on its box: `data-team-lit` (the lit coordinator's lane, or empty) beside `data-team-light` (how many others are lit), since a count of 0 no longer means no light.
- **The toggle.** "Light a coordinator's project", a display control of the Sessions radar's options after Radio, on by default and remembered per device with Sweep, Titles, Details, Sector names and Radio (the `team` key of the page's stored display options). Off, hovering or pinning a coordinator dims nothing and names as usual; the coordinator's links still show, as a selected blip's do.
- The legend's note says "to light its project and team".

## Decisions

- **Same project, plus the links.** The light keeps a linked session of another project (a worker a coordinator launched elsewhere), since the link still says it serves this coordinator; it adds the project, which needs no link to be current.
- **A coordinator without a project lights only its linked team**, not every other session without a project: "no project" is not a project.
- **The Work radar has no light and no toggle.** Its blips are work items, none of them a coordinator, so the light never applies there; the control is added only where the scope is told it shows coordinators (`coordinators: true`, the Sessions radar).
- **A new key, `team`.** An earlier `teams` toggle was removed before; its stored value carries no choice into the new control, which is on unless the owner turns it off.

## Tests

On Linux with a disposable `HOME` and SQLite, in the headless shell of Chromium 1248.

- `node --test web/app/*.test.js`: 449 pass. New: `lightSet` lights a coordinator's project (a planner whose `for_lane` is stale and a worker with no link), a worker it launched in another project with that worker's satellite and a session nested under the satellite, the other project's coordinator taking in that worker too, a lone coordinator itself only, a coordinator without a project only its links, and nothing for a worker. Updated: the display options default `team` on, keep it off once stored, and ignore the old `teams`.
- `TestRadarBlipSystem` (updated): the planner of the fixture now has a stale `for_lane` and the reviewer none; hovering and pinning the coordinator lights six blips (three workers, the nested session, the planner, the reviewer) with the three links, harbor dims to 20% and is not named. With the toggle off the pinned coordinator dims nothing (`data-team-lit` empty, harbor's stalled worker at full opacity, links still shown) and the stored options say `team: false`; on again, the project lights.
- `TestRadarRolesAndProjectTeamColors` (updated): the pinned coordinator lights its planner and reviewer, which serve no lane; a coordinator alone in a second project, pinned with every project shown, lights itself (`data-team-lit` its lane, `data-team-light` 0) while the four sessions of the other project dim to 20%. The lone coordinator comes last: a new project filter loads the sessions again, and the reply redraws the real blips over the six coordinators the test draws itself (2 of 20 stress runs failed with it before them).
- Both tests fail with the old links-only light (the light counts 4 and 1 instead of 6 and 3).
- `TestRadarOperations` (updated): the pinned harbor coordinator lights every other harbor session shown (`data-team-light` the harbor options less one, with `data-team-lit` its lane), not only its worker.
- `go test -tags browser -run 'Radar|Work|Conversation|Sessions|Inbox|Broadcast|OwnerBlockers|Kept|ViewToggles|Header' ./internal/integration/browser/`: every test passed but `TestRadarOperations`, which expected the links-only light of 1 and was updated as above (498 s).
- Stress gate, `scripts/stress.sh -tags browser` (`-race`, two CPUs beside two busy loops, 20 runs each): `TestRadarBlipSystem` and `TestRadarRolesAndProjectTeamColors`, 40 runs in 234 s; `TestRadarOperations`, 20 runs in 830 s. All passed.
- `golangci-lint run` (2.15.0): no issues.

## Review fixes

- **The light was quadratic, and ran every frame.** `lightSet` scanned every blip once per level of nesting, so a reverse-ordered chain of 1,000 nested sessions under a coordinator admitted one session a pass: about 12 ms a call on a Linux desk (the review measured 121 ms on its machine), on every frame drawn while the coordinator was hovered or pinned. It now builds indexes of the blips by ID, project, link and parent (`LabRadar.lightIndex`) and visits each lit blip once: 0.16 ms a call on the same chain. The radar keeps the index per update of the blips and the lit set until the blips, the lit coordinator or the toggle change, so a frame under a lit coordinator computes nothing.
- The behaviour does not change: the review accepted both judgment calls (a linked worker of another project stays lit; a lone coordinator fades in with the arrival animation).

### Tests

- `node --test web/app/*.test.js`: new, the linear light against the first, quadratic one (kept in the test) for every blip of the fixture and of 50 seeded random lists of 40 blips, with and without a prebuilt index; and a reverse-ordered chain of 1,000 nested sessions lit in fewer than 20 field reads a blip (counted through a proxy, not timed), where the first light reads more than 100 a blip.
- `go test -tags browser -run 'Radar|Work|Conversation|Sessions|Inbox|Broadcast|OwnerBlockers|Kept|ViewToggles|Header' ./internal/integration/browser/`: passed (714 s).
- Stress gate, `scripts/stress.sh -tags browser` (`-race`, two CPUs beside two busy loops, 20 runs each): `TestRadarBlipSystem`, `TestRadarRolesAndProjectTeamColors` and `TestRadarOperations`, 60 runs in 1041 s, all passed.
- `golangci-lint run` (2.15.0): no issues.
