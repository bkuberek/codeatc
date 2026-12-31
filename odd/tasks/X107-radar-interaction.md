# X107 Radar interaction across updates

Branch `fix/x107-radar-interaction`. Specs: console-api.md ("The radar": "Layout and panel", "Panel items", "Groups", "Gestures", the composer).

## Scope

Six radar bugs found by a web UI bug hunt, each first turned into a browser test that failed on `main` at a desk's and a phone's size (`TestRadarInteraction`, `internal/integration/browser/radar_interaction_test.go`), then fixed:

1. **A group's list stayed open after its group dissolved.** `refreshGroups` forced a rebuild with `listedKey = ''`, which is also the key of "no group shown", so when the shown group dissolved `syncGroupList` saw no change and never hid the list: a "Group of 68" over the scope, with rows of blips that were gone, that neither Escape nor a click on the scope closed. The rebuild now uses `null`, which no key equals.
2. **A row chosen with Shift was pinned by a later update.** A modifier click chooses a row without pinning it, but the row keeps the focus. An update that moved the row (a change of state moves it to another group) put the focus back on it, and that `focusin` pinned it, opened its card and started its conversation. The re-focus in `drawItems` now runs under a flag that `selectItem` honours, and only when the row lost the focus.
3. **Hovering an Items row moved the row from under the pointer.** With nothing pinned, a mouse resting on a row selected it; in a one-column panel the card shows above Items and pushed the rows down about 200 px, so the click landed on another session, which was pinned instead. In a one-column panel a hover now selects nothing (`hoverSkips` takes the panel's width); the click, the focus or a tap selects. In the two-column panel, where the card is beside Items, a hover still selects.
4. **One Escape on the radar also closed the broadcast composer and lost its text.** The radar handles Escape on the scope (ending a spotlight, clearing a selection) with `preventDefault`; the composer's document listener ignored that and closed. It now returns when the event's default was prevented, so the next Escape closes it.
5. **Building the radar stored the panel's default as the owner's choice.** Setting `open` on the legend and Items disclosures at build fires `toggle` events, whose handlers stored the whole display, layout-chosen `panel` included; the next visit read it as the owner's choice. The handlers now store only a change, and the display is stored without `panel` until the owner presses Details, the panel's summary or the attention control.
6. **After a Shift-press dragged off its row, the focus stopped selecting rows.** `rowPress`, set on `pointerdown` so the focus the press gives is not a pin, was cleared only by a click; a press released elsewhere left it set and every later `focusin` was dropped. A mouse button's release anywhere, or a `pointercancel`, now ends the press (a touch or pen takes the focus after its release, with the click, which still ends it then).

## Decisions

- For bug 3 the hunt offered two fixes: reserve the card's room so the list never moves, or select on hover only where the card does not sit above Items. Reserving room would leave an empty block above Items in every narrow panel with nothing selected, so a hover now selects only in the two-column panel. The spec says so.
- The panel's state is stored only once the owner set it; every other display setting is stored as before.

## Tests

- `TestRadarInteraction` (desk and phone): all twelve cases failed on `main` and pass with the fix.
- `node --test web/app/*.test.js`: 484 pass; `hoverSkips` covers the one-column panel.
- `TestTheWorkViewInABrowser` now expects a hover over a row of a one-column panel to select nothing and a click to select it.
- `TestRadarBlipSystem` relied on bug 4: its Space opened the composer on Chosen, and the Escape that cleared the selection also closed the composer, so its next plain click pinned. It now presses Escape a second time to close the composer, as the spec says.
- The radar, Work and Sessions browser tests (`-run 'Radar|TestTheWorkViewInABrowser|TestWork|Broadcast|Composer|Kept'`, desk and phone sizes inside each test) pass on Chromium headless shell. Chrome stable is left to CI.
- `make stress` (the three changed tests, 20 runs each, `-race`, two loaded CPUs): 60 runs passed. `make lint` and `make hygiene` pass.

## Not done

Nothing in scope.
