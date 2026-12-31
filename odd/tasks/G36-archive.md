# G36 Done items archive out of the Work page's views

Branch `feat/work-done-archive`. Specs: work.md ("The Work page": Archived done items, Radar, Filters; "Task files"), data-model.md (`projects`, migration 0051), console-api.md (the project Settings panels).

## Scope

Done items made the Done column long and filled the radar. They are now archived: filtered out of List, Columns and Radar, never removed or changed in the tracker, the task files or the snapshot. Two project settings decide which, in a new Settings → Work panel:

- **Keep done items on the board for N days** (`projects.done_keep_days`, default 7, 0 to 3650). 7 is the old fixed rule; 0 archives every done item.
- **Show at most M done items** (`projects.done_max_items`, default 20, 0 to 1000), newest first by `closed_at` (or `updated_at`). The cap counts each lane on its own in Columns and List, and every done item together on the radar.

A done item past either limit is archived. A line **N archived · Show** ends each lane's Done column (Columns) and each lane's list (List), and sits in the radar panel's head; Show reveals them everywhere and the line then reads **N archived · Hide**. It replaces the **Show older** checkbox and keeps its saved preference (`older` in `lab-ui-project-work`), so an owner who had Show older on still sees everything. Lane headings and the Done column's count add "· N archived". Hide done (G35) applies on top.

- Migration `0051_done_archive.sql` (SQLite and Postgres) adds both columns with their defaults and range checks; no row is rewritten. The store reads them with the project and `PATCH /v1/projects/{project}` changes them, refusing values out of range.
- `web/app/work.js`: `archiveLimits`, `archived`, `filterItems` (now with the limits and per-lane or total cap), `archivedCounts`, `radarShown` (now filters the whole snapshot itself, with the total cap); `columns` no longer filters by age. The panel draws the archive lines and counts.
- `web/app/radar.js`: the panel head takes an optional control (`environment.headAction`). The Work page passes one node it keeps across draws, so a press on Show that a snapshot's redraw falls into still clicks.
- `web/app/projects.js`: the Work panel with the two number fields.

## Decisions

- The archive is worked out on the whole snapshot, before the filters. A filter then neither brings an archived item back nor archives another one in its place, and "N archived" counts the archived items that pass the current filters. So Hide done leaves nothing to reveal and the line disappears.
- Ties in the cap go by ID in numeric order, the same order as everywhere else on the page. An item with no time is never archived by age, as before, but counts as the oldest for the cap.
- Show stays a single page-wide preference, not one per lane: it is the old Show older preference renamed, which keeps saved choices working. Since it is no longer a filter, the radar's Filters badge does not count it.
- The settings are PATCH-only, like `trust_own_worktrees`. A new project takes the defaults.
- Moving old task files is left to each project's coordinator, because trackers differ. The files tracker expands its glob with `filepath.Glob`, whose `*` does not cross `/`, so `odd/tasks/*.md` never reads `odd/tasks/archive/`. work.md says so, and `TestTheReaderReadsOnlyTheCheckoutsTaskFiles` now puts a file in such a subfolder and checks that it is not read.
- The migration tests that stop before 0049 used to add `trust_own_worktrees` by hand for the store's project queries. They now share `addLaterProjectColumns` and `dropLaterProjectColumns`, which also cover the 0051 columns.

## Tests

- `node --test web/app/*.test.js` (471 pass): defaults and malformed limits; the age boundary (exactly N days kept), last-change fallback, unknown age, 0 days; the cap per lane and in total, ties by ID, unknown age as oldest, 0 items; filters neither restore nor shift the archive; Hide done on top; the count per lane; Show reveals all; the filter count without Show.
- `go test -race` of `internal/store`, `internal/console/coordinators` and `internal/integration` on SQLite and on Postgres 16 (tmpfs), and of `internal/daemon/work/...` on SQLite. `TestTheDoneArchiveSettings` checks the defaults, a PATCH of each limit (0 and the maxima included), and that out-of-range values are refused and change nothing.
- Browser, `TestWorkArchivedItems` (it replaces `TestWorkOlderItems`), at desk and phone sizes in light and dark. In List, Columns and Radar: an 8-day-old done item is archived and a fresh one is not; the line reads "1 archived · Show", the lane heading and the Done column count it; Show reveals the item and Hide hides it again. Show is remembered when the page opens again. Settings → Work saves "Show at most 0", and the radar then archives both done items ("2 archived"), as do the columns. Hide done removes the line. It passed 20 runs in a row with `-race`, on one CPU under a busy loop. The existing Work, radar, project, owner-blocker, view-header, icons and trust-setting browser tests pass with headless Chromium.
- `golangci-lint run`: 0 issues.

## Not done

The new browser test was run with headless Chromium only; this machine has no Chrome stable, so CI's Chrome run covers it.

## Review fix

The review (Codex, APPROVE) noted that a change to the archive limits from another tab left an open board stale until its next redraw. The panel now redraws its items when update() receives a project whose done_keep_days or done_max_items changed.
