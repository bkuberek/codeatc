# G35 The Work page's filters take several values

Branch `feat/work-multiselect`. Specs: work.md ("The Work page": Lanes, Columns, Radar, Filters).

## Scope

The lane, state, label and assignee filters of the Work page each take several values. An item passes such a filter when it has any of the chosen values, and must pass every filter that has a choice; a filter with no choice passes every item. The session filter stays a single choice; Ready only, Show older and the text box are unchanged. A **Hide done** checkbox beside Ready only is the state filter without Done. The filters show on every view, as before, and in Radar they move into its options as before.

- `web/app/ui.js`: `LabUI.multiSelect`, a reusable multi-select: a `<details data-key>` whose button names the choice ("Any state", one value's name, or "3 states") and opens a checklist with All and None. Escape closes it and returns focus to the button; a press outside closes it; the arrow keys move between the boxes. Being a `<details data-key>` with focus keys on its parts, `captureState` keeps it open, with its focus, across the page's redraws and snapshots.
- `web/app/work.js`: `matches`, `lanes`, `columns` and the filter row use arrays. `loadPrefs` reads a saved single value as a one-value array and a malformed value as no choice. `filterCount` gives the radar's Filters badge the number of filters with a choice, not the number of values. Canceled shows as a column, and on the radar, when the state filter's choices include it.
- Hide done (`hidesDone`, `hideDoneStates`) has no preference of its own: it is checked when the state choice leaves Done out. Checking it takes Done out of the choice, and no choice becomes every open state (Done and Canceled left out); clearing it puts Done back, and every state but Canceled becomes no choice again; ticking Done in the checklist clears it.
- `web/app/app.css`: the control, in both themes from the shared tokens; on a phone the checklist opens in the row, with 44 px rows.

## Decisions

- The control is built on `<details>`/`<summary>`, so it gets the button role and expanded state from the browser and keeps its open state through the existing `captureState`, the same mechanism the page already uses for its disclosures.
- Hide done derives from `prefs.state` so the checkbox and the checklist can never disagree, and the radar counts it as the state filter, once.
- With no state choice, Hide done means every open state and leaves Canceled out, so Canceled stays hidden as by default and shows only when the owner ticks it.
- A change applies at once and redraws the page, as the single selects did; the checklist stays open so several values can be picked in a row.
- A saved value missing from the snapshot (a lane, label or assignee) stays in the checklist so it can be cleared.
- Escape in the checklist is consumed, so in full-screen Radar it closes the checklist, not full screen.

## Tests

- `node --test web/app/*.test.js`: matching with several values per filter and across filters, the prefs migration from single values and malformed values, the Canceled column and radar rule with several states, and the filter count, and Hide done against the state choice in both directions.
- Browser, `TestWorkMultiSelectFilters` at desk and phone sizes in light and dark: a saved single value reads back; the button opens the checklist; a box applies at once with the checklist open and its focus kept; arrow keys and Space pick a second state and both columns' items show; Escape closes and returns focus; a press outside closes; two lanes show only those lanes; Canceled appears as a column when chosen; the choice survives a reload as arrays; the radar shows the same items with "Filters, 2 active"; None clears a filter; Hide done hides the done item without showing Canceled, ticking Done in the checklist clears it, and it works in Radar; the phone checklist fits the screen with 44 px rows.
- The existing Work, lanes, owner-blocker, radar-press and view-header tests drive the new control instead of the select; the full-screen radar test now also checks that Escape closes the checklist and keeps full screen.

## Not done

Nothing.

## Review fix

The review found that choosing Done alone and then checking Hide done left no state choice, so done items stayed visible and Hide done unchecked itself. Hide done now turns Done alone into every open state, as it does with no choice; a node test covers it, and work.md says so.
