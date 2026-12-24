---
status: landed
---
# F5 The sessions radar

Branch `feat/radar-view`. Specs: console-api.md ("The radar", "Sessions", "Tests of the UI"), demo.md ("Live story"), work.md ("atc_progress").

## Scope

The Sessions page gets a List | Radar toggle, remembered by the browser, with the list as the default. The radar shows the sessions the list shows, on a canvas scope in the brand's look: each machine a sector, each session a blip whose distance from the centre is its work left, from the steps it reported with `atc_progress` (F4) or else its state. A card on hover or selection, a click or Enter to open, arrow keys between blips, a listbox of options for screen readers, a sweep that stops for reduced motion and while hidden. The session list's JSON carries the `atc_progress` columns, which it lacked although the spec said a session is every column of its row. The demo's workers report steps, and `scripts/demo-record` gains a radar screenshot and clip, not recorded here.

## Decisions

- **Canvas, not SVG.** The scope redraws every frame while the sweep turns; the rings, ticks and sector names go once into a layer of their own, so a frame is one image and a shape per blip. SVG would restyle a node per blip per frame.
- **A Night screen in both themes**, as the spec already makes terminals and the brand makes its radar. The legend and the card follow the theme.
- **Without steps, time stands for turns.** The list does not count a session's turns, and a new query per refresh would cost the database; a working session drifts in with the time it has run (halfway to the cap after 30 minutes), which is monotonic, deterministic and free.
- **Waiting holds at the drift of the moment it began waiting** (`state_at`), so a page opened later draws it where it stopped.
- **Unreachable and stalled are the red of errors**, as their badges are in the list.
- **A finished session fades to a faint blip at the tower instead of vanishing**, so it can still be found and opened until it ends.
- **An item closed in the tracker does not move its session:** the radar reads only the session list; the session's own `done` report moves it.
- **Machine names run along the ring**, as bearings do, so long names at the sides need no more margin than at the top.
- **The keyboard sees a listbox** with `aria-activedescendant`: one tab stop, options in sector order, Enter opens; the canvas is `aria-hidden`.

## Tests

- `node --test web/app/radar.test.js`: the radius from steps whatever the state; done, all steps and ended at the centre; starting, idle and in review by state; the drift, its half time and its cap; waiting and blocked held; the tone; malformed steps; sectors in name order with a kept sector for an empty machine; angles inside their sector, the same for the same ID, spread across it.
- `go test ./internal/console -run TestOwnerSessionsCarryTheProgressReport`: the list carries the report, null before any.
- `go test -tags browser -run TestTheSessionsRadarInABrowser ./internal/integration/browser` at 1440×900 and 390×844 in both schemes, with screenshots.

## Not done

- The radar clip is in the storyboard but not recorded; the owner records the media.
