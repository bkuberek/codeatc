---
status: landed
---
# F6 The Work page

Branch `feat/radar-view`. Specs: work.md ("The Work page", "On the project list"), console-api.md ("Web UI", "Work in the UI", "Tests of the UI").

## Scope

A project's Work tab becomes a page of its own, `#/projects/{id}/work`, at the window's full width, because a ledger can hold a thousand items. The project page keeps Sessions and Files as tabs and links to the page; the project list's Work column links to it too. The page keeps everything the tab had (header, Refresh, ready queue, filters, item sheet, sessions on items and on none) and shows the items as a List, as Columns (the board) or on a Radar, remembered with the filters. The radar is the sessions radar's scope (F5) with items as blips.

## Decisions

- **Radius is the state, the angle a first label.** Placing items by state on the radius and again by state on the angle would say one thing twice; labels say what an item is about. The 7 most common first labels get a sector each, in name order, then "other labels" and "no label"; assignees were the other candidate, but most items of a ledger have none, which would put nearly everything in one sector.
- **What the radar shows is what the columns show**: done is the last 7 days and at most 30, canceled only when the state filter asks, so a ledger's history does not pile up at the centre.
- **A session on an item is a light ring and a dot of its provider's colour per session**, the provider mark the sessions radar uses.
- **A thousand items stay quick**: blips are smaller past 300, labels at most 14 and given first to items with live sessions; one canvas layer holds the static scope. A full update of 1,000 blips measured 8 ms and the sweep kept 60 frames a second in headless Chromium.
- **Enter opens on its release.** Opening on keydown let the rest of the key reach the sheet's first button and close the sheet again; this is the sessions radar's keyboard too.
- The demo recorder opens the Work page directly, and gains a work radar screenshot; its board clip now films the page.

## Tests

- `node --test web/app/work.test.js`: the radar's groups (top labels in name order, the rest together, no labels at all) and what it shows (recent done, canceled on request), and the three views' names.
- `go test -tags browser -run 'TestTheWorkViewInABrowser|TestTheRadarDrawsAThousandBlips' ./internal/integration/browser`: the page from the project page's link at full width, the three views, the radar's options and caption, Enter for an item's sheet; 1,000 blips under 100 ms an update and at least 30 frames a second.

## Not done

- The project page no longer shows the work inline; its link is one click away.
